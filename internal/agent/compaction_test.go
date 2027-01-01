package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"goru/internal/llm"
	"goru/internal/record"
	"goru/internal/tool"
)

func testHistoryItems(msgs ...llm.Message) []historyItem {
	items, err := projectItems(messagesHistory(msgs...), 0, nil, false)
	if err != nil {
		panic(err)
	}
	return items
}

func TestFindCutPointNeverSplitsToolPairs(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("a", 400)},
		{Role: llm.RoleAssistant, Content: "calling tool", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "read", Arguments: `{"path":"a.go"}`}}},
		{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "read", Content: strings.Repeat("b", 400)},
		{Role: llm.RoleAssistant, Content: "done"},
	}

	cut := findCutPoint(testHistoryItems(msgs...), 100)
	if cut.CutIndex == 2 {
		t.Fatalf("cut must never land on tool result (index 2), got %+v", cut)
	}
	if cut.CutIndex != 3 || !cut.IsSplitTurn || cut.TurnStartIndex != 0 {
		t.Fatalf("expected CutIndex=3 IsSplitTurn=true TurnStartIndex=0, got %+v", cut)
	}

	cut2 := findCutPoint(testHistoryItems(msgs...), 105)
	if cut2.CutIndex != 1 || !cut2.IsSplitTurn || cut2.TurnStartIndex != 0 {
		t.Fatalf("expected CutIndex=1 IsSplitTurn=true TurnStartIndex=0, got %+v", cut2)
	}
}

func TestExtractFileOpsCumulative(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: "1", Name: "read", Arguments: `{"path":"a.go"}`},
			{ID: "2", Name: "read", Arguments: `{"path":"b.go"}`},
			{ID: "3", Name: "edit", Arguments: `{"path":"b.go","old_string":"x","new_string":"y"}`},
			{ID: "4", Name: "write", Arguments: `{"path":"c.go","content":"hi"}`},
		}},
	}

	readFiles, modFiles := extractFileOps(testHistoryItems(msgs...), []string{"old_read.go", "c.go"}, []string{"old_mod.go"})
	wantRead := "a.go,old_read.go"
	wantMod := "b.go,c.go,old_mod.go"
	if got := strings.Join(readFiles, ","); got != wantRead {
		t.Fatalf("readFiles = %q, want %q", got, wantRead)
	}
	if got := strings.Join(modFiles, ","); got != wantMod {
		t.Fatalf("modifiedFiles = %q, want %q", got, wantMod)
	}
}

func TestCompactIterativeAndSplitTurn(t *testing.T) {
	var seenPrompts []string
	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if len(req.Tools) != 0 {
				t.Fatalf("expected no tools during summarization")
			}
			prompt := req.Messages[len(req.Messages)-1].Content
			seenPrompts = append(seenPrompts, prompt)
			if call == 1 {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nUpdated history summary"}}, nil
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Original Request\nTurn prefix summary"}}, nil
		},
	}

	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("old ", 80)},
		{Role: llm.RoleAssistant, Content: "old reply"},
		{Role: llm.RoleUser, Content: "current turn start"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "c1", Name: "read", Arguments: `{"path":"main.go"}`}}},
		{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "read", Content: strings.Repeat("toolout ", 80)},
		{Role: llm.RoleAssistant, Content: "final step"},
	}

	res, err := Compact(context.Background(), CompactRequest{
		Provider:           p,
		Model:              "m",
		Records:            messagesHistory(msgs...),
		BaseSeq:            10,
		PreviousCompaction: &CompactionResult{Summary: "## Goal\nPrior goal", ReadFiles: []string{"prev.go"}},
		KeepRecentTokens:   40,
		Trigger:            "auto",
	})
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if len(seenPrompts) != 2 {
		t.Fatalf("expected 2 summarization calls for split turn, got %d", len(seenPrompts))
	}
	if !strings.Contains(seenPrompts[0], "<previous-summary>") || !strings.Contains(seenPrompts[0], "Prior goal") {
		t.Fatalf("expected previous summary in history prompt, got:\n%s", seenPrompts[0])
	}
	if !strings.Contains(res.Summary, "Updated history summary") || !strings.Contains(res.Summary, "Turn prefix summary") {
		t.Fatalf("expected merged split-turn summary, got:\n%s", res.Summary)
	}
	if !strings.Contains(res.Summary, "<read-files>") || !strings.Contains(res.Summary, "main.go") {
		t.Fatalf("expected read-files block in summary, got:\n%s", res.Summary)
	}
	if res.FirstKept != 15 {
		t.Fatalf("unexpected first_kept: %+v", res)
	}
}

