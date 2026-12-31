package runtime

import (
	"context"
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
	"goru/internal/store"
)

type chatOutcome struct {
	events []Event
	err    error
}

func startChat(h *harness, id, message string) <-chan chatOutcome {
	done := make(chan chatOutcome, 1)
	go func() {
		var events []Event
		err := h.rt.Chat(context.Background(), id, message, func() {}, func(ev Event) { events = append(events, ev) })
		done <- chatOutcome{events: events, err: err}
	}()
	return done
}

func holdUntilCanceled(h *harness, id, message string) (<-chan chatOutcome, <-chan struct{}) {
	started := make(chan struct{})
	h.providers["p"].setQueue(reply{started: started, hold: true})
	return startChat(h, id, message), started
}

const awaitTimeout = 5 * time.Second

func await[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(awaitTimeout):
		t.Fatalf("timed out after %s waiting for %s", awaitTimeout, what)
		var zero T
		return zero
	}
}

func awaitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	await(t, "the provider call to start", ch)
}

type releaseGate struct {
	ch   chan struct{}
	once sync.Once
}

func newReleaseGate(t *testing.T) *releaseGate {
	t.Helper()
	g := &releaseGate{ch: make(chan struct{})}
	t.Cleanup(g.release)
	return g
}

func (g *releaseGate) wait() {
	<-g.ch
}

func (g *releaseGate) release() {
	g.once.Do(func() { close(g.ch) })
}

