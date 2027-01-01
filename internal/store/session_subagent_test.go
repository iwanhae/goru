package store

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"goru/internal/record"
)

func TestSubagentSessionMetaAndRecordsRoundTrip(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "abcd1234"
	parent := "11111111"
	created := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := st.CreateSession(SessionMeta{ID: id, Title: "subagent", ParentID: parent, Depth: 1, Agent: "reviewer", CreatedAt: created}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.SessionsDir(), id+".jsonl")
	mustAppendRecord(t, st, id, userRecord("task notice"))
	if _, seq := mustAppendRecord(t, st, id, userRecord("do the work")); seq != 2 {
		t.Fatalf("second user record seq = %d, want 2", seq)
	}
	result := &record.SubagentResult{
		Child:     "child01",
		ResultSeq: 4,
		Agent:     "general",
		Title:     "Inspect",
		Status:    record.SubagentStatusCompleted,
		Content:   "full body",
		Bytes:     9,
	}
	if _, seq := mustAppendRecord(t, st, id, record.Record{Kind: record.KindSystem, System: &record.System{Variant: record.SystemSubagentResult, Result: result}}); seq != 3 {
		t.Fatalf("subagent result seq = %d, want 3", seq)
	}

	loaded, err := st.loadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.ParentID != parent || loaded.Meta.Depth != 1 || loaded.Meta.Agent != "reviewer" {
		t.Fatalf("parent, depth, and agent must survive create and load: %+v", loaded.Meta)
	}
	if len(loaded.Records) != 4 {
		t.Fatalf("expected meta, two user records, and a subagent result, got %d", len(loaded.Records))
	}
	if got, want := strings.Join(transcriptKinds(t, path), ","), "meta,user,user,system"; got != want {
		t.Fatalf("transcript kinds = %q, want %q", got, want)
	}
	if loaded.Records[1].User.Text != "task notice" || loaded.Records[2].User.Text != "do the work" {
		t.Fatalf("user records mismatch: %+v", loaded.Records)
	}
	sys := loaded.Records[3].System
	if sys == nil || sys.Variant != record.SystemSubagentResult || !reflect.DeepEqual(sys.Result, result) {
		t.Fatalf("subagent result mismatch: got %+v want %+v", sys, result)
	}

	replacement := record.Record{
		Kind: record.KindMeta,
		Meta: &record.Meta{
			ID:        id,
			Title:     "renamed child",
			Workdir:   "/w",
			Model:     "m",
			Shell:     "auto",
			Parent:    "22222222",
			Depth:     2,
			Agent:     "coder",
			CreatedAt: created,
		},
	}
	if _, seq := mustAppendRecord(t, st, id, replacement); seq != 4 {
		t.Fatalf("replacement meta seq = %d, want 4", seq)
	}
	loaded, err = st.loadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "renamed child" || loaded.Meta.ParentID != "22222222" || loaded.Meta.Depth != 2 || loaded.Meta.Agent != "coder" {
		t.Fatalf("replacement meta must replace metadata: %+v", loaded.Meta)
	}
	if len(loaded.Records) != 5 || loaded.Records[2].User.Text != "do the work" {
		t.Fatalf("replacement meta must preserve earlier records: %+v", loaded.Records)
	}
}
