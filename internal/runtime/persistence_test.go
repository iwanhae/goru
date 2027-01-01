package runtime

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

func (h *harness) sessionPath(id string) string {
	return filepath.Join(h.st.SessionsDir(), id+".jsonl")
}

func makeReadOnly(t *testing.T, path string) {
	t.Helper()
	requireUnprivileged(t)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
}

func makeSessionRemovalFail(t *testing.T, h *harness, id string) func() {
	t.Helper()
	release := injectSessionRemovalFailure(t, h, id)
	var once sync.Once
	restore := func() { once.Do(release) }
	t.Cleanup(restore)
	return restore
}

func makeSessionsDirUnreadable(t *testing.T, dir string) {
	t.Helper()
	release := injectSessionsDirUnreadable(t, dir)
	t.Cleanup(release)
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return bytes.Count(raw, []byte{'\n'})
}

func discoveringHarness(t *testing.T, p *scriptedProvider, sessionID string, entries ...store.MessageEntry) *harness {
	t.Helper()
	cfg := testConfig()
	cfg.Agent.DefaultModel = ""
	cfg.Models = map[string]store.ModelConfig{}
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "http://p/v1", AutoDiscover: true}
	deps := buildDependencies(t, "", "", map[string]*scriptedProvider{"p": p})
	deps.writeConfig(t, cfg)
	if err := deps.store.CreateSession(store.SessionMeta{ID: sessionID, Workdir: deps.workdir, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("seed session without a model: %v", err)
	}
	if len(entries) > 0 {
		if _, err := deps.store.AppendCommit(sessionID, store.Commit{Messages: entries}); err != nil {
			t.Fatalf("seed transcript: %v", err)
		}
	}
	return startHarness(t, deps, map[string]*scriptedProvider{"p": p})
}

func TestChatFailsBeforeStreamingWhenTheTurnCannotBePersisted(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(textReply("ok", llm.Usage{}), textReply("ok", llm.Usage{}))
	detail := h.createSession(t, "local")
	makeReadOnly(t, h.sessionPath(detail.ID))

	started := false
	err := chatSession(h, detail.ID, "hello", func() { started = true }, nil)
	if err == nil || !strings.Contains(err.Error(), "persist turn") {
		t.Fatalf("expected the turn write to fail before streaming, got %v", err)
	}
	if started || h.providers["p"].requestCount() != 0 {
		t.Fatalf("nothing may start before the transcript is durable: started=%v requests=%d", started, h.providers["p"].requestCount())
	}
	if stored, err := h.rt.GetSession(detail.ID); err != nil || len(stored.Messages) != 0 || stored.Title != "" {
		t.Fatalf("memory must not run ahead of disk: %+v err=%v", stored, err)
	}

	if err := os.Chmod(h.sessionPath(detail.ID), 0o600); err != nil {
		t.Fatalf("restore session file: %v", err)
	}
	if !hasEventType(h.chat(t, detail.ID, "turn one"), agent.EventDone) {
		t.Fatal("expected the session to be usable again after the write failure")
	}

	makeReadOnly(t, h.sessionPath(detail.ID))
	started = false
	err = chatSession(h, detail.ID, "turn two", func() { started = true }, nil)
	if err == nil || !strings.Contains(err.Error(), "persist turn") {
		t.Fatalf("expected the turn write to fail before streaming, got %v", err)
	}
	if started || h.providers["p"].requestCount() != 1 {
		t.Fatalf("the provider must not be called for an unpersisted turn: started=%v requests=%d", started, h.providers["p"].requestCount())
	}
	if stored, _ := h.rt.GetSession(detail.ID); len(stored.Messages) != 2 || stored.Title != "turn one" {
		t.Fatalf("unexpected session state after the failed turn: %+v", stored)
	}
}