func hasEventType(events []Event, typ string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func storedRoles(messages []Message) string {
	roles := make([]string, len(messages))
	for i, m := range messages {
		roles[i] = string(m.Role)
	}
	return strings.Join(roles, ",")
}

func messageContents(req llm.ChatRequest) string {
	parts := make([]string, len(req.Messages))
	for i, m := range req.Messages {
		parts[i] = string(m.Role) + ":" + m.Content
	}
	return strings.Join(parts, "|")
}

func TestChatRunsToolLoopStreamsEventsAndPersists(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setQueue(
		toolReply("tc1", "write", `{"path":"hi.txt","content":"hello runtime"}`, llm.Usage{TotalTokens: 10}),
		textReply("all done", llm.Usage{PromptTokens: 15, CompletionTokens: 5, TotalTokens: 20}),
	)
	detail := h.createSession(t, "")

	started := 0
	var events []Event
	err := h.rt.Chat(context.Background(), detail.ID, "write hi.txt", func() { started++ }, func(ev Event) { events = append(events, ev) })
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if started != 1 {
		t.Fatalf("expected onStart to be called exactly once, got %d", started)
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,usage,tool_call,tool_result,step_start,assistant_delta,usage,done"; got != want {
		t.Fatalf("event stream mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	usage := events[len(events)-2]
	if usage.Type != agent.EventUsage || usage.Usage == nil || usage.Usage.TotalTokens != 20 || usage.ContextTokens != 20 || usage.ContextWindow != store.DefaultContextWindow || !usage.ContextWindowDefault {
		t.Fatalf("unexpected final usage event: %+v", usage)
	}

	content, err := os.ReadFile(filepath.Join(h.workdir, "hi.txt"))
	if err != nil || string(content) != "hello runtime" {
		t.Fatalf("expected tool side effect on disk, got %q err=%v", content, err)
	}

	got, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.Title != "write hi.txt" || len(got.Messages) != 4 {
		t.Fatalf("unexpected session after chat: %+v", got)
	}
	if got, want := storedRoles(got.Messages), "user,assistant,tool,assistant"; got != want {
		t.Fatalf("unexpected persisted roles: %s", got)
	}

	persisted, err := h.st.LoadSession(detail.ID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if len(persisted.Messages) != 4 || persisted.Meta.Title != "write hi.txt" {
		t.Fatalf("unexpected JSONL content: %+v", persisted)
	}
	if persisted.Messages[2].IsError {
		t.Fatalf("expected successful tool entry, got %+v", persisted.Messages[2])
	}
	if last := persisted.Messages[len(persisted.Messages)-1]; !got.UpdatedAt.Equal(last.Timestamp) || !got.UpdatedAt.After(persisted.Messages[0].Timestamp) {
		t.Fatalf("updated_at must be the timestamp of the last persisted step record, which follows the turn opened at %v, got %v (last record at %v)",
			persisted.Messages[0].Timestamp, got.UpdatedAt, last.Timestamp)
	}
	if listed, want := h.rt.ListSessions()[0].UpdatedAt, got.UpdatedAt; !listed.Equal(want) {
		t.Fatalf("the listing must order by the same updated_at the detail reports, got %v want %v", listed, want)
	}

	if len(p.requests) != 2 || p.requests[1].Model != "m1" {
		t.Fatalf("expected 2 provider requests for model m1, got %+v", p.requests)
	}
	if got, want := requestRoles(p.requests[1]), "system,user,assistant,tool"; got != want {
		t.Fatalf("step 2 request roles: got %s want %s", got, want)
	}

	p.setQueue(textReply("second reply", llm.Usage{}))
	h.chat(t, detail.ID, "second prompt")
	if stored, err := h.rt.GetSession(detail.ID); err != nil || stored.Title != "write hi.txt" {
		t.Fatalf("expected the first derived title to survive a second turn, got %+v err=%v", stored.Title, err)
	}
}

func TestChatRejectsBlankMessageBeforeTouchingProvider(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	transcript := h.sessionPath(detail.ID)
	linesBefore := countLines(t, transcript)

	for _, message := range []string{"", "   \n\t  "} {
		err := h.rt.Chat(context.Background(), detail.ID, message, func() {
			t.Error("onStart must not be called for a blank message")
		}, nil)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %q, got %v", message, err)
		}
	}
	if got := countLines(t, transcript); got != linesBefore {
		t.Fatalf("a rejected message must not add records, had %d lines and got %d", linesBefore, got)
	}
	if got := h.providers["p"].requestCount(); got != 0 {
		t.Fatalf("provider must not be called, got %d requests", got)
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if len(stored.Messages) != 0 || stored.Title != "" {
		t.Fatalf("blank message mutated session: %+v", stored)
	}
}

func TestChatSurfacesProviderErrorsAsEventsAndReleasesSession(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(
		reply{err: errors.New("openai provider: HTTP 500: backend exploded")},
		textReply("recovered", llm.Usage{}),
	)
	detail := h.createSession(t, "")

	failed := h.chatRun(t, detail.ID, "trigger 500")
	if failed.err == nil || !strings.Contains(failed.err.Error(), "500") {
		t.Fatalf("expected the run error to be returned after the terminal event, got %v", failed.err)
	}
	if got, want := strings.Join(eventTypes(failed.events), ","), "step_start,error"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
	if !strings.Contains(failed.events[1].Error, "500") {
		t.Fatalf("expected provider error text in error event, got %+v", failed.events[1])
	}

	events := h.chat(t, detail.ID, "follow up")
	if !hasEventType(events, agent.EventDone) {
		t.Fatalf("expected follow-up turn to complete after provider error, got %v", eventTypes(events))
	}
}

func TestConcurrentChatAndCompactRejectedWhileRunning(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")

	held, started := holdUntilCanceled(h, detail.ID, "turn in flight")
	t.Cleanup(func() { _, _ = h.rt.CancelSession(detail.ID) })
	awaitSignal(t, started)
	h.providers["p"].setQueue(textReply("recovered", llm.Usage{TotalTokens: 5}))

	if err := h.rt.Chat(context.Background(), detail.ID, "conflicting chat", nil, nil); !errors.Is(err, ErrSessionRunning) {
		t.Fatalf("expected ErrSessionRunning for concurrent chat, got %v", err)
	}
	if _, err := h.rt.CompactSession(context.Background(), detail.ID, ""); !errors.Is(err, ErrSessionRunning) {
		t.Fatalf("expected ErrSessionRunning for concurrent compact, got %v", err)
	}

	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || !cancelled {
		t.Fatalf("expected cancelled=true while running, got %v err=%v", cancelled, err)
	}
	first := await(t, "the cancelled run to return", held)
	if !errors.Is(first.err, context.Canceled) {
		t.Fatalf("expected the cancelled run to return its error, got %v", first.err)
	}
	if !hasEventType(first.events, agent.EventError) || hasEventType(first.events, agent.EventDone) {
		t.Fatalf("expected cancelled run to end with an error event, got %v", eventTypes(first.events))
	}

	events := h.chat(t, detail.ID, "after cancel")
	if !hasEventType(events, agent.EventDone) {
		t.Fatalf("expected session lock released after cancel, got %v", eventTypes(events))
	}
}

func TestDeleteWhileRunningCancelsAndRemovesSession(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	transcript := h.sessionPath(detail.ID)
	transcriptOnCancel := make(chan error, 1)
	started := make(chan struct{})
	var once sync.Once
	h.providers["p"].setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		_, err := os.Stat(transcript)
		transcriptOnCancel <- err
		return llm.ChatResponse{}, ctx.Err()
	})
	held := startChat(h, detail.ID, "delete while running")
	t.Cleanup(func() { _, _ = h.rt.CancelSession(detail.ID) })
	awaitSignal(t, started)

	if err := h.rt.DeleteSession(detail.ID); err != nil {
		t.Fatalf("delete running session: %v", err)
	}
	if err := await(t, "the running turn to observe its cancelled context", transcriptOnCancel); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the transcript must be gone before the run is cancelled, got %v", err)
	}
	first := await(t, "the deleted session's run to return", held)
	if !errors.Is(first.err, context.Canceled) {
		t.Fatalf("expected the deleted session's run to return its cancellation, got %v", first.err)
	}
	if _, err := os.Stat(filepath.Join(h.st.SessionsDir(), detail.ID+".jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected JSONL removed, got %v", err)
	}
	if _, err := h.rt.GetSession(detail.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound after delete, got %v", err)
	}
	if got := len(h.rt.ListSessions()); got != 0 {
		t.Fatalf("expected no sessions after delete, got %d", got)
	}
}

func TestManualCompactSummarizesHistoryAndInjectsCheckpoint(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setQueue(textReply("reply", llm.Usage{}), textReply("reply", llm.Usage{}), textReply("reply", llm.Usage{}))
	detail := h.createSession(t, "")

	h.chat(t, detail.ID, "turn one")
	h.chat(t, detail.ID, "turn two")
	if got, want := requestRoles(p.requests[1]), "system,user,assistant,user"; got != want {
		t.Fatalf("expected second-turn history order, got roles %s want %s", got, want)
	}
	if p.requests[1].Messages[1].Content != "turn one" || p.requests[1].Messages[2].Content != "reply" || p.requests[1].Messages[3].Content != "turn two" {
		t.Fatalf("unexpected second-turn history contents: %s", messageContents(p.requests[1]))
	}

	entry, err := h.rt.CompactSession(context.Background(), detail.ID, "focus on goal")
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if entry.Trigger != "manual" || entry.Summary != "SUMMARY" || entry.FirstKeptIndex != 4 || entry.ID == "" {
		t.Fatalf("unexpected compaction entry: %+v", entry)
	}
	var compactPrompt string
	for _, req := range p.requests {
		if req.SessionID != detail.ID {
			t.Fatalf("expected session id %q on every chat and compaction request, got %q", detail.ID, req.SessionID)
		}
		if isCompactionRequest(req) && len(req.Messages) > 1 {
			compactPrompt = req.Messages[1].Content
		}
	}
	if !strings.Contains(compactPrompt, "focus on goal") {
		t.Fatalf("expected custom instructions forwarded to the compaction request, got %q", compactPrompt)
	}

	stored, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if len(stored.Messages) != 4 || len(stored.Compactions) != 1 || stored.Compactions[0].ID != entry.ID {
		t.Fatalf("expected non-destructive compaction, got %+v", stored)
	}
	persisted, err := h.st.LoadSession(detail.ID)
	if err != nil || len(persisted.Compactions) != 1 {
		t.Fatalf("expected compaction persisted to JSONL, got %+v err=%v", persisted, err)
	}

	p.clearRequests()
	h.chat(t, detail.ID, "turn three")
	req := p.lastRequest()
	if got, want := requestRoles(req), "system,user,user"; got != want {
		t.Fatalf("expected checkpoint followed by new turn, got roles %s want %s", got, want)
	}
	if !strings.Contains(req.Messages[1].Content, "SUMMARY") || req.Messages[2].Content != "turn three" {
		t.Fatalf("unexpected request after compaction: %s", messageContents(req))
	}
	if strings.Contains(messageContents(req), "turn one") || strings.Contains(messageContents(req), "turn two") {
		t.Fatalf("raw compacted history must not be resent: %s", messageContents(req))
	}

	p.setQueue(textReply("reply", llm.Usage{}))
	restarted := h.restart(t)
	restarted.chat(t, detail.ID, "turn four")
	req = p.lastRequest()
	if got, want := requestRoles(req), "system,user,user,assistant,user"; got != want {
		t.Fatalf("expected the persisted checkpoint after restart, got roles %s want %s", got, want)
	}
	if !strings.Contains(req.Messages[1].Content, "SUMMARY") {
		t.Fatalf("expected the checkpoint summary injected after restart: %s", messageContents(req))
	}
}

func TestCompactEmptySessionReturnsNothingToCompact(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	if _, err := h.rt.CompactSession(context.Background(), detail.ID, ""); !errors.Is(err, ErrNothingToCompact) {
		t.Fatalf("expected ErrNothingToCompact for empty session, got %v", err)
	}
	if got := len(h.rt.ListSessions()); got != 1 {
		t.Fatalf("failed compact must not drop the session, got %d", got)
	}
	if h.providers["p"].requestCount() != 0 {
		t.Fatal("compaction provider must not be called for an empty session")
	}
}

const measuredUsage = 50

func measuredTranscript() []store.MessageEntry {
	now := time.Now().UTC()
	return []store.MessageEntry{
		{Message: llm.Message{Role: llm.RoleUser, Content: "turn one"}, Timestamp: now},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: "reply one"}, Usage: &llm.Usage{TotalTokens: measuredUsage}, Timestamp: now.Add(time.Second)},
		{Message: llm.Message{Role: llm.RoleUser, Content: "turn two"}, Timestamp: now.Add(2 * time.Second)},
	}
}

