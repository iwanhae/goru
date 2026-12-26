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
)

func (h *harness) sessionPath(id string) string {
	return filepath.Join(h.st.SessionsDir(), id+".jsonl")
}

func makeReadOnly(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permission-based failures are not observable as root")
	}
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
}

func makeSessionsDirUnwritable(t *testing.T, h *harness) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permission-based failures are not observable as root")
	}
	if err := os.Chmod(h.st.SessionsDir(), 0o500); err != nil {
		t.Fatalf("chmod sessions dir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(h.st.SessionsDir(), 0o700) })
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
	if err := deps.store.CreateSession(store.SessionMeta{ID: sessionID, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("seed session without a model: %v", err)
	}
	if err := deps.store.AppendMessages(sessionID, entries...); err != nil {
		t.Fatalf("seed transcript: %v", err)
	}
	return startHarness(t, deps, map[string]*scriptedProvider{"p": p})
}

func TestChatFailsBeforeStreamingWhenTheTurnCannotBePersisted(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(textReply("ok", llm.Usage{}), textReply("ok", llm.Usage{}))
	detail := h.createSession(t, "local")
	makeReadOnly(t, h.sessionPath(detail.ID))

	started := false
	err := h.rt.Chat(context.Background(), detail.ID, "hello", func() { started = true }, nil)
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
	err = h.rt.Chat(context.Background(), detail.ID, "turn two", func() { started = true }, nil)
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

	err := h.rt.Chat(context.Background(), detail.ID, "first message", nil, nil)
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
	if len(list) != 1 || list[0].Title != "" || list[0].MessageCount != 0 || !list[0].UpdatedAt.Equal(detail.UpdatedAt) {
		t.Fatalf("memory must not run ahead of disk: %+v", list)
	}

	restarted := h.restart(t)
	list = restarted.rt.ListSessions()
	if len(list) != 1 || list[0].ID != detail.ID || list[0].Title != "" || list[0].MessageCount != 0 {
		t.Fatalf("a reload must show no title and zero messages: %+v", list)
	}
	persisted, err := restarted.st.LoadSession(detail.ID)
	if err != nil || persisted.Meta.Title != "" || persisted.Meta.MessageCount != 0 || len(persisted.Messages) != 0 {
		t.Fatalf("a reload must show no title and zero messages: %+v err=%v", persisted, err)
	}
}

func TestChatFailsTheRunWhenStepMessagesCannotBePersisted(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	h.providers["p"].setQueueHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if err := os.Chmod(h.sessionPath(detail.ID), 0o400); err != nil {
			return llm.ChatResponse{}, err
		}
		return respond(ctx, textReply("partial answer", llm.Usage{TotalTokens: 5}), onDelta)
	})
	if os.Geteuid() == 0 {
		t.Skip("permission-based failures are not observable as root")
	}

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

	if _, err := h.rt.CompactSession(context.Background(), detail.ID, ""); err == nil || !strings.Contains(err.Error(), "persist compaction") {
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

func TestDeleteSessionKeepsTheSessionWhenFileRemovalFails(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	makeSessionsDirUnwritable(t, h)

	if err := h.rt.DeleteSession(detail.ID); err == nil || !strings.Contains(err.Error(), "delete session file") {
		t.Fatalf("expected the file removal to fail, got %v", err)
	}
	if list := h.rt.ListSessions(); len(list) != 1 || list[0].ID != detail.ID {
		t.Fatalf("a session that is still on disk must stay listed: %+v", list)
	}
	if _, err := h.rt.GetSession(detail.ID); err != nil {
		t.Fatalf("expected the session to remain reachable: %v", err)
	}

	if err := os.Chmod(h.st.SessionsDir(), 0o700); err != nil {
		t.Fatalf("restore sessions dir: %v", err)
	}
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
	release := make(chan struct{})
	runCtxErr := make(chan error, 1)
	started := make(chan struct{})
	var once sync.Once
	h.providers["p"].setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		once.Do(func() { close(started) })
		<-release
		runCtxErr <- ctx.Err()
		return respond(ctx, textReply("kept running", llm.Usage{}), onDelta)
	})
	held := startChat(h, detail.ID, "keep me running")
	awaitSignal(t, started)

	makeSessionsDirUnwritable(t, h)
	if err := h.rt.DeleteSession(detail.ID); err == nil || !strings.Contains(err.Error(), "delete session file") {
		t.Fatalf("expected the file removal to fail, got %v", err)
	}
	if list := h.rt.ListSessions(); len(list) != 1 || list[0].ID != detail.ID {
		t.Fatalf("a session that is still on disk must stay listed: %+v", list)
	}
	if _, err := h.rt.GetSession(detail.ID); err != nil {
		t.Fatalf("expected the session to remain reachable: %v", err)
	}

	close(release)
	if err := <-runCtxErr; err != nil {
		t.Fatalf("a failed delete must not cancel the in-flight turn, got %v", err)
	}
	first := <-held
	if first.err != nil || !hasEventType(first.events, agent.EventDone) {
		t.Fatalf("expected the in-flight turn to complete after the failed delete, got err=%v events=%v", first.err, eventTypes(first.events))
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil || stored.Title != "keep me running" || storedRoles(stored.Messages) != "user,assistant" {
		t.Fatalf("expected the finished turn on disk and in memory: %+v err=%v", stored, err)
	}

	if err := os.Chmod(h.st.SessionsDir(), 0o700); err != nil {
		t.Fatalf("restore sessions dir: %v", err)
	}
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

	err := h.rt.Chat(context.Background(), detail.ID, "turn after the delete", func() {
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
	if list := h.rt.ListSessions(); len(list) != 1 || list[0].Title != "" || list[0].MessageCount != 0 {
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

	done := make(chan error, 1)
	go func() {
		_, err := h.rt.CompactSession(context.Background(), detail.ID, "")
		done <- err
	}()
	awaitSignal(t, started)

	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || !cancelled {
		t.Fatalf("expected cancelled=true during manual compaction, got %v err=%v", cancelled, err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected the compaction to be cancelled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("compaction kept running after cancel")
	}
	if stored, _ := h.rt.GetSession(detail.ID); len(stored.Compactions) != 0 {
		t.Fatalf("a cancelled compaction must not be committed: %+v", stored.Compactions)
	}
}

func TestChatReportsNotFoundWhenSessionIsDeletedDuringModelResolution(t *testing.T) {
	p := &scriptedProvider{models: []string{"dynamic"}}
	const sessionID = "0123456789abcdef"
	h := discoveringHarness(t, p, sessionID)

	entered := make(chan struct{})
	var once sync.Once
	p.setListHook(func(ctx context.Context) ([]string, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return nil, ctx.Err()
	})

	done := make(chan error, 1)
	go func() {
		done <- h.rt.Chat(context.Background(), sessionID, "hello", func() {}, nil)
	}()
	awaitSignal(t, entered)

	if err := h.rt.DeleteSession(sessionID); err != nil {
		t.Fatalf("delete session during resolution: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrSessionNotFound) {
			t.Fatalf("expected ErrSessionNotFound after the session vanished, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("chat kept running after its session was deleted")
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
	if baseline.Index != len(raw)-1 || raw[baseline.Index].Content != "reply three" {
		t.Fatalf("baseline index must point at the measured message inside the active window, got index=%d pointing at %q", baseline.Index, raw[baseline.Index].Content)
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