func TestChatLeavesNothingBehindWhenTheFirstTurnCannotBePersisted(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	transcript := h.sessionPath(detail.ID)
	linesBefore := countLines(t, transcript)
	makeReadOnly(t, transcript)

	err := chatSession(h, detail.ID, "first message", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "persist turn") {
		t.Fatalf("expected the turn write to fail, got %v", err)
	}
	if h.providers["p"].requestCount() != 0 {
		t.Fatalf("the provider must not be called for an unpersisted turn, got %d requests", h.providers["p"].requestCount())
	}
	if got := countLines(t, transcript); got != linesBefore {
		t.Fatalf("a rejected turn must not add records, had %d lines and got %d", linesBefore, got)
	}
	list := h.rt.ListSessions()
	if len(list) != 1 || list[0].Title != "" || !list[0].UpdatedAt.Equal(detail.UpdatedAt) {
		t.Fatalf("memory must not run ahead of disk: %+v", list)
	}

	restarted := h.restart(t)
	list = restarted.rt.ListSessions()
	if len(list) != 1 || list[0].ID != detail.ID || list[0].Title != "" {
		t.Fatalf("a reload must show no title and zero messages: %+v", list)
	}
	persisted, err := restarted.st.LoadSession(detail.ID)
	if err != nil || persisted.Meta.Title != "" || len(persisted.Messages) != 0 {
		t.Fatalf("a reload must show no title and zero messages: %+v err=%v", persisted, err)
	}
}

func TestChatWithInvalidRunRequestFailsTheTurnVisibly(t *testing.T) {
	deps := buildDependencies(t, "", "", nil)
	deps.factory = func(string, store.ProviderConfig) (provider, error) { return nil, nil }
	deps.writeConfig(t, testConfig())
	h := startHarness(t, deps, nil)
	detail := h.createSession(t, "local")

	err := chatSession(h, detail.ID, "hello", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "agent: provider is required") {
		t.Fatalf("expected the run request validation to fail the turn, got %v", err)
	}
	stored, getErr := h.rt.GetSession(detail.ID)
	if getErr != nil || stored.Status != "idle" || stored.Title != "hello" || len(stored.Messages) != 1 {
		t.Fatalf("the failed turn must settle visibly without leaving the session locked: %+v err=%v", stored, getErr)
	}
	if len(h.providers) != 0 {
		t.Fatal("no provider should be used")
	}
}

func TestChatFailsTheRunWhenStepMessagesCannotBePersisted(t *testing.T) {
	requireUnprivileged(t)
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	h.providers["p"].setQueueHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if err := os.Chmod(h.sessionPath(detail.ID), 0o400); err != nil {
			return llm.ChatResponse{}, err
		}
		return respond(ctx, textReply("partial answer", llm.Usage{TotalTokens: 5}), onDelta)
	})

	res := h.chatRun(t, detail.ID, "hello")
	if res.err == nil || !strings.Contains(res.err.Error(), "permission denied") {
		t.Fatalf("expected the persistence failure to fail the run, got %v", res.err)
	}
	events := res.events
	if got, want := strings.Join(eventTypes(events), ","), "step_start,assistant_delta,error"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
	if !strings.Contains(events[len(events)-1].Error, "persist step messages") {
		t.Fatalf("expected the persistence failure in the error event, got %+v", events[len(events)-1])
	}
	if err := os.Chmod(h.sessionPath(detail.ID), 0o600); err != nil {
		t.Fatalf("restore session file: %v", err)
	}
	if stored, _ := h.rt.GetSession(detail.ID); len(stored.Messages) != 1 {
		t.Fatalf("only the durable user message may remain, got %+v", stored.Messages)
	}
}