func lateStepRecords() []agent.MessageRecord {
	return []agent.MessageRecord{{
		Message:   llm.Message{Role: llm.RoleAssistant, Content: "reply two"},
		Usage:     &llm.Usage{TotalTokens: 77},
		Timestamp: time.Now().UTC(),
	}}
}

func blockModelDiscovery(t *testing.T, p *scriptedProvider) (<-chan struct{}, *releaseGate) {
	t.Helper()
	entered := make(chan struct{})
	release := newReleaseGate(t)
	var once sync.Once
	p.setListHook(func(context.Context) ([]llm.ModelInfo, error) {
		once.Do(func() { close(entered) })
		release.wait()
		return infos("dynamic"), nil
	})
	return entered, release
}

type compactionOutcome struct {
	entry Compaction
	err   error
}

func startCompact(h *harness, id string) <-chan compactionOutcome {
	done := make(chan compactionOutcome, 1)
	go func() {
		entry, err := h.rt.CompactSession(context.Background(), id, "")
		done <- compactionOutcome{entry: entry, err: err}
	}()
	return done
}

const discoveringSessionID = "0123456789abcdef"

func discoveringCompactionHarness(t *testing.T) (*harness, *scriptedProvider) {
	t.Helper()
	p := &scriptedProvider{models: infos("dynamic")}
	return discoveringHarness(t, p, discoveringSessionID, measuredTranscript()...), p
}

func sessionUnderCompaction(t *testing.T, h *harness) *session {
	t.Helper()
	sess, err := h.rt.lookup(discoveringSessionID)
	if err != nil {
		t.Fatalf("look up the session while it resolves its model: %v", err)
	}
	return sess
}