func TestCompactManualKeepsWholeFinalTurn(t *testing.T) {
	var calls int
	var seenPrompt string
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			calls++
			seenPrompt = req.Messages[len(req.Messages)-1].Content
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nWhole-turn summary"}}, nil
		},
	}

	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("old ", 80)},
		{Role: llm.RoleAssistant, Content: "old reply"},
		{Role: llm.RoleUser, Content: "latest question"},
		{Role: llm.RoleAssistant, Content: "latest answer"},
	}

	res, err := Compact(context.Background(), CompactRequest{
		Provider:           p,
		Model:              "m",
		Records:            messagesHistory(msgs...),
		BaseSeq:            2,
		PreviousCompaction: &CompactionResult{Summary: "## Goal\nPrior goal"},
		KeepRecentTokens:   3,
		Trigger:            "manual",
	})
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected a single summarization call that keeps the final turn intact, got %d", calls)
	}
	if !strings.Contains(seenPrompt, "<previous-summary>") || !strings.Contains(seenPrompt, "Prior goal") || !strings.Contains(seenPrompt, "old reply") {
		t.Fatalf("expected earlier history merged with the previous summary, got:\n%s", seenPrompt)
	}
	if strings.Contains(seenPrompt, "latest question") || strings.Contains(seenPrompt, "latest answer") {
		t.Fatalf("final turn must stay verbatim instead of being summarized, got:\n%s", seenPrompt)
	}
	if strings.Contains(res.Summary, "Turn Context (split turn)") {
		t.Fatalf("did not expect split-turn wrapper, got:\n%s", res.Summary)
	}
	if res.FirstKept != 4 {
		t.Fatalf("unexpected first_kept: %+v", res)
	}
}

func TestCompactManualShortSessionSummarizesWholeConversation(t *testing.T) {
	var calls int
	var seenPrompt string
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			calls++
			seenPrompt = req.Messages[len(req.Messages)-1].Content
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nFull turn summary"}}, nil
		},
	}

	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: "What are the principles?"},
		{Role: llm.RoleAssistant, Content: "Here are the 4 principles."},
	}

	res, err := Compact(context.Background(), CompactRequest{
		Provider:         p,
		Model:            "m",
		Records:          messagesHistory(msgs...),
		BaseSeq:          0,
		KeepRecentTokens: 20000,
		Trigger:          "manual",
	})
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 summarization call (no split turn), got %d", calls)
	}
	if !strings.Contains(seenPrompt, "What are the principles?") || !strings.Contains(seenPrompt, "Here are the 4 principles.") {
		t.Fatalf("expected both user and assistant messages summarized, got:\n%s", seenPrompt)
	}
	if res.FirstKept != 2 {
		t.Fatalf("unexpected first_kept: %+v", res)
	}
	if strings.Contains(res.Summary, "Turn Context (split turn)") {
		t.Fatalf("did not expect split-turn wrapper, got:\n%s", res.Summary)
	}
}

func TestCompactManualNeverSplitsASingleLongTurn(t *testing.T) {
	var calls int
	var seenPrompt string
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			calls++
			seenPrompt = req.Messages[len(req.Messages)-1].Content
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nWhole single-turn summary"}}, nil
		},
	}

	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: "single long request " + strings.Repeat("u", 400)},
		{Role: llm.RoleAssistant, Content: "long answer " + strings.Repeat("a", 400)},
	}

	res, err := Compact(context.Background(), CompactRequest{
		Provider:         p,
		Model:            "m",
		Records:          messagesHistory(msgs...),
		BaseSeq:          3,
		KeepRecentTokens: 10,
		Trigger:          "manual",
	})
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected the single long turn to be summarized once, got %d calls", calls)
	}
	if !strings.Contains(seenPrompt, "single long request") || !strings.Contains(seenPrompt, "long answer") {
		t.Fatalf("expected the whole conversation in the summary prompt, got:\n%s", seenPrompt)
	}
	if strings.Contains(res.Summary, "Turn Context (split turn)") {
		t.Fatalf("manual compaction must never split a turn, got:\n%s", res.Summary)
	}
	if res.FirstKept != 5 {
		t.Fatalf("summarizing the whole conversation must keep nothing behind the checkpoint: %+v", res)
	}
}