func TestCompactAndPatchPersistBeforeCommittingToMemory(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(textReply("reply", llm.Usage{}), textReply("reply", llm.Usage{}))
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn one")
	h.chat(t, detail.ID, "turn two")
	makeReadOnly(t, h.sessionPath(detail.ID))

	if _, err := compactSession(h, detail.ID, ""); err == nil || !strings.Contains(err.Error(), "persist turn") {
		t.Fatalf("expected the compaction write to fail, got %v", err)
	}
	title := "Renamed"
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &title}); err == nil || !strings.Contains(err.Error(), "persist session meta") {
		t.Fatalf("expected the meta write to fail, got %v", err)
	}
	if stored, _ := h.rt.GetSession(detail.ID); len(stored.Compactions) != 0 || stored.Title != "turn one" {
		t.Fatalf("memory must not run ahead of disk: %+v", stored)
	}

	if err := os.Chmod(h.sessionPath(detail.ID), 0o600); err != nil {
		t.Fatalf("restore session file: %v", err)
	}
	h.providers["p"].setQueue(textReply("reply", llm.Usage{}))
	events := h.chat(t, detail.ID, "turn three")
	if !hasEventType(events, agent.EventDone) {
		t.Fatalf("expected the session to keep working without the unpersisted compaction: %v", eventTypes(events))
	}
	if stored, _ := h.rt.GetSession(detail.ID); len(stored.Compactions) != 0 || stored.Title != "turn one" {
		t.Fatalf("unexpected session state after recovery: %+v", stored)
	}
}

func TestChatPrefixesAFailedAutoCompactionWriteOnce(t *testing.T) {
	requireUnprivileged(t)
	cfg := testConfig()
	cfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1", ContextWindow: 1000}
	cfg.Agent.Compaction.ReserveTokens = 200
	cfg.Agent.Compaction.KeepRecentTokens = 50
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	transcript := h.sessionPath(detail.ID)
	t.Cleanup(func() { _ = os.Chmod(transcript, 0o600) })

	h.providers["p"].setQueue(textReply(strings.Repeat("r", 300), llm.Usage{TotalTokens: 950}))
	h.chat(t, detail.ID, "turn one")
	h.providers["p"].setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			if err := os.Chmod(transcript, 0o400); err != nil {
				return llm.ChatResponse{}, err
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "SUMMARY"}}, nil
		}
		return respond(ctx, textReply("must not be reached", llm.Usage{}), onDelta)
	})

	res := h.chatRun(t, detail.ID, "turn two")
	if res.err == nil || !strings.Contains(res.err.Error(), "permission denied") {
		t.Fatalf("expected the compaction write failure to fail the turn, got %v", res.err)
	}
	if got, want := res.err.Error(), "run agent: auto compaction: persist compaction: "; !strings.HasPrefix(got, want) || strings.Count(got, "persist compaction") != 1 {
		t.Fatalf("the failure must reach the caller with each layer prefixed once, got %q\nwant prefix %q", got, want)
	}
	if got, wantEvent := strings.Join(eventTypes(res.events), ","), "step_start,compaction_start,error"; got != wantEvent {
		t.Fatalf("event stream mismatch: got %s want %s", got, wantEvent)
	}
	if stored, _ := h.rt.GetSession(detail.ID); len(stored.Compactions) != 0 {
		t.Fatalf("an unpersisted compaction must not be committed to memory: %+v", stored.Compactions)
	}
}