func TestCompactSessionDoesNotHoldTheSessionLockWhileSummarizing(t *testing.T) {
	h, p := discoveringCompactionHarness(t)
	entered, discovery := blockModelDiscovery(t, p)
	summarizing := make(chan struct{})
	resume := newReleaseGate(t)
	var once sync.Once
	p.setHandler(func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if !isCompactionRequest(req) {
			return llm.ChatResponse{}, errors.New("unexpected chat call")
		}
		once.Do(func() { close(summarizing) })
		resume.wait()
		return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "SUMMARY"}}, nil
	})

	done := startCompact(h, discoveringSessionID)
	awaitSignal(t, entered)
	sess := sessionUnderCompaction(t, h)
	appended := make(chan error, 1)
	go func() {
		appended <- h.rt.appendStepMessages(sess, lateStepRecords())
	}()
	discovery.release()
	awaitSignal(t, summarizing)
	if err := await(t, "the step append to finish while the compaction summarizes (is the session lock held across the provider call?)", appended); err != nil {
		t.Fatalf("append step messages during the compaction: %v", err)
	}
	resume.release()

	outcome := await(t, "the manual compaction to return", done)
	if outcome.err != nil {
		t.Fatalf("compact: %v", outcome.err)
	}
	stored, err := h.rt.GetSession(discoveringSessionID)
	if err != nil || len(stored.Messages) != 4 || len(stored.Compactions) != 1 {
		t.Fatalf("expected the compaction and the late step message in memory: %+v err=%v", stored, err)
	}
	persisted, err := h.st.LoadSession(discoveringSessionID)
	if err != nil || len(persisted.Messages) != 4 || len(persisted.Compactions) != 1 {
		t.Fatalf("expected the compaction and the late step message on disk: %+v err=%v", persisted, err)
	}
}

func TestCompactSessionMeasuresTokensBeforeFromTheLockedSnapshot(t *testing.T) {
	h, p := discoveringCompactionHarness(t)
	p.setQueue()
	entered, release := blockModelDiscovery(t, p)

	done := startCompact(h, discoveringSessionID)
	awaitSignal(t, entered)
	sess := sessionUnderCompaction(t, h)
	if err := h.rt.appendStepMessages(sess, lateStepRecords()); err != nil {
		t.Fatalf("append step messages while the compaction resolves its model: %v", err)
	}
	release.release()

	outcome := await(t, "the manual compaction to return", done)
	if outcome.err != nil {
		t.Fatalf("compact: %v", outcome.err)
	}
	if outcome.entry.TokensBefore != measuredUsage {
		t.Fatalf("tokens_before must describe the transcript being compacted, got %d want %d", outcome.entry.TokensBefore, measuredUsage)
	}
}

func TestChatReturnsTheCallersCancellationWhenModelResolutionFailsAfterIt(t *testing.T) {
	p := &scriptedProvider{}
	h := discoveringHarness(t, p, discoveringSessionID)
	entered := make(chan struct{})
	release := newReleaseGate(t)
	var once sync.Once
	p.setListHook(func(ctx context.Context) ([]llm.ModelInfo, error) {
		once.Do(func() { close(entered) })
		release.wait()
		return nil, ctx.Err()
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- h.rt.Chat(ctx, discoveringSessionID, "hello", func() {}, nil)
	}()
	awaitSignal(t, entered)
	cancel()
	release.release()

	err := await(t, "the cancelled chat to return", done)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a caller cancelled during model resolution must get context.Canceled, got %v", err)
	}
	if errors.Is(err, ErrInvalidModel) {
		t.Fatalf("the discovery failure must not replace the caller's cancellation, got %v", err)
	}
	if p.requestCount() != 0 {
		t.Fatalf("the model must not be called for a cancelled run, got %d requests", p.requestCount())
	}
}

func TestSecondManualCompactionMergesPreviousSummary(t *testing.T) {
	cfg := testConfig()
	cfg.Agent.Compaction.KeepRecentTokens = 20
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	compactCalls := 0
	var secondPrompt string
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			compactCalls++
			if compactCalls == 1 {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "ITER_SUMMARY_ONE"}}, nil
			}
			if len(req.Messages) > 1 {
				secondPrompt = req.Messages[1].Content
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "ITER_SUMMARY_TWO"}}, nil
		}
		return respond(ctx, textReply("reply "+strings.Repeat("r", 150), llm.Usage{}), onDelta)
	})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn 1 "+strings.Repeat("a", 150))
	h.chat(t, detail.ID, "turn 2 "+strings.Repeat("b", 150))
	first, err := h.rt.CompactSession(context.Background(), detail.ID, "")
	if err != nil || !strings.Contains(first.Summary, "ITER_SUMMARY_ONE") {
		t.Fatalf("unexpected first compaction: %+v err=%v", first, err)
	}
	h.chat(t, detail.ID, "turn 3 "+strings.Repeat("c", 150))
	h.chat(t, detail.ID, "turn 4 "+strings.Repeat("d", 150))
	second, err := h.rt.CompactSession(context.Background(), detail.ID, "")
	if err != nil || !strings.Contains(second.Summary, "ITER_SUMMARY_TWO") {
		t.Fatalf("unexpected second compaction: %+v err=%v", second, err)
	}
	if !strings.Contains(secondPrompt, "<previous-summary>") || !strings.Contains(secondPrompt, "ITER_SUMMARY_ONE") {
		t.Fatalf("expected the previous summary in the iterative compaction prompt, got:\n%s", secondPrompt)
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil || len(stored.Compactions) != 2 {
		t.Fatalf("expected two persisted compactions, got %+v err=%v", stored.Compactions, err)
	}
}