func TestAgentAutoCompactionAndOverflowRecovery(t *testing.T) {
	t.Run("auto compaction before step", func(t *testing.T) {
		var sawCompacted, sawSummarized bool
		p := &mockProvider{
			fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				if req.Messages[0].Content == summarizationSystemPrompt {
					return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nCompacted!"}}, nil
				}
				for _, m := range req.Messages {
					if strings.Contains(m.Content, "Compacted!") {
						sawCompacted = true
					}
					if strings.Contains(m.Content, strings.Repeat("x", 400)) {
						sawSummarized = true
					}
				}
				return llm.ChatResponse{
					Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"},
					Usage:   llm.Usage{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25},
				}, nil
			},
		}

		reg := tool.NewRegistry()
		ag := mustNewAgent(t, Config{})
		oldTurn := strings.Repeat("x", 400)
		history := []llm.Message{
			{Role: llm.RoleUser, Content: oldTurn},
			{Role: llm.RoleAssistant, Content: strings.Repeat("y", 400)},
			{Role: llm.RoleUser, Content: "latest"},
		}
		var gotStart, gotEnd, gotUsage bool
		steps := newStepRecorder(3)
		_, err := ag.Run(context.Background(), RunRequest{
			Provider:      p,
			Model:         "m",
			Registry:      reg,
			History:       messagesHistory(history...),
			ContextWindow: 200,
			OnCompaction:  steps.onCompaction,
			OnModel:       steps.onModel,
			Compaction: &CompactionRunConfig{
				Enabled:          true,
				Provider:         p,
				Model:            "m",
				ReserveTokens:    50,
				KeepRecentTokens: 10,
			},
		}, func(ev Event) {
			switch ev.Type {
			case EventCompactionStart:
				gotStart = true
			case EventCompactionEnd:
				gotEnd = true
			case EventUsage:
				gotUsage = true
			}
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !sawCompacted || !gotStart || !gotEnd || !gotUsage {
			t.Fatalf("expected auto compaction + usage events: sawCompacted=%v start=%v end=%v usage=%v", sawCompacted, gotStart, gotEnd, gotUsage)
		}
		if sawSummarized {
			t.Fatalf("the summarized turn must be replaced by the checkpoint, but the request still carried it verbatim")
		}
		if len(steps.records) != 2 || steps.records[0].Kind != record.KindCompaction || steps.records[0].Compaction.Trigger != TriggerAuto || steps.records[0].Compaction.FirstKept != 1 {
			t.Fatalf("expected an auto compaction record at seq 3 with first_kept 1, got %+v", steps.records)
		}
		if steps.records[1].Kind != record.KindModel || steps.records[1].Model.Text != "ok" {
			t.Fatalf("expected the final model record after compaction, got %+v", steps.records)
		}
	})

	t.Run("overflow recovery retries once on the dedicated compaction model", func(t *testing.T) {
		chatAttempts := 0
		chat := &mockProvider{
			fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				if req.Messages[0].Content == summarizationSystemPrompt {
					t.Fatal("the chat provider must never handle compaction")
				}
				chatAttempts++
				if chatAttempts == 1 {
					return llm.ChatResponse{}, errors.New("openai provider: HTTP 400: context_length_exceeded")
				}
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "recovered"}}, nil
			},
		}
		compactor := &mockProvider{
			fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				if req.Messages[0].Content != summarizationSystemPrompt {
					t.Fatal("the dedicated compactor must only receive compaction requests")
				}
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nRecovered summary"}}, nil
			},
		}

		reg := tool.NewRegistry()
		ag := mustNewAgent(t, Config{})
		history := []llm.Message{
			{Role: llm.RoleUser, Content: "first"},
			{Role: llm.RoleAssistant, Content: "second"},
			{Role: llm.RoleUser, Content: "third"},
		}
		var trigger string
		steps := newStepRecorder(3)
		_, err := ag.Run(context.Background(), RunRequest{
			Provider:     chat,
			Model:        "m",
			Registry:     reg,
			History:      messagesHistory(history...),
			OnModel:      steps.onModel,
			OnTool:       steps.onTool,
			OnCompaction: steps.onCompaction,
			Compaction: &CompactionRunConfig{
				Enabled:          true,
				Provider:         compactor,
				Model:            "compact-m",
				ReserveTokens:    100,
				KeepRecentTokens: 1000,
			},
		}, func(ev Event) {
			if ev.Type == EventCompactionEnd {
				trigger = ev.Trigger
			}
		})
		if err != nil {
			t.Fatalf("expected overflow recovery to succeed, got: %v", err)
		}
		if chatAttempts != 2 || compactor.calls != 1 || trigger != "overflow" {
			t.Fatalf("expected 2 chat attempts, 1 compaction call and trigger=overflow, got attempts=%d compactions=%d trigger=%q", chatAttempts, compactor.calls, trigger)
		}
		if last := steps.last(); last.Kind != record.KindModel || last.Model.Text != "recovered" {
			t.Fatalf("unexpected final message: %+v", steps.records)
		}
	})
}

