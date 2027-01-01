package runtime

import (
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
	"goru/internal/record"
	"goru/internal/store"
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

func discoveringHarness(t *testing.T, p *scriptedProvider, sessionID string, records ...record.Record) *harness {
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
	for _, rec := range records {
		if _, _, err := deps.store.AppendRecord(sessionID, rec); err != nil {
			t.Fatalf("seed transcript: %v", err)
		}
	}
	return startHarness(t, deps, map[string]*scriptedProvider{"p": p})
}

func mustSession(t *testing.T, h *harness, id string) SessionDetail {
	t.Helper()
	detail, err := h.rt.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	return detail
}

func TestStartChatPersistsBeforeRunning(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(textReply("ok", llm.Usage{}), textReply("ok", llm.Usage{}))
	detail := h.createSession(t, "local")
	makeReadOnly(t, h.sessionPath(detail.ID))

	_, err := h.rt.StartChat(detail.ID, "hello")
	if err == nil || !strings.Contains(err.Error(), "persist input") {
		t.Fatalf("expected persist failure, got %v", err)
	}
	if h.providers["p"].requestCount() != 0 {
		t.Fatal("provider must not start before the user record is durable")
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil || len(stored.Records) != 1 || stored.Title != "" || stored.Status != SessionStatusIdle {
		t.Fatalf("memory must not run ahead of disk: %+v err=%v", stored, err)
	}
	if err := os.Chmod(h.sessionPath(detail.ID), 0o600); err != nil {
		t.Fatalf("restore session file: %v", err)
	}
	if !hasEventType(h.chat(t, detail.ID, "turn one"), agent.EventDone) {
		t.Fatal("expected session to work after write failure")
	}
}

func TestStartChatOpeningOnDeletedTranscriptReportsNotFound(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	if err := os.Remove(h.sessionPath(detail.ID)); err != nil {
		t.Fatalf("remove transcript: %v", err)
	}
	if _, err := h.rt.StartChat(detail.ID, "hello"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
	if h.providers["p"].requestCount() != 0 {
		t.Fatal("provider must not be called")
	}
}

func TestDeleteSessionKeepsTheSessionWhenFileRemovalFails(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	restore := makeSessionRemovalFail(t, h, detail.ID)

	if err := h.rt.DeleteSession(detail.ID); err == nil || !strings.Contains(err.Error(), "delete session file") {
		t.Fatalf("expected file removal failure, got %v", err)
	}
	if list := h.rt.ListSessions(); len(list) != 1 || list[0].ID != detail.ID {
		t.Fatalf("session still on disk must stay listed: %+v", list)
	}
	if _, err := h.rt.GetSession(detail.ID); err != nil {
		t.Fatalf("session must remain reachable: %v", err)
	}
	restore()
	if err := h.rt.DeleteSession(detail.ID); err != nil {
		t.Fatalf("delete after restore: %v", err)
	}
	if _, err := os.Stat(h.sessionPath(detail.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected JSONL removed, got %v", err)
	}
}

func TestDeleteSessionFailureLeavesTheRunningRunAlone(t *testing.T) {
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
		t.Fatalf("expected file removal failure, got %v", err)
	}
	release.release()
	if err := await(t, "run context", runCtxErr); err != nil {
		t.Fatalf("failed delete must not cancel run: %v", err)
	}
	first := await(t, "held chat", held)
	if first.err != nil || !hasEventType(first.events, agent.EventDone) {
		t.Fatalf("expected channel to complete after failed delete, got err=%v events=%v", first.err, eventTypes(first.events))
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil || stored.Title != "keep me running" || len(stored.Records) != 3 {
		t.Fatalf("expected completed run persisted, got %+v err=%v", stored, err)
	}
	restore()
	if err := h.rt.DeleteSession(detail.ID); err != nil {
		t.Fatalf("delete after restore: %v", err)
	}
	if _, err := h.rt.GetSession(detail.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound after delete, got %v", err)
	}
}

func TestPatchSessionRejectsOverlongTitle(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	title := strings.Repeat("t", userTitleMaxRunes+1)
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &title}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for overlong title, got %v", err)
	}
	title = strings.Repeat("t", userTitleMaxRunes)
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &title}); err != nil {
		t.Fatalf("title at cap must be accepted: %v", err)
	}
}
