package store

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goru/internal/llm"
)

func TestSubagentSessionMetaAndEntriesRoundTrip(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "abcd1234"
	parent := "11111111"
	if err := st.CreateSession(SessionMeta{ID: id, Title: "subagent", ParentID: parent, Depth: 1, Agent: "reviewer"}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(st.SessionsDir(), id+".jsonl")
	meta := &SessionMeta{ID: id, Title: "subagent", ParentID: parent, Depth: 1, Agent: "reviewer"}
	entries := []MessageEntry{
		{Kind: "notification", Message: llm.Message{Role: llm.RoleUser, Content: "task notice"}},
		{Message: llm.Message{Role: llm.RoleUser, Content: "do the work"}},
	}
	if err := st.AppendTurn(id, meta, entries...); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,turn"; got != want {
		t.Fatalf("a multi-entry turn with meta must write one turn record, got %q", got)
	}
	loaded, err := st.LoadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.ParentID != parent || loaded.Meta.Depth != 1 || loaded.Meta.Agent != "reviewer" {
		t.Fatalf("parent, depth, and agent must survive create, turn, and load: %+v", loaded.Meta)
	}
	if len(loaded.Messages) != 2 {
		t.Fatalf("expected two persisted entries, got %+v", loaded.Messages)
	}
	if loaded.Messages[0].Kind != "notification" || loaded.Messages[0].Content != "task notice" {
		t.Fatalf("the leading notification entry mismatch: %+v", loaded.Messages[0])
	}
	if loaded.Messages[1].Kind != "" || loaded.Messages[1].Content != "do the work" {
		t.Fatalf("the user entry mismatch: %+v", loaded.Messages[1])
	}

	if err := st.AppendTurn(id, nil,
		MessageEntry{Kind: "notification", Message: llm.Message{Role: llm.RoleUser, Content: "second notice"}},
		MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "second user"}},
	); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,turn,messages"; got != want {
		t.Fatalf("a multi-entry turn without meta must write one messages record, got %q", got)
	}
	loaded, err = st.LoadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 4 || loaded.Messages[2].Kind != "notification" || loaded.Messages[3].Content != "second user" {
		t.Fatalf("entries appended without meta must keep their order and kinds: %+v", loaded.Messages)
	}

	before := readTranscript(t, p)
	if err := st.AppendTurn(id, meta); err != nil {
		t.Fatalf("empty turn with meta must succeed: %v", err)
	}
	if err := st.AppendTurn(id, nil); err != nil {
		t.Fatalf("empty turn without meta must succeed: %v", err)
	}
	if got := readTranscript(t, p); !bytes.Equal(got, before) {
		t.Fatalf("a turn with no entries must not write to the transcript, got %q", got)
	}

	if err := st.UpdateSessionMeta(id, SessionMeta{ID: id, Title: "subagent", ParentID: "22222222", Depth: 2, Agent: "coder"}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.LoadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.ParentID != "22222222" || loaded.Meta.Depth != 2 || loaded.Meta.Agent != "coder" {
		t.Fatalf("parent, depth, and agent must survive UpdateSessionMeta: %+v", loaded.Meta)
	}
}

func TestAppendTurnMultiEntryTornTailDropsWholeTurn(t *testing.T) {
	st, p := newSessionStore(t, "abcd9012")
	if err := st.AppendTurn("abcd9012", &SessionMeta{ID: "abcd9012", Title: "after torn"},
		MessageEntry{Kind: "notification", Message: llm.Message{Role: llm.RoleUser, Content: "notice"}},
		MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "user turn"}},
	); err != nil {
		t.Fatal(err)
	}
	data := readTranscript(t, p)
	lastLine := bytes.LastIndexByte(data[:len(data)-1], '\n') + 1
	cut := lastLine + (len(data)-lastLine)/2
	if err := os.Truncate(p, int64(cut)); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadSession("abcd9012")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "shape" || len(loaded.Messages) != 0 {
		t.Fatalf("a torn turn record must not leave any part of the turn behind: %+v", loaded)
	}
}

func TestAppendTurnMultiEntryEncodingFailureLeavesNoPartialWrite(t *testing.T) {
	st, p := newSessionStore(t, "abcd5678")
	before := readTranscript(t, p)
	unencodable := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	err := st.AppendTurn("abcd5678", &SessionMeta{ID: "abcd5678", Title: "changed"},
		MessageEntry{Kind: "notification", Message: llm.Message{Role: llm.RoleUser, Content: "notice"}},
		MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "bad"}, Timestamp: unencodable},
	)
	if err == nil || !strings.Contains(err.Error(), "marshal session record") {
		t.Fatalf("expected an encoding failure to reject the whole turn, got %v", err)
	}
	if got := readTranscript(t, p); !bytes.Equal(got, before) {
		t.Fatalf("a failed multi-entry turn must leave no record behind, got %q", got)
	}
	loaded, err := st.LoadSession("abcd5678")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "shape" || len(loaded.Messages) != 0 {
		t.Fatalf("nothing of the rejected multi-entry turn may load, got %+v", loaded)
	}
}

func TestSubagentResultAndLifecycleEventsRoundTrip(t *testing.T) {
	st, p := newSessionStore(t, "cafe1234")
	res := &SubagentResult{
		TaskID:      "child01",
		Agent:       "general",
		Title:       "Inspect",
		Status:      SubagentStatusCompleted,
		Content:     "all good",
		OutputBytes: 4096,
		Truncated:   true,
	}
	if err := st.AppendMessages("cafe1234", MessageEntry{
		Kind:           MessageKindSubagentResult,
		SubagentResult: res,
	}); err != nil {
		t.Fatal(err)
	}
	raw := string(readTranscript(t, p))
	if strings.Contains(raw, `"role":"user"`) {
		t.Fatalf("structured subagent_result must not serialize role=user: %s", raw)
	}

	if err := st.AppendSubagentEvents("cafe1234",
		SubagentEvent{Type: SubagentEventQueued, RunID: "run_1", Message: "do work"},
		SubagentEvent{Type: SubagentEventStarted, RunID: "run_1"},
		SubagentEvent{Type: SubagentEventFinished, RunID: "run_1", Status: SubagentStatusCompleted, Content: "done", OutputBytes: 4},
		SubagentEvent{Type: SubagentEventDelivered, RunID: "run_1"},
	); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.LoadSession("cafe1234")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Role != "" || loaded.Messages[0].SubagentResult == nil {
		t.Fatalf("structured subagent_result did not round-trip: %+v", loaded.Messages)
	}
	gotRes := loaded.Messages[0].SubagentResult
	if *gotRes != *res {
		t.Fatalf("subagent_result mismatch: got %+v want %+v", *gotRes, *res)
	}
	if len(loaded.SubagentEvents) != 4 {
		t.Fatalf("expected 4 lifecycle events, got %+v", loaded.SubagentEvents)
	}
	if loaded.SubagentEvents[0].Type != SubagentEventQueued || loaded.SubagentEvents[0].Message != "do work" ||
		loaded.SubagentEvents[1].Type != SubagentEventStarted ||
		loaded.SubagentEvents[2].Type != SubagentEventFinished || loaded.SubagentEvents[2].Status != SubagentStatusCompleted ||
		loaded.SubagentEvents[3].Type != SubagentEventDelivered {
		t.Fatalf("unexpected lifecycle event sequence: %+v", loaded.SubagentEvents)
	}
}
