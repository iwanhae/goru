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
	if err := st.AppendCommit(id, Commit{Meta: meta, Messages: entries}); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit"; got != want {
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

	if err := st.AppendCommit(id, Commit{Messages: []MessageEntry{{Kind: "notification", Message: llm.Message{Role: llm.RoleUser, Content: "second notice"}}, {Message: llm.Message{Role: llm.RoleUser, Content: "second user"}}}}); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit,commit"; got != want {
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
	if err := st.AppendCommit(id, Commit{}); err == nil || !strings.Contains(err.Error(), "empty session commit") {
		t.Fatalf("empty commit must fail explicitly, got %v", err)
	}
	if got := readTranscript(t, p); !bytes.Equal(got, before) {
		t.Fatalf("an empty commit must not write to the transcript, got %q", got)
	}

	if err := st.AppendCommit(id, Commit{Meta: &SessionMeta{ID: id, Title: "subagent", ParentID: "22222222", Depth: 2, Agent: "coder"}}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.LoadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.ParentID != "22222222" || loaded.Meta.Depth != 2 || loaded.Meta.Agent != "coder" {
		t.Fatalf("parent, depth, and agent must survive a meta commit: %+v", loaded.Meta)
	}
}

func TestAppendCommitMultiEntryTornTailDropsWholeTurn(t *testing.T) {
	st, p := newSessionStore(t, "abcd9012")
	if err := st.AppendCommit("abcd9012", Commit{Meta: &SessionMeta{ID: "abcd9012", Title: "after torn"}, Messages: []MessageEntry{{Kind: "notification", Message: llm.Message{Role: llm.RoleUser, Content: "notice"}}, {Message: llm.Message{Role: llm.RoleUser, Content: "user turn"}}}}); err != nil {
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

func TestAppendCommitMultiEntryEncodingFailureLeavesNoPartialWrite(t *testing.T) {
	st, p := newSessionStore(t, "abcd5678")
	before := readTranscript(t, p)
	unencodable := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	err := st.AppendCommit("abcd5678", Commit{Meta: &SessionMeta{ID: "abcd5678", Title: "changed"}, Messages: []MessageEntry{{Kind: "notification", Message: llm.Message{Role: llm.RoleUser, Content: "notice"}}, {Message: llm.Message{Role: llm.RoleUser, Content: "bad"}, Timestamp: unencodable}}})
	if err == nil || !strings.Contains(err.Error(), "marshal session commit") {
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

func TestSubagentResultAndTurnCommitRoundTrip(t *testing.T) {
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
	if err := st.AppendCommit("cafe1234", Commit{Messages: []MessageEntry{{
		Kind:           MessageKindSubagentResult,
		SubagentResult: res,
	}}}); err != nil {
		t.Fatal(err)
	}
	raw := string(readTranscript(t, p))
	if strings.Contains(raw, `"role":"user"`) {
		t.Fatalf("structured subagent_result must not serialize role=user: %s", raw)
	}
	queued := TurnRecord{ID: "turn_1", Kind: TurnChild, State: TurnQueued, Input: "do work"}
	if err := st.AppendCommit("cafe1234", Commit{Turn: &queued}); err != nil {
		t.Fatal(err)
	}
	running := queued
	running.State = TurnRunning
	if err := st.AppendCommit("cafe1234", Commit{Turn: &running}); err != nil {
		t.Fatal(err)
	}
	ref := ResultRef{ChildID: "child01", TurnID: "turn_1"}
	completed := running
	completed.State = TurnCompleted
	completed.ResultEntry = 0
	if err := st.AppendCommit("cafe1234", Commit{Turn: &completed, Consumed: []ResultRef{ref}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadSession("cafe1234")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Role != "" || loaded.Messages[0].SubagentResult == nil {
		t.Fatalf("structured subagent_result did not round-trip: %+v", loaded.Messages)
	}
	if *loaded.Messages[0].SubagentResult != *res {
		t.Fatalf("subagent_result mismatch: got %+v want %+v", *loaded.Messages[0].SubagentResult, *res)
	}
	if len(loaded.Turns) != 1 || loaded.Turns[0].ID != "turn_1" || loaded.Turns[0].State != TurnCompleted || loaded.Turns[0].ResultEntry != 0 {
		t.Fatalf("latest turn state mismatch: %+v", loaded.Turns)
	}
	if len(loaded.Consumed) != 1 || loaded.Consumed[0] != ref {
		t.Fatalf("consumed refs mismatch: %+v", loaded.Consumed)
	}
}