func TestCompactFailFastValidation(t *testing.T) {
	sampleMsgs := []llm.Message{
		{Role: llm.RoleUser, Content: "hello"},
		{Role: llm.RoleAssistant, Content: "world"},
	}

	validationCases := []struct {
		name  string
		build func(p llm.Provider) CompactRequest
	}{
		{
			name: "nil provider",
			build: func(_ llm.Provider) CompactRequest {
				return CompactRequest{
					Model:            "m",
					Records:          messagesHistory(sampleMsgs...),
					KeepRecentTokens: 100,
					Trigger:          "manual",
				}
			},
		},
		{
			name: "empty model",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "",
					Records:          messagesHistory(sampleMsgs...),
					KeepRecentTokens: 100,
					Trigger:          "manual",
				}
			},
		},
		{
			name: "whitespace model",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "  ",
					Records:          messagesHistory(sampleMsgs...),
					KeepRecentTokens: 100,
					Trigger:          "manual",
				}
			},
		},
		{
			name: "zero keep_recent_tokens",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "m",
					Records:          messagesHistory(sampleMsgs...),
					KeepRecentTokens: 0,
					Trigger:          "manual",
				}
			},
		},
		{
			name: "negative keep_recent_tokens",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "m",
					Records:          messagesHistory(sampleMsgs...),
					KeepRecentTokens: -10,
					Trigger:          "manual",
				}
			},
		},
		{
			name: "negative base_seq",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "m",
					Records:          messagesHistory(sampleMsgs...),
					BaseSeq:          -1,
					KeepRecentTokens: 100,
					Trigger:          "manual",
				}
			},
		},
		{
			name: "empty trigger",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "m",
					Records:          messagesHistory(sampleMsgs...),
					KeepRecentTokens: 100,
					Trigger:          "",
				}
			},
		},
		{
			name: "invalid trigger",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "m",
					Records:          messagesHistory(sampleMsgs...),
					KeepRecentTokens: 100,
					Trigger:          "invalid",
				}
			},
		},
		{
			name: "invalid param takes precedence over empty messages",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "",
					Records:          nil,
					KeepRecentTokens: 100,
					Trigger:          "manual",
				}
			},
		},
	}

	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			p := &mockProvider{
				fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
					return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "summary"}}, nil
				},
			}
			_, err := Compact(context.Background(), tc.build(p))
			if err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			if errors.Is(err, ErrNothingToCompact) {
				t.Fatalf("expected validation error, not ErrNothingToCompact, got %v", err)
			}
			if p.calls != 0 {
				t.Fatalf("expected 0 provider calls, got %d", p.calls)
			}
		})
	}

	t.Run("valid params with empty messages returns ErrNothingToCompact", func(t *testing.T) {
		p := &mockProvider{
			fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				return llm.ChatResponse{}, nil
			},
		}
		_, err := Compact(context.Background(), CompactRequest{
			Provider:         p,
			Model:            "m",
			Records:          nil,
			KeepRecentTokens: 100,
			Trigger:          "manual",
		})
		if !errors.Is(err, ErrNothingToCompact) {
			t.Fatalf("expected ErrNothingToCompact, got %v", err)
		}
		if p.calls != 0 {
			t.Fatalf("expected 0 provider calls, got %d", p.calls)
		}
	})

	t.Run("auto trigger with cut index zero returns ErrNothingToCompact", func(t *testing.T) {
		p := &mockProvider{
			fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				return llm.ChatResponse{}, nil
			},
		}
		_, err := Compact(context.Background(), CompactRequest{
			Provider:         p,
			Model:            "m",
			Records:          messagesHistory(sampleMsgs...),
			KeepRecentTokens: 10000,
			Trigger:          "auto",
		})
		if !errors.Is(err, ErrNothingToCompact) {
			t.Fatalf("expected ErrNothingToCompact, got %v", err)
		}
		if p.calls != 0 {
			t.Fatalf("expected 0 provider calls, got %d", p.calls)
		}
	})
}