func TestCompactionUsesDedicatedModelAndNeverFallsBack(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["cmp"] = store.ProviderConfig{Type: "openai", BaseURL: "http://cmp/v1"}
	cfg.Models["small"] = store.ModelConfig{Provider: "cmp", Model: "s1"}
	cfg.Agent.Compaction.Model = "small"
	cfg.Agent.Compaction.KeepRecentTokens = 20

	chat := &scriptedProvider{}
	chat.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{}, errors.New("chat provider must not handle compaction")
		}
		return respond(ctx, textReply("chat reply "+strings.Repeat("c", 120), llm.Usage{}), onDelta)
	})
	compactor := &scriptedProvider{}
	compactor.setHandler(func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if !isCompactionRequest(req) {
			return llm.ChatResponse{}, errors.New("compactor must only receive compaction requests")
		}
		return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "DEDICATED_COMPACT_SUMMARY"}}, nil
	})
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": chat, "cmp": compactor})
	detail := h.createSession(t, "local")

	h.chat(t, detail.ID, "turn 1 "+strings.Repeat("a", 150))
	h.chat(t, detail.ID, "turn 2 "+strings.Repeat("b", 150))

	entry, err := h.rt.CompactSession(context.Background(), detail.ID, "")
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if !strings.Contains(entry.Summary, "DEDICATED_COMPACT_SUMMARY") {
		t.Fatalf("expected dedicated compactor summary, got %q", entry.Summary)
	}
	if len(compactor.requests) == 0 {
		t.Fatal("expected compaction requests on the dedicated compactor")
	}
	for _, req := range compactor.requests {
		if req.Model != "s1" || !isCompactionRequest(req) {
			t.Fatalf("expected compaction request on model s1, got model %q", req.Model)
		}
	}
	for _, req := range chat.requests {
		if isCompactionRequest(req) {
			t.Fatal("compaction silently fell back to the chat provider")
		}
	}
}

func TestAutoCompactionTriggersAtReserveThresholdAndPersists(t *testing.T) {
	cfg := testConfig()
	cfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1", ContextWindow: 1000}
	cfg.Agent.Compaction.ReserveTokens = 200
	cfg.Agent.Compaction.KeepRecentTokens = 50
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "AUTO_SUMMARY"}}, nil
		}
		return respond(ctx, textReply("reply "+strings.Repeat("r", 300), llm.Usage{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850}), onDelta)
	})
	detail := h.createSession(t, "local")

	first := h.chat(t, detail.ID, "turn1 "+strings.Repeat("u", 300))
	if hasEventType(first, agent.EventCompactionStart) {
		t.Fatalf("first turn must not compact: %v", eventTypes(first))
	}

	second := h.chat(t, detail.ID, "turn2 "+strings.Repeat("v", 300))
	if got, want := strings.Join(eventTypes(second), ","), "step_start,compaction_start,compaction_end,assistant_delta,usage,done"; got != want {
		t.Fatalf("event stream mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	if second[1].Trigger != "auto" || second[2].Compaction == nil || second[2].Compaction.Summary != "AUTO_SUMMARY" {
		t.Fatalf("unexpected auto compaction events: %+v", second[1:3])
	}

	for _, req := range h.providers["p"].requests {
		if req.SessionID != detail.ID {
			t.Fatalf("expected session id %q on auto compaction and chat requests, got %q", detail.ID, req.SessionID)
		}
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if len(stored.Messages) != 4 || len(stored.Compactions) != 1 || stored.Compactions[0].Trigger != "auto" {
		t.Fatalf("expected persisted auto compaction with raw history intact, got %+v", stored)
	}
}

func TestUsageBaselineIgnoresUsageMeasuredBeforeCompaction(t *testing.T) {
	cfg := testConfig()
	cfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1", ContextWindow: 1000}
	cfg.Agent.Compaction.ReserveTokens = 200
	cfg.Agent.Compaction.KeepRecentTokens = 3
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueueHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return respond(ctx, textReply("short reply", llm.Usage{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850}), onDelta)
	})
	detail := h.createSession(t, "local")

	h.chat(t, detail.ID, "turn1")
	h.chat(t, detail.ID, "turn2")
	entry, err := h.rt.CompactSession(context.Background(), detail.ID, "")
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if entry.FirstKeptIndex != 2 || entry.AtMessageIndex != 4 {
		t.Fatalf("expected manual compaction to keep the final turn verbatim, got %+v", entry)
	}

	events := h.chat(t, detail.ID, "turn3")
	if hasEventType(events, agent.EventCompactionStart) {
		t.Fatalf("usage measured before the compaction must not trigger another one: %v", eventTypes(events))
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,assistant_delta,usage,done"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
}

func TestUsageEventCarriesSessionContextWindow(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(textReply("ok", llm.Usage{TotalTokens: 9}))
	h.updateModelAliasContext(t, "local", 64000)
	detail := h.createSession(t, "local")
	if detail.ContextWindow != 64000 || detail.ContextWindowDefault {
		t.Fatalf("expected patched context window on session detail, got %+v", detail)
	}
	events := h.chat(t, detail.ID, "hello")
	var usage *Event
	for i := range events {
		if events[i].Type == agent.EventUsage {
			usage = &events[i]
		}
	}
	if usage == nil || usage.ContextWindow != 64000 || usage.ContextWindowDefault || usage.ContextTokens != 9 {
		t.Fatalf("unexpected usage event: %+v", usage)
	}
}

