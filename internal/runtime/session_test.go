package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
)

func sortedSessionsHarness(t *testing.T) *harness {
	t.Helper()
	at := func(minutes int) time.Time {
		return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(minutes) * time.Minute)
	}
	providers := map[string]*scriptedProvider{"p": {}}
	deps := buildDependencies(t, "", "", providers)
	deps.writeConfig(t, testConfig())
	metas := []store.SessionMeta{
		{ID: "aaaa0001", Workdir: deps.workdir, CreatedAt: at(10), UpdatedAt: at(30)},
		{ID: "bbbb0002", Workdir: deps.workdir, CreatedAt: at(20), UpdatedAt: at(20)},
		{ID: "cccc0003", Workdir: deps.workdir, CreatedAt: at(30), UpdatedAt: at(20)},
		{ID: "dddd0004", Workdir: deps.workdir, CreatedAt: at(40), UpdatedAt: at(20)},
		{ID: "eeee0005", Workdir: deps.workdir, CreatedAt: at(0), UpdatedAt: at(40)},
		{ID: "ffff0006", Workdir: deps.workdir, CreatedAt: at(50), UpdatedAt: at(10)},
	}
	for _, meta := range metas {
		if err := deps.store.CreateSession(meta); err != nil {
			t.Fatalf("seed session %s: %v", meta.ID, err)
		}
	}
	return startHarness(t, deps, providers)
}

func assertSessionOrder(t *testing.T, h *harness, when string, want ...string) {
	t.Helper()
	list := h.rt.ListSessions()
	got := make([]string, len(list))
	for i, summary := range list {
		got[i] = summary.ID
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: expected session order %v, got %v", when, want, got)
	}
}

func TestListSessionsSortsByUpdatedAtDescThenCreatedAtDesc(t *testing.T) {
	h := sortedSessionsHarness(t)
	for range 3 {
		assertSessionOrder(t, h, "every listing must be updated_at descending and break ties by created_at descending",
			"eeee0005", "aaaa0001", "dddd0004", "cccc0003", "bbbb0002", "ffff0006")
	}
}

func TestListSessionsSortsByUpdatedAtDescAndDeleteRemovesDiskFile(t *testing.T) {
	h := sortedSessionsHarness(t)
	h.providers["p"].setQueue(textReply("ok", llm.Usage{TotalTokens: 5}))
	assertSessionOrder(t, h, "before the chat",
		"eeee0005", "aaaa0001", "dddd0004", "cccc0003", "bbbb0002", "ffff0006")

	h.chat(t, "ffff0006", "bump oldest session")

	if list := h.rt.ListSessions(); list[0].ID != "ffff0006" || list[0].Title != "bump oldest session" {
		t.Fatalf("expected the chatted session first with its derived title, got %+v", list[0])
	}
	if chatted, err := h.rt.GetSession("ffff0006"); err != nil || len(chatted.Messages) != 2 {
		t.Fatalf("expected the chat turn to be persisted on the chatted session, got %+v err=%v", chatted.Messages, err)
	}
	assertSessionOrder(t, h, "after the chat moved the oldest session to the front",
		"ffff0006", "eeee0005", "aaaa0001", "dddd0004", "cccc0003", "bbbb0002")

	const deleted = "bbbb0002"
	if err := h.rt.DeleteSession(deleted); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.st.SessionsDir(), deleted+".jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected JSONL removed from disk, got %v", err)
	}
	if _, err := h.rt.GetSession(deleted); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound after delete, got %v", err)
	}
	if err := h.rt.DeleteSession(deleted); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound on second delete, got %v", err)
	}
	assertSessionOrder(t, h, "after the delete", "ffff0006", "eeee0005", "aaaa0001", "dddd0004", "cccc0003")
}

func TestPatchSessionAdvancesUpdatedAtSoTheSessionMovesToFront(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(textReply("ok", llm.Usage{TotalTokens: 5}))
	renamed := h.createSession(t, "local")
	time.Sleep(10 * time.Millisecond)
	chatted := h.createSession(t, "alt")
	time.Sleep(10 * time.Millisecond)
	h.chat(t, chatted.ID, "the latest turn")
	latestTurn := h.rt.ListSessions()[0].UpdatedAt
	assertSessionOrder(t, h, "before the rename", chatted.ID, renamed.ID)

	time.Sleep(10 * time.Millisecond)
	title := "Renamed"
	summary, err := h.rt.PatchSession(context.Background(), renamed.ID, PatchSessionInput{Title: &title})
	if err != nil {
		t.Fatalf("rename session: %v", err)
	}
	if !summary.UpdatedAt.After(latestTurn) {
		t.Fatalf("a rename must advance updated_at past the latest turn, got %v want after %v", summary.UpdatedAt, latestTurn)
	}
	assertSessionOrder(t, h, "after the rename", renamed.ID, chatted.ID)
	persisted, err := h.st.LoadSession(renamed.ID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if persisted.Meta.Title != "Renamed" || !persisted.Meta.UpdatedAt.Equal(summary.UpdatedAt) {
		t.Fatalf("the rename and its updated_at must be persisted with the meta, got %+v", persisted.Meta)
	}

	time.Sleep(10 * time.Millisecond)
	model := "alt"
	summary, err = h.rt.PatchSession(context.Background(), renamed.ID, PatchSessionInput{Model: &model})
	if err != nil {
		t.Fatalf("change model: %v", err)
	}
	if !summary.UpdatedAt.After(persisted.Meta.UpdatedAt) {
		t.Fatalf("a model change must advance updated_at too, got %v want after %v", summary.UpdatedAt, persisted.Meta.UpdatedAt)
	}
	assertSessionOrder(t, h, "after the model change", renamed.ID, chatted.ID)
}
