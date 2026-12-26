package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"goru/internal/llm"
	"goru/internal/tool"
)

func TestFindCutPointNeverSplitsToolPairs(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("a", 400)},
		{Role: llm.RoleAssistant, Content: "calling tool", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "read", Arguments: `{"path":"a.go"}`}}},
		{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "read", Content: strings.Repeat("b", 400)},
		{Role: llm.RoleAssistant, Content: "done"},
	}

	cut := FindCutPoint(msgs, 100)
	if cut.CutIndex == 2 {
		t.Fatalf("cut must never land on tool result (index 2), got %+v", cut)
	}
	if cut.CutIndex != 3 || !cut.IsSplitTurn || cut.TurnStartIndex != 0 {
		t.Fatalf("expected CutIndex=3 IsSplitTurn=true TurnStartIndex=0, got %+v", cut)
	}

	cut2 := FindCutPoint(msgs, 105)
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

	readFiles, modFiles := ExtractFileOps(msgs, []string{"old_read.go", "c.go"}, []string{"old_mod.go"})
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
		Provider:             p,
		Model:                "m",
		Messages:             msgs,
		BaseMessageIndex:     10,
		TotalSessionMessages: 16,
		PreviousSummary:      "## Goal\nPrior goal",
		PrevReadFiles:        []string{"prev.go"},
		KeepRecentTokens:     40,
		Trigger:              "auto",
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
	if res.FirstKeptIndex != 15 || res.CutOffset != 5 || res.AtMessageIndex != 16 {
		t.Fatalf("unexpected indices: %+v", res)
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
		Provider:             p,
		Model:                "m",
		Messages:             msgs,
		BaseMessageIndex:     2,
		TotalSessionMessages: 6,
		PreviousSummary:      "## Goal\nPrior goal",
		KeepRecentTokens:     3,
		Trigger:              "manual",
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
	if res.FirstKeptIndex != 4 || res.CutOffset != 2 || res.AtMessageIndex != 6 {
		t.Fatalf("unexpected indices: %+v", res)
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
		Provider:             p,
		Model:                "m",
		Messages:             msgs,
		BaseMessageIndex:     0,
		TotalSessionMessages: 2,
		KeepRecentTokens:     20000,
		Trigger:              "manual",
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
	if res.FirstKeptIndex != 2 || res.CutOffset != 2 || res.AtMessageIndex != 2 {
		t.Fatalf("unexpected indices: %+v", res)
	}
	if strings.Contains(res.Summary, "Turn Context (split turn)") {
		t.Fatalf("did not expect split-turn wrapper, got:\n%s", res.Summary)
	}
}

func TestAgentAutoCompactionAndOverflowRecovery(t *testing.T) {
	t.Run("auto compaction before step", func(t *testing.T) {
		var sawCompacted bool
		p := &mockProvider{
			fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				if req.Messages[0].Content == summarizationSystemPrompt {
					return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nCompacted!"}}, nil
				}
				for _, m := range req.Messages {
					if strings.Contains(m.Content, "Compacted!") {
						sawCompacted = true
					}
				}
				return llm.ChatResponse{
					Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"},
					Usage:   llm.Usage{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25},
				}, nil
			},
		}

		ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
		history := []llm.Message{
			{Role: llm.RoleUser, Content: strings.Repeat("x", 400)},
			{Role: llm.RoleAssistant, Content: strings.Repeat("y", 400)},
			{Role: llm.RoleUser, Content: "latest"},
		}
		var gotStart, gotEnd, gotUsage bool
		_, err := ag.Run(context.Background(), RunRequest{
			Provider:      p,
			Model:         "m",
			History:       history,
			ContextWindow: 200,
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
	})

	t.Run("overflow recovery retries once", func(t *testing.T) {
		chatAttempts := 0
		p := &mockProvider{
			fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				if req.Messages[0].Content == summarizationSystemPrompt {
					return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nRecovered summary"}}, nil
				}
				chatAttempts++
				if chatAttempts == 1 {
					return llm.ChatResponse{}, errors.New("openai provider: HTTP 400: context_length_exceeded")
				}
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "recovered"}}, nil
			},
		}

		ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
		history := []llm.Message{
			{Role: llm.RoleUser, Content: "first"},
			{Role: llm.RoleAssistant, Content: "second"},
			{Role: llm.RoleUser, Content: "third"},
		}
		var trigger string
		out, err := ag.Run(context.Background(), RunRequest{
			Provider: p,
			Model:    "m",
			History:  history,
			Compaction: &CompactionRunConfig{
				Enabled:          true,
				Provider:         p,
				Model:            "m",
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
		if chatAttempts != 2 || trigger != "overflow" {
			t.Fatalf("expected 2 chat attempts and trigger=overflow, got attempts=%d trigger=%q", chatAttempts, trigger)
		}
		if out[len(out)-1].Content != "recovered" {
			t.Fatalf("unexpected final message: %+v", out)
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
					Messages:         sampleMsgs,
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
					Messages:         sampleMsgs,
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
					Messages:         sampleMsgs,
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
					Messages:         sampleMsgs,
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
					Messages:         sampleMsgs,
					KeepRecentTokens: -10,
					Trigger:          "manual",
				}
			},
		},
		{
			name: "negative base_message_index",
			build: func(p llm.Provider) CompactRequest {
				return CompactRequest{
					Provider:         p,
					Model:            "m",
					Messages:         sampleMsgs,
					BaseMessageIndex: -1,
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
					Messages:         sampleMsgs,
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
					Messages:         sampleMsgs,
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
					Messages:         nil,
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
			Messages:         nil,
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
			Messages:         sampleMsgs,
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

func TestFormatCompactionCheckpoint(t *testing.T) {
	got := FormatCompactionCheckpoint("## Goal\nShip M1")
	want := "The conversation history before this point was compacted into the following summary:\n\n<summary>\n## Goal\nShip M1\n</summary>"
	if got != want {
		t.Fatalf("FormatCompactionCheckpoint mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestBuildActiveHistory(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: "u1"},
		{Role: llm.RoleAssistant, Content: "a1"},
		{Role: llm.RoleUser, Content: "u2"},
		{Role: llm.RoleAssistant, Content: "a2"},
	}

	t.Run("empty compactions returns isolated copy", func(t *testing.T) {
		active, latest, offset := BuildActiveHistory(msgs, nil)
		if latest != nil || offset != 0 {
			t.Fatalf("got latest=%v offset=%d, want nil, 0", latest, offset)
		}
		if len(active) != 4 || active[0].Content != "u1" || active[3].Content != "a2" {
			t.Fatalf("unexpected active messages: %+v", active)
		}
		active[0].Content = "mutated"
		if msgs[0].Content != "u1" {
			t.Fatalf("expected caller slice to remain unmodified")
		}

		emptyActive, emptyLatest, emptyOffset := BuildActiveHistory(nil, nil)
		if emptyActive == nil || len(emptyActive) != 0 || emptyLatest != nil || emptyOffset != 0 {
			t.Fatalf("unexpected empty result: active=%#v latest=%v offset=%d", emptyActive, emptyLatest, emptyOffset)
		}
	})

	t.Run("single compaction slices from FirstKeptIndex and isolates latest copy", func(t *testing.T) {
		cmps := []CompactionResult{
			{ID: "cmp_1", FirstKeptIndex: 2, Summary: "summary-1"},
		}
		active, latest, offset := BuildActiveHistory(msgs, cmps)
		if latest == nil || latest.ID != "cmp_1" || offset != 2 {
			t.Fatalf("got latest=%+v offset=%d", latest, offset)
		}
		if len(active) != 3 {
			t.Fatalf("expected 3 messages, got %d", len(active))
		}
		if active[0].Role != llm.RoleUser || active[0].Content != FormatCompactionCheckpoint("summary-1") {
			t.Fatalf("unexpected checkpoint message: %+v", active[0])
		}
		if active[1].Content != "u2" || active[2].Content != "a2" {
			t.Fatalf("unexpected kept messages: %+v", active[1:])
		}
		latest.Summary = "changed"
		if cmps[0].Summary != "summary-1" {
			t.Fatalf("expected compaction slice element to remain unmodified")
		}
	})

	t.Run("multiple compactions selects latest", func(t *testing.T) {
		cmps := []CompactionResult{
			{ID: "cmp_1", FirstKeptIndex: 1, Summary: "old"},
			{ID: "cmp_2", FirstKeptIndex: 3, Summary: "new"},
		}
		active, latest, offset := BuildActiveHistory(msgs, cmps)
		if latest == nil || latest.ID != "cmp_2" || offset != 3 {
			t.Fatalf("got latest=%+v offset=%d", latest, offset)
		}
		if len(active) != 2 || active[0].Content != FormatCompactionCheckpoint("new") || active[1].Content != "a2" {
			t.Fatalf("unexpected active messages: %+v", active)
		}
	})

	t.Run("negative FirstKeptIndex clamps to 0", func(t *testing.T) {
		cmps := []CompactionResult{
			{ID: "cmp_neg", FirstKeptIndex: -3, Summary: "neg"},
		}
		active, latest, offset := BuildActiveHistory(msgs, cmps)
		if latest == nil || offset != 0 {
			t.Fatalf("got latest=%+v offset=%d", latest, offset)
		}
		if len(active) != 5 || active[1].Content != "u1" || active[4].Content != "a2" {
			t.Fatalf("unexpected active messages: %+v", active)
		}
	})

	t.Run("out-of-bounds FirstKeptIndex clamps to len", func(t *testing.T) {
		cmps := []CompactionResult{
			{ID: "cmp_oob", FirstKeptIndex: 99, Summary: "oob"},
		}
		active, latest, offset := BuildActiveHistory(msgs, cmps)
		if latest == nil || offset != len(msgs) {
			t.Fatalf("got latest=%+v offset=%d", latest, offset)
		}
		if len(active) != 1 || active[0].Content != FormatCompactionCheckpoint("oob") {
			t.Fatalf("unexpected active messages: %+v", active)
		}
	})

	t.Run("exact-end FirstKeptIndex returns checkpoint only", func(t *testing.T) {
		cmps := []CompactionResult{
			{ID: "cmp_end", FirstKeptIndex: len(msgs), Summary: "end"},
		}
		active, latest, offset := BuildActiveHistory(msgs, cmps)
		if latest == nil || offset != len(msgs) {
			t.Fatalf("got latest=%+v offset=%d", latest, offset)
		}
		if len(active) != 1 || active[0].Content != FormatCompactionCheckpoint("end") {
			t.Fatalf("unexpected active messages: %+v", active)
		}
	})
}
