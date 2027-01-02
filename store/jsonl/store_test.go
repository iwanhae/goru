package jsonl

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"goru/core/record"
)

func TestStoreRoundTripAndTornTailRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sess.jsonl")
	st, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	if err := st.Commit(ctx, record.Record{Kind: record.KindUser, TS: now, User: &record.User{Text: "hello"}}); err != nil {
		t.Fatalf("Commit 1: %v", err)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open for torn append: %v", err)
	}
	_, _ = f.WriteString(`{"kind":"user","ts":"2026-01-01T00:00:00Z","text":"torn`)
	_ = f.Close()

	st2, err := New(path)
	if err != nil {
		t.Fatalf("New 2: %v", err)
	}
	recs, err := st2.Load(ctx)
	if err != nil {
		t.Fatalf("Load after torn tail: %v", err)
	}
	if len(recs) != 1 || recs[0].User.Text != "hello" {
		t.Fatalf("loaded = %+v, want 1 record", recs)
	}

	if err := st2.Commit(ctx, record.Record{Kind: record.KindModel, TS: now, Model: &record.Model{Text: "world"}}); err != nil {
		t.Fatalf("Commit 2 after torn tail: %v", err)
	}
	recs, err = st2.Load(ctx)
	if err != nil {
		t.Fatalf("Load after truncate+commit: %v", err)
	}
	if len(recs) != 2 || recs[1].Model.Text != "world" {
		t.Fatalf("loaded after commit = %+v, want 2 records", recs)
	}
}