func TestPatchedContextWindowTriggersAutoCompactionForExistingSession(t *testing.T) {
	cfg := testConfig()
	cfg.Agent.Compaction.ReserveTokens = 200
	cfg.Agent.Compaction.KeepRecentTokens = 50
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "PATCHED_WINDOW_SUMMARY"}}, nil
		}
		return respond(ctx, textReply("reply "+strings.Repeat("r", 300), llm.Usage{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850}), onDelta)
	})
	detail := h.createSession(t, "local")

	first := h.chat(t, detail.ID, "turn 1 "+strings.Repeat("u", 300))
	if hasEventType(first, agent.EventCompactionStart) {
		t.Fatalf("first turn must not compact: %v", eventTypes(first))
	}
	h.updateModelAliasContext(t, "local", 1000)

	second := h.chat(t, detail.ID, "turn 2 "+strings.Repeat("v", 300))
	found := false
	for _, ev := range second {
		if ev.Type == agent.EventCompactionEnd && ev.Trigger == "auto" && ev.Compaction != nil && ev.Compaction.Summary == "PATCHED_WINDOW_SUMMARY" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected the patched context window to trigger auto compaction, got %v", eventTypes(second))
	}
}

func TestCompactionDedicatedModelFailureFailsWithoutFallback(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["cmp"] = store.ProviderConfig{Type: "openai", BaseURL: "http://cmp/v1"}
	cfg.Models["small"] = store.ModelConfig{Provider: "cmp", Model: "s1"}
	cfg.Agent.Compaction.Model = "small"
	cfg.Agent.Compaction.KeepRecentTokens = 20

	chat := &scriptedProvider{}
	chat.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{}, errors.New("chat provider must not handle compaction")
		}
		return respond(ctx, textReply("chat reply "+strings.Repeat("c", 120), llm.Usage{}), onDelta)
	})
	compactor := &scriptedProvider{}
	compactor.setHandler(func(context.Context, int, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return llm.ChatResponse{}, errors.New("dedicated compactor unavailable")
	})
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": chat, "cmp": compactor})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn 1 "+strings.Repeat("a", 150))
	h.chat(t, detail.ID, "turn 2 "+strings.Repeat("b", 150))

	if _, err := h.rt.CompactSession(context.Background(), detail.ID, ""); err == nil || !strings.Contains(err.Error(), "dedicated compactor unavailable") {
		t.Fatalf("expected the dedicated compactor failure to surface, got %v", err)
	}
	if len(compactor.requests) == 0 {
		t.Fatal("expected the compaction attempt on the dedicated provider")
	}
	for _, req := range chat.requests {
		if isCompactionRequest(req) {
			t.Fatal("compaction silently fell back to the chat provider")
		}
	}
}

func TestManualCompactUsesPatchedSessionModel(t *testing.T) {
	cfg := testConfig()
	cfg.Agent.Compaction.KeepRecentTokens = 20
	p := &scriptedProvider{}
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "COMPACTED_BY_" + req.Model}}, nil
		}
		return respond(ctx, textReply("reply "+strings.Repeat("r", 120), llm.Usage{}), onDelta)
	})
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": p})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn 1 "+strings.Repeat("x", 150))
	h.chat(t, detail.ID, "turn 2 "+strings.Repeat("y", 150))

	model := "alt"
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Model: &model}); err != nil {
		t.Fatalf("patch session model: %v", err)
	}
	entry, err := h.rt.CompactSession(context.Background(), detail.ID, "")
	if err != nil || !strings.Contains(entry.Summary, "COMPACTED_BY_m2") {
		t.Fatalf("expected compaction via the patched session model alt/m2, got %+v err=%v", entry, err)
	}
	if last := p.lastRequest(); !isCompactionRequest(last) || last.Model != "m2" {
		t.Fatalf("expected the compaction request routed to model m2, got %+v", last)
	}
}

func TestAutoCompactionUsesDedicatedCompactionModel(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["cmp"] = store.ProviderConfig{Type: "openai", BaseURL: "http://cmp/v1"}
	cfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1", ContextWindow: 1000}
	cfg.Models["small"] = store.ModelConfig{Provider: "cmp", Model: "s1"}
	cfg.Agent.Compaction = store.CompactionConfig{Model: "small", ReserveTokens: 200, KeepRecentTokens: 50}

	chat := &scriptedProvider{}
	chat.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{}, errors.New("chat provider must not handle compaction")
		}
		return respond(ctx, textReply("reply "+strings.Repeat("r", 300), llm.Usage{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850}), onDelta)
	})
	compactor := &scriptedProvider{}
	compactor.setHandler(func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if !isCompactionRequest(req) {
			return llm.ChatResponse{}, errors.New("compactor must only receive compaction requests")
		}
		return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "DEDICATED_AUTO_SUMMARY"}}, nil
	})
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": chat, "cmp": compactor})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn 1 "+strings.Repeat("u", 300))

	events := h.chat(t, detail.ID, "turn 2 "+strings.Repeat("v", 300))
	found := false
	for _, ev := range events {
		if ev.Type == agent.EventCompactionEnd && ev.Trigger == "auto" && ev.Compaction != nil && ev.Compaction.Summary == "DEDICATED_AUTO_SUMMARY" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected auto compaction from the dedicated model, got %v", eventTypes(events))
	}
	if len(compactor.requests) != 1 || compactor.requests[0].Model != "s1" {
		t.Fatalf("expected one compaction request on model s1, got %+v", compactor.requests)
	}
	for _, req := range chat.requests {
		if isCompactionRequest(req) {
			t.Fatal("auto compaction silently fell back to the chat provider")
		}
	}
}