func TestClipToolTextPreservesUTF8Boundaries(t *testing.T) {
	s := strings.Repeat("가", compactionToolTextMaxChars)
	got := clipToolText(s)
	if !utf8.ValidString(got) {
		t.Fatalf("clipToolText produced invalid UTF-8: %q", got)
	}
	if !strings.Contains(got, "\n... [truncated] ...\n") {
		t.Fatalf("expected the truncation marker, got %q", got)
	}
	if len(got) >= len(s) {
		t.Fatalf("expected clipped text shorter than input, got %d >= %d", len(got), len(s))
	}
}

func TestFormatCompactionCheckpoint(t *testing.T) {
	got := formatCompactionCheckpoint("## Goal\nShip M1")
	want := "The conversation history before this point was compacted into the following summary:\n\n<summary>\n## Goal\nShip M1\n</summary>"
	if got != want {
		t.Fatalf("formatCompactionCheckpoint mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestProjectHistoryEmitsCheckpointFirstAndSkipsNonLLMRecords(t *testing.T) {
	compaction := CompactionResult{
		ID:        "cmp_1",
		Trigger:   TriggerManual,
		Summary:   "## Goal\nCheckpoint summary",
		FirstKept: 1,
	}
	records := []record.Record{
		{Kind: record.KindMeta, TS: testRecordTime(), Meta: &record.Meta{ID: "s", Title: "t", Workdir: "/w", Model: "m", Shell: "sh", CreatedAt: testRecordTime()}},
		userRecord("kept user"),
		{Kind: record.KindCompaction, TS: testRecordTime(), Compaction: &compaction},
		{Kind: record.KindSystem, TS: testRecordTime(), System: &record.System{Variant: record.SystemCanceled, Message: "canceled"}},
		{Kind: record.KindSystem, TS: testRecordTime(), System: &record.System{Variant: record.SystemCompactRequest, Instructions: "focus"}},
		{Kind: record.KindSystem, TS: testRecordTime(), System: &record.System{Variant: record.SystemInterrupted, Message: "interrupted"}},
		userRecord("after compaction"),
	}
	items, err := projectHistory(records[1:], 1, &compaction)
	if err != nil {
		t.Fatalf("projectHistory: %v", err)
	}
	messages := historyMessages(items)
	wantContents := []string{
		formatCompactionCheckpoint("## Goal\nCheckpoint summary"),
		"kept user",
		"after compaction",
	}
	if len(messages) != len(wantContents) {
		t.Fatalf("projected %d messages, want %d: %+v", len(messages), len(wantContents), messages)
	}
	for i, want := range wantContents {
		if messages[i].Role != llm.RoleUser || messages[i].Content != want {
			t.Fatalf("message %d = %+v, want user %q", i, messages[i], want)
		}
	}
	if items[0].Seq != -1 || items[1].Seq != 1 || items[2].Seq != 6 {
		t.Fatalf("unexpected projected seqs: %+v", []int{items[0].Seq, items[1].Seq, items[2].Seq})
	}

	withoutCompaction, err := projectHistory(records[:2], 0, nil)
	if err != nil {
		t.Fatalf("projectHistory with meta: %v", err)
	}
	noCompactionMessages := historyMessages(withoutCompaction)
	if len(noCompactionMessages) != 1 || noCompactionMessages[0].Content != "kept user" || withoutCompaction[0].Seq != 1 {
		t.Fatalf("meta record must be skipped without shifting seqs: %+v", noCompactionMessages)
	}
}

func TestCompactFirstKeptMapsProjectedIndexToRecordSeq(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nSummary"}}, nil
		},
	}
	records := []record.Record{
		{Kind: record.KindMeta, TS: testRecordTime(), Meta: &record.Meta{ID: "s", Title: "t", Workdir: "/w", Model: "m", Shell: "sh", CreatedAt: testRecordTime()}},
		userRecord(strings.Repeat("old ", 80)),
		{Kind: record.KindSystem, TS: testRecordTime(), System: &record.System{Variant: record.SystemCanceled, Message: "barrier"}},
		modelRecordFromMessage(llm.Message{Role: llm.RoleAssistant, Content: "old reply"}),
		userRecord("latest question"),
		modelRecordFromMessage(llm.Message{Role: llm.RoleAssistant, Content: "latest answer"}),
	}
	res, err := Compact(context.Background(), CompactRequest{
		Provider:         p,
		Model:            "m",
		Records:          records,
		BaseSeq:          0,
		KeepRecentTokens: 3,
		Trigger:          TriggerManual,
	})
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if res.FirstKept != 4 {
		t.Fatalf("FirstKept = %d, want record seq 4 (not projected index 2)", res.FirstKept)
	}
}