func TestSubagentTerminalPersistFailureReleasesSlotAndPumpsParent(t *testing.T) {
	requireUnprivileged(t)
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	parent := h.createSession(t, "local")
	firstChmodded := make(chan struct{})
	releaseFirst := newReleaseGate(t)
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "<subagent-result") {
			return respond(ctx, textReply("parent ack", llm.Usage{}), onDelta)
		}
		switch last {
		case "failing":
			if err := os.Chmod(h.sessionPath(req.SessionID), 0o400); err != nil {
				return llm.ChatResponse{}, err
			}
			close(firstChmodded)
			releaseFirst.wait()
			return respond(ctx, textReply("cannot persist", llm.Usage{}), onDelta)
		case "second":
			return respond(ctx, textReply("second done", llm.Usage{}), onDelta)
		default:
			return llm.ChatResponse{}, errors.New("unexpected prompt " + last)
		}
	})

	firstID := scheduleSubagent(t, h, parent.ID, "failing child", "failing")
	firstPath := h.sessionPath(firstID)
	t.Cleanup(func() { _ = os.Chmod(firstPath, 0o600) })
	awaitSignal(t, firstChmodded)
	secondID := scheduleSubagent(t, h, parent.ID, "second child", "second")
	awaitChildStatus(t, h, parent.ID, secondID, tool.SubagentQueued)
	releaseFirst.release()

	awaitChildStatus(t, h, parent.ID, firstID, tool.SubagentIdle)
	awaitChildStatus(t, h, parent.ID, secondID, tool.SubagentIdle)
	waitForCondition(t, "parent continuation after terminal persist failure", func() bool {
		detail, err := h.rt.GetSession(parent.ID)
		return err == nil && len(notificationEntriesOf(detail.Messages)) >= 1 && sessionHasAssistantContent(detail, "parent ack")
	})
	first, err := h.rt.GetSession(firstID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "idle" || first.LastTurn == nil || first.LastTurn.State != string(store.TurnFailed) || !strings.Contains(first.LastTurn.Error, "permission denied") {
		t.Fatalf("terminal persist failure must stay visible in memory as a failed turn, got %+v", first.LastTurn)
	}
	second, err := h.rt.GetSession(secondID)
	if err != nil {
		t.Fatal(err)
	}
	if second.Status != "idle" || second.LastTurn == nil || second.LastTurn.State != string(store.TurnCompleted) {
		t.Fatalf("terminal persist failure must release the child slot for queued work, got %+v", second.LastTurn)
	}
	found := false
	for _, entry := range sessionNotificationEntries(t, h, parent.ID) {
		if entry.SubagentResult != nil && entry.SubagentResult.TaskID == firstID && entry.SubagentResult.IsError() && entry.SubagentResult.Status == store.SubagentStatusFailed {
			found = true
		}
	}
	if !found {
		t.Fatalf("parent pump must deliver the failed child result after terminal persist failure, got %+v", notificationEntriesOf(mustSession(t, h, parent.ID).Messages))
	}
}

func mustSession(t *testing.T, h *harness, id string) SessionDetail {
	t.Helper()
	detail, err := h.rt.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	return detail
}