func TestConcurrentChatAndCompactionStayIsolatedPerSession(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan struct{})
	gate := newReleaseGate(t)
	var startOnce sync.Once
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "B_SUMMARY"}}, nil
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role == llm.RoleUser && last.Content == "hold-A" {
			startOnce.Do(func() { close(started) })
			gate.wait()
			return respond(ctx, textReply("done-A", llm.Usage{}), onDelta)
		}
		return respond(ctx, textReply("reply-B "+strings.Repeat("b", 150), llm.Usage{}), onDelta)
	})
	detailA := h.createSession(t, "local")
	detailB := h.createSession(t, "local")
	h.chat(t, detailB.ID, "turn 1 B")
	h.chat(t, detailB.ID, "turn 2 B")

	held := startChat(h, detailA.ID, "hold-A")
	awaitSignal(t, started)
	entry, err := h.rt.CompactSession(context.Background(), detailB.ID, "")
	if err != nil || entry.Summary != "B_SUMMARY" {
		t.Fatalf("expected session B compaction while A runs, got %+v err=%v", entry, err)
	}
	gate.release()
	first := await(t, "the held session A chat", held)
	if first.err != nil || !hasEventType(first.events, agent.EventDone) {
		t.Fatalf("session A failed during concurrent compaction on B: err=%v events=%v", first.err, eventTypes(first.events))
	}
	storedA, err := h.rt.GetSession(detailA.ID)
	if err != nil {
		t.Fatalf("get session A: %v", err)
	}
	storedB, err := h.rt.GetSession(detailB.ID)
	if err != nil {
		t.Fatalf("get session B: %v", err)
	}
	if len(storedA.Compactions) != 0 || len(storedB.Compactions) != 1 {
		t.Fatalf("unexpected cross-session compactions: A=%d B=%d", len(storedA.Compactions), len(storedB.Compactions))
	}
}

func TestManualCompactionWorksWhileAutoCompactionIsDisabled(t *testing.T) {
	disabled := false
	cfg := testConfig()
	cfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1", ContextWindow: 1000}
	cfg.Agent.Compaction = store.CompactionConfig{Enabled: &disabled, ReserveTokens: 200, KeepRecentTokens: 50}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "MANUAL_WHILE_DISABLED"}}, nil
		}
		return respond(ctx, textReply("reply "+strings.Repeat("r", 300), llm.Usage{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850}), onDelta)
	})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn 1 "+strings.Repeat("u", 300))
	second := h.chat(t, detail.ID, "turn 2 "+strings.Repeat("v", 300))
	if hasEventType(second, agent.EventCompactionStart) {
		t.Fatalf("auto compaction must stay disabled, got %v", eventTypes(second))
	}

	entry, err := h.rt.CompactSession(context.Background(), detail.ID, "")
	if err != nil || entry.Trigger != "manual" || entry.Summary != "MANUAL_WHILE_DISABLED" {
		t.Fatalf("manual compaction must keep working while disabled, got %+v err=%v", entry, err)
	}
	third := h.chat(t, detail.ID, "turn 3 "+strings.Repeat("w", 300))
	if hasEventType(third, agent.EventCompactionStart) {
		t.Fatalf("auto compaction must remain disabled after manual compaction, got %v", eventTypes(third))
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil || len(stored.Compactions) != 1 || stored.Compactions[0].Trigger != "manual" {
		t.Fatalf("expected only the manual compaction persisted, got %+v err=%v", stored.Compactions, err)
	}
}

func TestRedactRunErrorHelper(t *testing.T) {
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.APIKey = "abc"
	cfg.Providers["p"] = pcfg
	sentinel := errors.New("sentinel")
	plain := errors.New("plain failure")
	if got := redactRunError(cfg, "local", plain); !errors.Is(got, plain) || strings.Contains(got.Error(), "***") {
		t.Fatalf("error without key must be returned unchanged, got %v", got)
	}
	noKeyCfg := testConfig()
	leaked := errors.New("key abc rejected")
	if got := redactRunError(noKeyCfg, "local", leaked); !errors.Is(got, leaked) || strings.Contains(got.Error(), "***") {
		t.Fatalf("configuration without key must be a no-op, got %v", got)
	}
	wrapped := fmt.Errorf("upstream abc rejected: %w", sentinel)
	redacted := redactRunError(cfg, "local", wrapped)
	if redacted.Error() == wrapped.Error() || strings.Contains(redacted.Error(), "abc") || !strings.Contains(redacted.Error(), "***") {
		t.Fatalf("unexpected redacted error: %v", redacted)
	}
	if !errors.Is(redacted, sentinel) || !errors.Is(redacted, wrapped) {
		t.Fatalf("redaction must preserve unwrapping: %v", redacted)
	}
	if got := redactRunText(cfg, "local", "abc failed"); got != "*** failed" {
		t.Fatalf("redactRunText = %q", got)
	}
	if got := redactRunText(noKeyCfg, "local", "abc failed"); got != "abc failed" {
		t.Fatalf("redactRunText without key = %q", got)
	}
}

