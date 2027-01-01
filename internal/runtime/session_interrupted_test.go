package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/record"
	"goru/internal/store"
	"goru/internal/tool"
)

type blockingTool struct {
	started chan struct{}
	once    sync.Once
}

func (*blockingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "block", Description: "waits until the run is cancelled", Parameters: map[string]any{"type": "object"}}
}

func (b *blockingTool) Execute(ctx context.Context, _ json.RawMessage) tool.Result {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return tool.Result{Output: "[Command cancelled]", IsError: true}
}

func unansweredToolCallIDs(messages []llm.Message) []string {
	var unanswered []string
	for i := 0; i < len(messages); {
		calls := messages[i].ToolCalls
		i++
		if len(calls) == 0 {
			continue
		}
		answered := make(map[string]bool, len(calls))
		for i < len(messages) && messages[i].Role == llm.RoleTool {
			answered[messages[i].ToolCallID] = true
			i++
		}
		for _, call := range calls {
			if !answered[call.ID] {
				unanswered = append(unanswered, call.ID)
			}
		}
	}
	return unanswered
}

func TestChatCancelMidStepKeepsEveryToolCallAnswered(t *testing.T) {
	providers := map[string]*scriptedProvider{"p": {}}
	deps := buildDependencies(t, "", "", providers)
	deps.writeConfig(t, testConfig())
	block := &blockingTool{started: make(chan struct{})}
	deps.registry.Register(block)
	h := startHarness(t, deps, providers)

	chatCalls := 0
	h.providers["p"].setQueueHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if dangling := unansweredToolCallIDs(req.Messages); len(dangling) > 0 {
			return llm.ChatResponse{}, fmt.Errorf("upstream rejected unanswered tool_calls %v", dangling)
		}
		chatCalls++
		if chatCalls == 1 {
			return respond(ctx, toolStepReply(llm.Usage{},
				llm.ToolCall{ID: "tc_block", Name: "block", Arguments: "{}"},
				llm.ToolCall{ID: "tc_write", Name: "write", Arguments: `{"path":"never.txt","content":"must not be written"}`},
			), onDelta)
		}
		return respond(ctx, textReply("recovered", llm.Usage{TotalTokens: 5}), onDelta)
	})
	detail := h.createSession(t, "local")

	held := startChat(h, detail.ID, "run two tools")
	t.Cleanup(func() { _, _ = h.rt.CancelSession(detail.ID) })
	awaitSignal(t, block.started)
	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || !cancelled {
		t.Fatalf("expected cancelled=true during the tool step, got %v err=%v", cancelled, err)
	}
	first := await(t, "the cancelled run to return", held)
	if !errors.Is(first.err, context.Canceled) {
		t.Fatalf("expected the cancelled run to return its cancellation, got %v", first.err)
	}
	if got, want := strings.Join(eventTypes(first.events), ","), strings.Join([]string{
		agent.EventStepStart, agent.EventUsage, agent.EventToolCall, agent.EventToolResult, agent.EventToolCall, agent.EventToolResult, agent.EventError,
	}, ","); got != want {
		t.Fatalf("event stream mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	interrupted := first.events[len(first.events)-2]
	if interrupted.Type != agent.EventToolResult || interrupted.ToolCallID != "tc_write" || !interrupted.IsError || interrupted.Output != "[cancelled before it ran]" {
		t.Fatalf("the call that never started must be reported as interrupted: %+v", interrupted)
	}
	if _, err := os.Stat(filepath.Join(h.workdir, "never.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the second tool must not run after the cancel, stat err=%v", err)
	}

	assertInterruptedTurn := func(label string, messages []Message) {
		t.Helper()
		if len(messages) < 4 {
			t.Fatalf("%s: expected the interrupted turn to be persisted, got %+v", label, messages)
		}
		if got, want := storedRoles(messages[:4]), "user,assistant,tool,tool"; got != want {
			t.Fatalf("%s: unexpected persisted roles: %s want %s (%+v)", label, got, want, messages)
		}
		if last := messages[3]; last.ToolCallID != "tc_write" || !last.IsError || last.Content != "[cancelled before it ran]" {
			t.Fatalf("%s: the unanswered call must be persisted as an error result: %+v", label, last)
		}
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	assertInterruptedTurn("in memory", stored.Messages)
	persisted, err := loadStoredSession(h.st, detail.ID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	assertInterruptedTurn("on disk", persisted.Messages)

	events := h.chat(t, detail.ID, "after cancel")
	if !hasEventType(events, agent.EventDone) {
		t.Fatalf("expected the next turn to complete on the interrupted transcript, got %v", eventTypes(events))
	}
	if got, want := requestRoles(h.providers["p"].lastRequest()), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("the next request must answer every tool_call before the new user message, got %s want %s", got, want)
	}

	restarted := h.restart(t)
	stored, err = restarted.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session after restart: %v", err)
	}
	assertInterruptedTurn("after restart", stored.Messages)
	events = restarted.chat(t, detail.ID, "after restart")
	if !hasEventType(events, agent.EventDone) {
		t.Fatalf("expected the reloaded transcript to keep working, got %v", eventTypes(events))
	}
	if got, want := requestRoles(h.providers["p"].lastRequest()), "system,user,assistant,tool,tool,user,assistant,user"; got != want {
		t.Fatalf("unexpected request after the restart, got %s want %s", got, want)
	}
}

func TestRestartRecoveryClosesUnansweredToolCallsWithSharedContent(t *testing.T) {
	const id = "0123456789abcd01"
	h := newSeededSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}}, func(st *store.Store, workdir string) {
		now := time.Now().UTC()
		if err := st.CreateSession(store.SessionMeta{ID: id, Workdir: workdir, Model: "local", Shell: "auto", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AppendCommit(id, store.Commit{
			Turn: &store.TurnRecord{ID: "turn_running", Kind: store.TurnChat, State: store.TurnRunning},
			Messages: []store.MessageEntry{{
				Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        "call_1",
						Name:      "read",
						Arguments: `{"path":"missing.txt"}`,
					}},
				},
				Timestamp: now,
			}},
		}); err != nil {
			t.Fatal(err)
		}
	})
	detail, err := h.rt.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if detail.LastTurn == nil || detail.LastTurn.State != string(store.TurnInterrupted) || detail.LastTurn.Error != "turn interrupted by restart" {
		t.Fatalf("unexpected recovered turn: %+v", detail.LastTurn)
	}
	if len(detail.Messages) != 2 {
		t.Fatalf("expected the assistant call and one synthetic result, got %+v", detail.Messages)
	}
	want := record.NotRunToolContent("turn interrupted by restart")
	result := detail.Messages[1]
	if result.Role != llm.RoleTool || result.ToolCallID != "call_1" || !result.IsError || result.Content != want {
		t.Fatalf("recovered tool result = %+v, want %q", result, want)
	}
	persisted, err := loadStoredSession(h.st, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted.Messages) != 2 || persisted.Messages[1].Content != want || !persisted.Messages[1].IsError {
		t.Fatalf("persisted recovered result = %+v, want %q", persisted.Messages, want)
	}
}

func TestPatchSessionReportsNotFoundOnceTheTranscriptIsGone(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	if err := os.Remove(h.sessionPath(detail.ID)); err != nil {
		t.Fatalf("remove the transcript behind the registry: %v", err)
	}

	title := "Renamed"
	_, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &title})
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for a patch on a deleted transcript, got %v", err)
	}
	if stored, err := h.rt.GetSession(detail.ID); err != nil || stored.Title != "" {
		t.Fatalf("a rejected patch must not run ahead of disk: %+v err=%v", stored, err)
	}
	if _, err := os.Stat(h.sessionPath(detail.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected patch must never recreate the transcript, got %v", err)
	}
}