func TestDeleteSessionKeepsTheSessionWhenFileRemovalFails(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	restore := makeSessionRemovalFail(t, h, detail.ID)

	if err := h.rt.DeleteSession(detail.ID); err == nil || !strings.Contains(err.Error(), "delete session file") {
		t.Fatalf("expected the file removal to fail, got %v", err)
	}
	if list := h.rt.ListSessions(); len(list) != 1 || list[0].ID != detail.ID {
		t.Fatalf("a session that is still on disk must stay listed: %+v", list)
	}
	if _, err := h.rt.GetSession(detail.ID); err != nil {
		t.Fatalf("expected the session to remain reachable: %v", err)
	}

	restore()
	if err := h.rt.DeleteSession(detail.ID); err != nil {
		t.Fatalf("delete session after restoring permissions: %v", err)
	}
	if _, err := os.Stat(h.sessionPath(detail.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected JSONL removed once the directory is writable again, got %v", err)
	}
}

func TestDeleteSessionFailureLeavesTheRunningTurnAlone(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	release := newReleaseGate(t)
	runCtxErr := make(chan error, 1)
	started := make(chan struct{})
	var once sync.Once
	h.providers["p"].setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		once.Do(func() { close(started) })
		release.wait()
		runCtxErr <- ctx.Err()
		return respond(ctx, textReply("kept running", llm.Usage{}), onDelta)
	})
	held := startChat(h, detail.ID, "keep me running")
	awaitSignal(t, started)

	restore := makeSessionRemovalFail(t, h, detail.ID)
	if err := h.rt.DeleteSession(detail.ID); err == nil || !strings.Contains(err.Error(), "delete session file") {
		t.Fatalf("expected the file removal to fail, got %v", err)
	}
	if list := h.rt.ListSessions(); len(list) != 1 || list[0].ID != detail.ID {
		t.Fatalf("a session that is still on disk must stay listed: %+v", list)
	}
	if _, err := h.rt.GetSession(detail.ID); err != nil {
		t.Fatalf("expected the session to remain reachable: %v", err)
	}

	release.release()
	if err := await(t, "the running turn to observe its context after the failed delete", runCtxErr); err != nil {
		t.Fatalf("a failed delete must not cancel the in-flight turn, got %v", err)
	}
	first := await(t, "the in-flight turn to complete", held)
	if first.err != nil || !hasEventType(first.events, agent.EventDone) {
		t.Fatalf("expected the in-flight turn to complete after the failed delete, got err=%v events=%v", first.err, eventTypes(first.events))
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil || stored.Title != "keep me running" || storedRoles(stored.Messages) != "user,assistant" {
		t.Fatalf("expected the finished turn on disk and in memory: %+v err=%v", stored, err)
	}

	restore()
	if err := h.rt.DeleteSession(detail.ID); err != nil {
		t.Fatalf("delete session after restoring permissions: %v", err)
	}
	if _, err := os.Stat(h.sessionPath(detail.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected JSONL removed, got %v", err)
	}
	if _, err := h.rt.GetSession(detail.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound after delete, got %v", err)
	}
}

func TestChatOpeningATurnOnADeletedTranscriptReportsNotFound(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	if err := os.Remove(h.sessionPath(detail.ID)); err != nil {
		t.Fatalf("remove transcript behind the registry: %v", err)
	}

	err := chatSession(h, detail.ID, "turn after the delete", func() {
		t.Error("onStart must not fire for a turn that cannot be persisted")
	}, nil)
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for a deleted transcript, got %v", err)
	}
	if h.providers["p"].requestCount() != 0 {
		t.Fatalf("the provider must not be called, got %d requests", h.providers["p"].requestCount())
	}
	if _, err := os.Stat(h.sessionPath(detail.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a turn must never recreate a deleted transcript, got %v", err)
	}
	if list := h.rt.ListSessions(); len(list) != 1 || list[0].Title != "" {
		t.Fatalf("memory must not run ahead of disk: %+v", list)
	}
}

func TestCancelSessionInterruptsManualCompaction(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	started := make(chan struct{})
	var once sync.Once
	h.providers["p"].setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		return respond(ctx, textReply("reply "+strings.Repeat("r", 120), llm.Usage{}), onDelta)
	})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn one")
	h.chat(t, detail.ID, "turn two")
	t.Cleanup(func() { _, _ = h.rt.CancelSession(detail.ID) })

	done := make(chan error, 1)
	go func() {
		_, err := compactSession(h, detail.ID, "")
		done <- err
	}()
	awaitSignal(t, started)

	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || !cancelled {
		t.Fatalf("expected cancelled=true during manual compaction, got %v err=%v", cancelled, err)
	}
	if err := await(t, "the cancelled compaction to return", done); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected the compaction to be cancelled, got %v", err)
	}
	if stored, _ := h.rt.GetSession(detail.ID); len(stored.Compactions) != 0 {
		t.Fatalf("a cancelled compaction must not be committed: %+v", stored.Compactions)
	}
}

func TestChatReportsNotFoundWhenSessionIsDeletedDuringModelResolution(t *testing.T) {
	p := &scriptedProvider{models: infos("dynamic")}
	const sessionID = "0123456789abcdef"
	h := discoveringHarness(t, p, sessionID)
	t.Cleanup(func() { _, _ = h.rt.CancelSession(sessionID) })

	entered := make(chan struct{})
	var once sync.Once
	p.setListHook(func(ctx context.Context) ([]llm.ModelInfo, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return nil, ctx.Err()
	})

	done := make(chan error, 1)
	go func() {
		done <- chatSession(h, sessionID, "hello", func() {}, nil)
	}()
	awaitSignal(t, entered)

	if err := h.rt.DeleteSession(sessionID); err != nil {
		t.Fatalf("delete session during resolution: %v", err)
	}
	if err := await(t, "the chat of the deleted session to return", done); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound after the session vanished, got %v", err)
	}
	if p.requestCount() != 0 {
		t.Fatalf("the model must not be called for a deleted session, got %d requests", p.requestCount())
	}
}