func TestChatRedactsShortKeyInErrorEventAndReturnedError(t *testing.T) {
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.APIKey = "abc"
	cfg.Providers["p"] = pcfg
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	sentinel := errors.New("provider sentinel")
	h.providers["p"].setHandler(func(context.Context, int, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return llm.ChatResponse{}, fmt.Errorf("provider rejected key abc: %w", sentinel)
	})
	detail := h.createSession(t, "local")
	var events []Event
	err := h.rt.Chat(context.Background(), detail.ID, "hello", func() {}, func(ev Event) {
		events = append(events, ev)
	})
	if err == nil || strings.Contains(err.Error(), "abc") || !strings.Contains(err.Error(), "***") || !errors.Is(err, sentinel) {
		t.Fatalf("returned chat error must be redacted and preserve unwrap, got %v", err)
	}
	foundErrorEvent := false
	for _, ev := range events {
		if ev.Type == agent.EventError {
			foundErrorEvent = true
			if strings.Contains(ev.Error, "abc") || !strings.Contains(ev.Error, "***") {
				t.Fatalf("emitted error event leaked or missed redaction: %+v", ev)
			}
		}
	}
	if !foundErrorEvent {
		t.Fatalf("expected an error event, got %v", eventTypes(events))
	}
}

func TestChatRedactsShortKeyInErrorToolOutput(t *testing.T) {
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.APIKey = "abc"
	cfg.Providers["p"] = pcfg
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(
		toolReply("tc1", "read", `{"path":"abc"}`, llm.Usage{}),
		textReply("done", llm.Usage{}),
	)
	detail := h.createSession(t, "local")
	var events []Event
	if err := h.rt.Chat(context.Background(), detail.ID, "hello", func() {}, func(ev Event) {
		events = append(events, ev)
	}); err != nil {
		t.Fatalf("chat: %v", err)
	}
	found := false
	for _, ev := range events {
		if ev.Type != agent.EventToolResult {
			continue
		}
		found = true
		if !ev.IsError || !strings.Contains(ev.Output, "***") || strings.Contains(ev.Output, "abc") {
			t.Fatalf("error tool output must be redacted, got %+v", ev)
		}
	}
	if !found {
		t.Fatalf("expected a tool result event, got %v", eventTypes(events))
	}
}

func TestCompactSessionRedactsShortKeys(t *testing.T) {
	seedEntries := func(t *testing.T, h *harness, id string) {
		t.Helper()
		sess, err := h.rt.lookup(id)
		if err != nil {
			t.Fatal(err)
		}
		sess.mu.Lock()
		sess.entries = measuredTranscript()
		sess.mu.Unlock()
	}

	t.Run("chat model key", func(t *testing.T) {
		cfg := testConfig()
		pcfg := cfg.Providers["p"]
		pcfg.APIKey = "abc"
		cfg.Providers["p"] = pcfg
		h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		sentinel := errors.New("compact sentinel")
		h.providers["p"].setHandler(func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if !isCompactionRequest(req) {
				return llm.ChatResponse{}, errors.New("unexpected chat call")
			}
			return llm.ChatResponse{}, fmt.Errorf("compaction rejected key abc: %w", sentinel)
		})
		detail := h.createSession(t, "local")
		seedEntries(t, h, detail.ID)
		_, err := h.rt.CompactSession(context.Background(), detail.ID, "")
		if err == nil || strings.Contains(err.Error(), "abc") || !strings.Contains(err.Error(), "***") || !errors.Is(err, sentinel) {
			t.Fatalf("compaction error must be redacted and preserve unwrap, got %v", err)
		}
	})

	t.Run("dedicated compaction model key", func(t *testing.T) {
		cfg := testConfig()
		pcfg := cfg.Providers["p"]
		pcfg.APIKey = "abc"
		cfg.Providers["p"] = pcfg
		cfg.Providers["cmp"] = store.ProviderConfig{Type: "openai", BaseURL: "http://cmp/v1", APIKey: "xyz"}
		cfg.Models["small"] = store.ModelConfig{Provider: "cmp", Model: "s1"}
		cfg.Agent.Compaction.Model = "small"
		chat := &scriptedProvider{}
		compactor := &scriptedProvider{}
		sentinel := errors.New("compact sentinel")
		compactor.setHandler(func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if !isCompactionRequest(req) {
				return llm.ChatResponse{}, errors.New("unexpected chat call")
			}
			return llm.ChatResponse{}, fmt.Errorf("chat key abc and compaction key xyz rejected: %w", sentinel)
		})
		h := newHarness(t, cfg, map[string]*scriptedProvider{"p": chat, "cmp": compactor})
		detail := h.createSession(t, "local")
		seedEntries(t, h, detail.ID)
		_, err := h.rt.CompactSession(context.Background(), detail.ID, "")
		if err == nil || strings.Contains(err.Error(), "abc") || strings.Contains(err.Error(), "xyz") || !strings.Contains(err.Error(), "***") || !errors.Is(err, sentinel) {
			t.Fatalf("dedicated compaction error must redact both keys and preserve unwrap, got %v", err)
		}
	})
}