func TestSubagentResultWireProjectionAndCompaction(t *testing.T) {
	result := record.SubagentResult{
		Child:     "child-42",
		ResultSeq: 7,
		Agent:     "reviewer",
		Title:     `Check "auth" & logs`,
		Status:    record.SubagentStatusFailed,
		Content:   "lint failed in auth.go",
		Bytes:     4096,
	}
	history := []record.Record{
		userRecord("please review"),
		subagentResultRecord(result),
		modelRecordFromMessage(llm.Message{Role: llm.RoleAssistant, Content: "fixing auth.go"}),
	}
	items, err := projectRecords(history, 0)
	if err != nil {
		t.Fatalf("projectRecords: %v", err)
	}
	serialized := serializeConversation(items)
	if strings.Contains(serialized, "[User]: <subagent-result") || strings.Contains(serialized, "[User]: lint failed") {
		t.Fatalf("compaction must not serialize subagent results as user speech:\n%s", serialized)
	}
	if !strings.Contains(serialized, `[Subagent result task_id=child-42 agent=reviewer status=failed title="Check \"auth\" & logs" error=true]: lint failed in auth.go`) {
		t.Fatalf("unexpected compaction serialization for subagent result:\n%s", serialized)
	}

	var seenReq llm.ChatRequest
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			seenReq = req
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "noted"}}, nil
		},
	}
	ag := mustNewAgent(t, Config{})
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		Registry: tool.NewRegistry(),
		History:  history,
	}, nil); err != nil {
		t.Fatalf("agent run failed: %v", err)
	}
	if history[1].System.Result.Child != "child-42" {
		t.Fatalf("wire projection must not mutate caller record: %+v", history[1])
	}
	var projected string
	for _, m := range seenReq.Messages {
		if m.Role == llm.RoleUser && strings.HasPrefix(m.Content, "<subagent-result ") {
			projected = m.Content
		}
	}
	for _, want := range []string{
		`task_id="child-42"`,
		`agent="reviewer"`,
		`title="Check &quot;auth&quot; &amp; logs"`,
		`status="failed"`,
		`is_error="true"`,
		"lint failed in auth.go",
	} {
		if !strings.Contains(projected, want) {
			t.Fatalf("wire projection missing %q:\n%s", want, projected)
		}
	}
	if strings.Contains(projected, "truncated") || strings.Contains(projected, "output_bytes") {
		t.Fatalf("subagent wire projection must not carry removed truncation attributes:\n%s", projected)
	}
}