func TestUsageBaselineIndexIsRelativeToTheActiveWindow(t *testing.T) {
	entry := func(role llm.Role, content string, total int) store.MessageEntry {
		item := store.MessageEntry{Message: llm.Message{Role: role, Content: content}}
		if total > 0 {
			item.Usage = &llm.Usage{TotalTokens: total}
		}
		return item
	}
	entries := []store.MessageEntry{
		entry(llm.RoleUser, "turn one", 0),
		entry(llm.RoleAssistant, "reply one", 850),
		entry(llm.RoleUser, "turn two", 0),
		entry(llm.RoleAssistant, "reply two", 850),
		entry(llm.RoleUser, "turn three", 0),
		entry(llm.RoleAssistant, "reply three", 10),
	}
	compactions := []store.CompactionEntry{{ID: "c1", Trigger: "manual", FirstKeptIndex: 2, AtMessageIndex: 4}}

	raw, latest, baseIndex := activeWindow(entries, compactions)
	if baseIndex != 2 || len(raw) != 4 {
		t.Fatalf("unexpected active window: baseIndex=%d len=%d", baseIndex, len(raw))
	}
	baseline := usageBaseline(entries, baseIndex, latest)
	if baseline == nil || baseline.Usage.TotalTokens != 10 {
		t.Fatalf("expected only the post-compaction usage to seed the estimate, got %+v", baseline)
	}
	if baseline.Index != len(raw)-1 || raw[baseline.Index].Message.Content != "reply three" {
		t.Fatalf("baseline index must point at the measured message inside the active window, got index=%d pointing at %q", baseline.Index, raw[baseline.Index].Message.Content)
	}

	if before := usageBaseline(entries[:4], 2, latest); before != nil {
		t.Fatalf("usage measured before the compaction must be ignored, got %+v", before)
	}
}

func TestPatchSessionRejectsOverlongTitle(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	title := strings.Repeat("t", userTitleMaxRunes+1)
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &title}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for an overlong title, got %v", err)
	}
	title = strings.Repeat("t", userTitleMaxRunes)
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &title}); err != nil {
		t.Fatalf("a title at the cap must be accepted: %v", err)
	}
}

func malformedToolHistoryEntries() []store.MessageEntry {
	return []store.MessageEntry{
		{Message: llm.Message{Role: llm.RoleUser, Content: "first"}},
		{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "read", Arguments: `{"path":"x"}`},
			{ID: "c2", Name: "read", Arguments: `{"path":"y"}`},
		}}},
		{Message: llm.Message{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "read", Content: "only one result"}},
	}
}

func newMalformedHistoryHarness(t *testing.T, sessionID string) *harness {
	t.Helper()
	return newSeededSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}}, func(st *store.Store, workdir string) {
		now := time.Now().UTC()
		if err := st.CreateSession(store.SessionMeta{ID: sessionID, Workdir: workdir, Model: "local", Shell: "auto", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AppendCommit(sessionID, store.Commit{Messages: malformedToolHistoryEntries()}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPersistedMalformedToolHistoryFailsTheTurnExplicitly(t *testing.T) {
	const sessionID = "1111222233334444"
	h := newMalformedHistoryHarness(t, sessionID)
	res := h.chatRun(t, sessionID, "continue")
	if res.err == nil || !strings.Contains(res.err.Error(), "has no matching tool result") {
		t.Fatalf("malformed persisted history must fail the turn explicitly, got %v", res.err)
	}
	if h.providers["p"].requestCount() != 0 {
		t.Fatalf("malformed history must fail before calling the provider, got %d requests", h.providers["p"].requestCount())
	}
	detail, err := h.rt.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.LastTurn == nil || detail.LastTurn.State != string(store.TurnFailed) || !strings.Contains(detail.LastTurn.Error, "has no matching tool result") {
		t.Fatalf("turn failure must expose the history validation error, got %+v", detail.LastTurn)
	}
	if got, want := storedRoles(detail.Messages), "user,assistant,tool,user"; got != want {
		t.Fatalf("failed turn must not synthesize a tool result after the new user message: got roles %s want %s (%+v)", got, want, detail.Messages)
	}
	if last := detail.Messages[len(detail.Messages)-1]; last.Role != llm.RoleUser || last.Content != "continue" {
		t.Fatalf("the new user message must remain the transcript tail: %+v", last)
	}

	restarted := h.restart(t)
	again := restarted.chatRun(t, sessionID, "continue again")
	if again.err == nil || !strings.Contains(again.err.Error(), "has no matching tool result") || strings.Contains(again.err.Error(), "does not match any assistant tool call") {
		t.Fatalf("reloaded malformed history must keep reporting the original validation error, got %v", again.err)
	}
	stored, err := restarted.st.LoadSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := storedRoles(stored.Messages), "user,assistant,tool,user,user"; got != want {
		t.Fatalf("no synthetic tool result may be appended after either user message: got roles %s want %s (%+v)", got, want, stored.Messages)
	}
}

func TestManualCompactRejectsMalformedPersistedHistory(t *testing.T) {
	const sessionID = "5555666677778888"
	h := newMalformedHistoryHarness(t, sessionID)
	p := h.providers["p"]
	_, err := compactSession(h, sessionID, "")
	if err == nil || !strings.Contains(err.Error(), "has no matching tool result") {
		t.Fatalf("manual compaction must reject malformed history explicitly, got %v", err)
	}
	if p.requestCount() != 0 {
		t.Fatalf("malformed history compaction must not call any provider, got %d requests", p.requestCount())
	}
	detail, err := h.rt.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Compactions) != 0 || detail.LastTurn == nil || detail.LastTurn.State != string(store.TurnFailed) || !strings.Contains(detail.LastTurn.Error, "has no matching tool result") {
		t.Fatalf("failed manual compaction must persist nothing and stay visible: %+v last=%+v", detail.Compactions, detail.LastTurn)
	}
	persisted, err := h.st.LoadSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted.Compactions) != 0 {
		t.Fatalf("failed manual compaction must not persist a compaction: %+v", persisted.Compactions)
	}
}

func TestCommitUpdatedAtMatchesReloadedMetaForNonMonotonicMessages(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	newer := time.Now().UTC().Add(2 * time.Hour)
	older := time.Now().UTC().Add(time.Hour)

	h.rt.mu.Lock()
	sess := h.rt.sessions[detail.ID]
	_, err := h.rt.appendCommitLocked(sess, store.Commit{Messages: []store.MessageEntry{
		{Message: llm.Message{Role: llm.RoleUser, Content: "newer first"}, Timestamp: newer},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: "older last"}, Timestamp: older},
	}})
	inMemory := sess.meta.UpdatedAt
	h.rt.mu.Unlock()
	if err != nil {
		t.Fatalf("append non-monotonic commit: %v", err)
	}
	if !inMemory.Equal(newer) {
		t.Fatalf("in-memory updated_at must use the max commit timestamp %v, got %v", newer, inMemory)
	}
	stored, err := h.st.LoadSession(detail.ID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if !stored.Meta.UpdatedAt.Equal(inMemory) {
		t.Fatalf("reloaded updated_at must match in-memory updated_at: loaded=%v memory=%v", stored.Meta.UpdatedAt, inMemory)
	}
	reloadedDetail, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reloadedDetail.UpdatedAt.Equal(inMemory) {
		t.Fatalf("session detail updated_at must match in-memory updated_at: detail=%v memory=%v", reloadedDetail.UpdatedAt, inMemory)
	}
}
