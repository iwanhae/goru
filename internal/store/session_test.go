package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goru/internal/llm"
)

func newSessionStore(t *testing.T, id string) (*Store, string) {
	t.Helper()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: id, Title: "shape"}); err != nil {
		t.Fatal(err)
	}
	return st, filepath.Join(st.SessionsDir(), id+".jsonl")
}

func readTranscript(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return raw
}

func appendRaw(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func transcriptTypes(t *testing.T, path string) []string {
	t.Helper()
	var types []string
	for _, line := range bytes.Split(bytes.TrimSuffix(readTranscript(t, path), []byte("\n")), []byte("\n")) {
		var rec struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("unmarshal transcript line %q: %v", line, err)
		}
		types = append(types, rec.Type)
	}
	return types
}

func toolStepEntries() []MessageEntry {
	now := time.Now().UTC()
	return []MessageEntry{
		{Message: llm.Message{Role: llm.RoleAssistant, Reasoning: "plan step", ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "read", Arguments: `{"path":"a.txt"}`},
			{ID: "c2", Name: "shell", Arguments: `{"command":"echo hi"}`},
		}}, Usage: &llm.Usage{TotalTokens: 42}, Timestamp: now},
		{Message: llm.Message{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "read", Content: strings.Repeat("a", 3000)}, Timestamp: now.Add(time.Second)},
		{Message: llm.Message{Role: llm.RoleTool, ToolCallID: "c2", ToolName: "shell", Content: strings.Repeat("b", 3000)}, IsError: true, DurationMs: 7, Timestamp: now.Add(2 * time.Second)},
	}
}

func TestAppendCommitPersistsAStepAsOneRecord(t *testing.T) {
	st, p := newSessionStore(t, "aaaa1111")
	entries := toolStepEntries()

	if _, err := st.AppendCommit("aaaa1111", Commit{Messages: entries}); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit"; got != want {
		t.Fatalf("a step must land on disk as exactly one record, got %q", got)
	}

	var rec struct {
		Type     string         `json:"type"`
		Messages []MessageEntry `json:"messages"`
		TS       time.Time      `json:"ts"`
	}
	if err := json.Unmarshal(bytes.Split(readTranscript(t, p), []byte("\n"))[1], &rec); err != nil {
		t.Fatal(err)
	}
	if len(rec.Messages) != 3 {
		t.Fatalf("expected the three step messages in one record, got %+v", rec.Messages)
	}
	if rec.Messages[0].Role != llm.RoleAssistant || rec.Messages[0].Reasoning != "plan step" || len(rec.Messages[0].ToolCalls) != 2 || rec.Messages[0].Usage == nil || rec.Messages[0].Usage.TotalTokens != 42 {
		t.Fatalf("assistant entry mismatch: %+v", rec.Messages[0])
	}
	if rec.Messages[1].ToolCallID != "c1" || rec.Messages[1].ToolName != "read" || rec.Messages[1].IsError {
		t.Fatalf("first tool entry mismatch: %+v", rec.Messages[1])
	}
	if !rec.Messages[2].IsError || rec.Messages[2].DurationMs != 7 || rec.Messages[2].ToolCallID != "c2" {
		t.Fatalf("second tool entry mismatch: %+v", rec.Messages[2])
	}
	if rec.TS.IsZero() {
		t.Fatal("record timestamp must be set")
	}

	loaded, err := st.loadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 3 || loaded.Messages[0].Reasoning != "plan step" {
		t.Fatalf("loading must count messages and keep reasoning: %+v", loaded.Messages)
	}
	if !loaded.Messages[2].IsError || loaded.Messages[2].DurationMs != 7 || !loaded.Messages[2].Timestamp.Equal(entries[2].Timestamp) {
		t.Fatalf("tool metadata must survive the round trip: %+v", loaded.Messages[2])
	}
	if loaded.Meta.Title != "shape" || !loaded.Meta.UpdatedAt.Equal(entries[2].Timestamp) {
		t.Fatalf("unexpected meta after a step: %+v", loaded.Meta)
	}

	if _, err := st.AppendCommit("aaaa1111", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "next turn"}}}}); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit,commit"; got != want {
		t.Fatalf("a turn without meta must use the messages record type, got %q", got)
	}
	if _, err := st.AppendCommit("aaaa1111", Commit{Meta: &SessionMeta{ID: "aaaa1111", Title: "titled", UpdatedAt: time.Now().UTC()}, Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "titled turn"}}}}); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit,commit,commit"; got != want {
		t.Fatalf("a turn with meta must land as one combined record, got %q", got)
	}
	loaded, err = st.loadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "titled" || loaded.Messages[len(loaded.Messages)-1].Content != "titled turn" {
		t.Fatalf("the combined turn record must load both meta and message: %+v", loaded)
	}

	newer := time.Now().UTC().Add(2 * time.Hour)
	older := time.Now().UTC().Add(time.Hour)
	if _, err := st.AppendCommit("aaaa1111", Commit{Messages: []MessageEntry{
		{Message: llm.Message{Role: llm.RoleUser, Content: "newer first"}, Timestamp: newer},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: "older last"}, Timestamp: older},
	}}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.loadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Meta.UpdatedAt.Equal(newer) {
		t.Fatalf("updated_at must use the newest message timestamp regardless of order, got %v want %v", loaded.Meta.UpdatedAt, newer)
	}
}

func TestSessionMetaShellNormalizesAndValidates(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: "abab1212", Title: "default shell"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.loadSession("abab1212")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "auto" {
		t.Fatalf("omitted shell must default to auto, got %q", loaded.Meta.Shell)
	}
	if err := st.CreateSession(SessionMeta{ID: "abab1213", Title: "spaced shell", Shell: "  SH  "}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.loadSession("abab1213")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "sh" {
		t.Fatalf("created shell must normalize, got %q", loaded.Meta.Shell)
	}
	if _, err := st.AppendCommit("abab1213", Commit{Meta: &SessionMeta{ID: "abab1213", Title: "updated", Shell: " PowerShell "}}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.loadSession("abab1213")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "powershell" {
		t.Fatalf("updated shell must normalize, got %q", loaded.Meta.Shell)
	}
	if _, err := st.AppendCommit("abab1213", Commit{Meta: &SessionMeta{ID: "abab1213", Title: "cleared"}}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.loadSession("abab1213")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "auto" {
		t.Fatalf("omitted shell in commit must normalize to auto, got %q", loaded.Meta.Shell)
	}

	if err := st.CreateSession(SessionMeta{ID: "abab1214", Title: "bad", Shell: "custom-shell"}); err == nil || !strings.Contains(err.Error(), "unknown shell") {
		t.Fatalf("unknown shell on create must be rejected, got %v", err)
	}
	raw := readTranscript(t, filepath.Join(st.SessionsDir(), "abab1213.jsonl"))
	if _, err := st.AppendCommit("abab1213", Commit{Meta: &SessionMeta{ID: "abab1213", Title: "bad", Shell: "custom-shell"}}); err == nil || !strings.Contains(err.Error(), "unknown shell") {
		t.Fatalf("unknown shell in commit must be rejected, got %v", err)
	}
	if after := readTranscript(t, filepath.Join(st.SessionsDir(), "abab1213.jsonl")); !bytes.Equal(raw, after) {
		t.Fatal("rejected shell commit must not append to the transcript")
	}

	legacyPath := filepath.Join(st.SessionsDir(), "abab1215.jsonl")
	legacy := `{"type":"meta","schema":3,"meta":{"id":"abab1215","title":"legacy","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},"ts":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(legacyPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.loadSession("abab1215")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "auto" {
		t.Fatalf("legacy empty shell must load as auto, got %q", loaded.Meta.Shell)
	}
	invalidPath := filepath.Join(st.SessionsDir(), "abab1216.jsonl")
	invalid := `{"type":"meta","schema":3,"meta":{"id":"abab1216","title":"bad","shell":"custom-shell","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},"ts":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(invalidPath, []byte(invalid), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.loadSession("abab1216"); err == nil || !strings.Contains(err.Error(), "unknown shell") {
		t.Fatalf("unknown shell in persisted session must fail load, got %v", err)
	}
}

func TestTornStepRecordLoadsNothingFromTheStep(t *testing.T) {
	st, p := newSessionStore(t, "bbbb2222")

	if _, err := st.AppendCommit("bbbb2222", Commit{Messages: toolStepEntries()}); err != nil {
		t.Fatal(err)
	}
	raw := readTranscript(t, p)
	metaEnd := bytes.Index(raw, []byte("\n")) + 1
	stepBytes := len(raw) - metaEnd
	if stepBytes < 6000 {
		t.Fatalf("fixture too small to tear inside its last record: %d bytes", stepBytes)
	}
	if err := os.Truncate(p, int64(metaEnd+stepBytes*2/3)); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.loadSession("bbbb2222")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(loaded.Messages) != 0 {
		t.Fatalf("a torn step record must not load a partial step, got %+v", loaded.Messages)
	}
	list, err := st.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Meta != loaded.Meta {
		t.Fatalf("the session list must agree with the torn transcript: %+v", list)
	}

	if _, err := st.AppendCommit("bbbb2222", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "after the torn step"}}}}); err != nil {
		t.Fatalf("append after a torn step record: %v", err)
	}
	loaded, err = st.loadSession("bbbb2222")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Content != "after the torn step" {
		t.Fatalf("only the record appended after the repair may load: %+v", loaded.Messages)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit"; got != want {
		t.Fatalf("the repair must remove the torn record completely, got %q", got)
	}
}

func TestLoadSessionRejectsLegacySchema(t *testing.T) {
	st, p := newSessionStore(t, "cccc3333")
	legacy := `{"type":"meta","meta":{"id":"cccc3333","title":"legacy","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},"ts":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(p, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.loadSession("cccc3333"); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("legacy session without schema version must be rejected, got %v", err)
	}
	previous := `{"type":"meta","schema":2,"meta":{"id":"cccc3333","title":"previous","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},"ts":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(p, []byte(previous), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.loadSession("cccc3333"); err == nil || !strings.Contains(err.Error(), "unsupported schema 2 (want 3)") {
		t.Fatalf("schema v2 must be rejected explicitly, got %v", err)
	}
}
func TestRepairDropsATornTailLongerThanTheScanWindow(t *testing.T) {
	st, p := newSessionStore(t, "dddd4444")
	now := time.Now().UTC()
	entry := MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: strings.Repeat("<&\x01", (1<<20)/3)}, Timestamp: now}
	line, err := json.Marshal(struct {
		Type     string         `json:"type"`
		Messages []MessageEntry `json:"messages"`
		TS       time.Time      `json:"ts"`
	}{recordTypeCommit, []MessageEntry{entry}, now})
	if err != nil {
		t.Fatal(err)
	}
	torn := line[:len(line)*3/4]
	if len(torn) <= 4<<20 {
		t.Fatalf("the fixture must leave more than 4 MiB of torn bytes, got %d", len(torn))
	}
	appendRaw(t, p, string(torn))

	loaded, err := st.loadSession("dddd4444")
	if err != nil || len(loaded.Messages) != 0 {
		t.Fatalf("an unterminated record must not load: %+v err=%v", loaded, err)
	}

	if _, err := st.AppendCommit("dddd4444", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "after the long tear"}}}}); err != nil {
		t.Fatalf("append after a torn tail longer than the scan window: %v", err)
	}
	loaded, err = st.loadSession("dddd4444")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Content != "after the long tear" {
		t.Fatalf("records appended after the long tear must load, got %+v", loaded.Messages)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit"; got != want {
		t.Fatalf("the long torn tail must be gone, got %q", got)
	}
	if size := len(readTranscript(t, p)); size > 4096 {
		t.Fatalf("the repaired transcript must not keep the torn bytes, got %d bytes", size)
	}
}

func TestRepairRejectsAFileHoldingOneUnterminatedRecord(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(st.SessionsDir(), "eeee5555.jsonl")
	torn := `{"type":"meta","meta":{"id":"eeee5555","ti`
	if err := os.WriteFile(p, []byte(torn), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := st.AppendCommit("eeee5555", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "must not land"}}}}); err == nil || !strings.Contains(err.Error(), "refusing to append") {
		t.Fatalf("an append onto a single unterminated record must fail explicitly, got %v", err)
	}
	if got := readTranscript(t, p); string(got) != torn {
		t.Fatalf("a rejected append must leave the file untouched, got %q", got)
	}

	if _, err := st.loadSession("eeee5555"); err == nil || !strings.Contains(err.Error(), "missing schema") {
		t.Fatalf("a file holding no complete meta record must fail explicitly, got %v", err)
	}
	if _, err := st.LoadSessions(); err == nil {
		t.Fatal("session list must surface an unreadable transcript")
	}
}

func TestLoadSessionTreatsAnUnterminatedLastRecordAsTorn(t *testing.T) {
	st, p := newSessionStore(t, "ffff6666")
	if _, err := st.AppendCommit("ffff6666", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "first"}, Timestamp: time.Now().UTC()}}}); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, p, `{"type":"message","message":{"role":"assistant","content":"complete json without a newline"},"ts":"2026-01-01T00:00:02Z"}`)

	loaded, err := st.loadSession("ffff6666")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Content != "first" {
		t.Fatalf("a complete-JSON line without its terminator is torn and must not load: %+v", loaded.Messages)
	}
	list, err := st.LoadSessions()
	if err != nil || len(list) != 1 || list[0].Meta != loaded.Meta {
		t.Fatalf("the session list must skip the unterminated record: %+v err=%v", list, err)
	}

	if _, err := st.AppendCommit("ffff6666", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "second"}}}}); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, p, `{"type":"messages","messages":[{"role":"assistant","content":"also complete, also unterminated"},"ts":"2026-01-01T00:00:03Z"}]`)
	loaded, err = st.loadSession("ffff6666")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 2 || loaded.Messages[1].Content != "second" {
		t.Fatalf("memory must not run ahead of the disk state: %+v", loaded.Messages)
	}

	if _, err := st.AppendCommit("ffff6666", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "third"}}}}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.loadSession("ffff6666")
	if err != nil {
		t.Fatal(err)
	}
	contents := make([]string, len(loaded.Messages))
	for i, m := range loaded.Messages {
		contents[i] = m.Content
	}
	if got, want := strings.Join(contents, ","), "first,second,third"; got != want {
		t.Fatalf("after an append memory and disk must agree, got %q want %q", got, want)
	}
	if got := transcriptLines(t, p); got != 4 {
		t.Fatalf("expected the meta record plus three terminated records, got %d lines", got)
	}
}

func TestDeleteSessionsRejectsNonRegularTargetBeforeDeleting(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parentID := "abcd1234"
	childID := "abcd5678"
	if err := st.CreateSession(SessionMeta{ID: parentID, Title: "parent"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: childID, Title: "child", ParentID: parentID}); err != nil {
		t.Fatal(err)
	}
	childPath := filepath.Join(st.SessionsDir(), childID+".jsonl")
	if err := os.Remove(childPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(childPath, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childPath, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSessions([]string{parentID, childID}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular target path to fail delete, got %v", err)
	}
	loaded, err := st.loadSession(parentID)
	if err != nil || loaded.Meta.Title != "parent" {
		t.Fatalf("failed delete must leave the parent transcript intact: %+v err=%v", loaded, err)
	}
	info, err := os.Stat(childPath)
	if err != nil || !info.IsDir() {
		t.Fatalf("failed delete must leave the child path intact: %v err=%v", info, err)
	}
	entries, err := os.ReadDir(st.SessionsDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), deletionManifestSuffix) {
			t.Fatalf("rejected delete must not write a manifest, found %s", entry.Name())
		}
	}
}

func TestOpenCompletesDeletionManifestForPartiallyDeletedCascade(t *testing.T) {
	for _, tc := range []struct {
		name          string
		removedBefore []string
	}{
		{name: "parent removed first", removedBefore: []string{"abc00001"}},
		{name: "children removed first", removedBefore: []string{"abc00002", "abc00003"}},
		{name: "nothing removed yet", removedBefore: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			st, err := Open(home)
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{"abc00001", "abc00002", "abc00003"}
			for i, id := range ids {
				parent := ""
				if i > 0 {
					parent = ids[0]
				}
				if err := st.CreateSession(SessionMeta{ID: id, Title: id, ParentID: parent}); err != nil {
					t.Fatal(err)
				}
			}
			manifestPath, err := st.writeDeletionManifest(ids)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(manifestPath); err != nil {
				t.Fatalf("manifest must exist: %v", err)
			}
			list, err := st.LoadSessions()
			if err != nil || len(list) != len(ids) {
				t.Fatalf("manifest must be ignored by loaders, got %d sessions err=%v", len(list), err)
			}
			for _, id := range tc.removedBefore {
				if err := os.Remove(filepath.Join(st.SessionsDir(), id+".jsonl")); err != nil {
					t.Fatal(err)
				}
			}
			reopened, err := Open(home)
			if err != nil {
				t.Fatalf("reopen with deletion manifest: %v", err)
			}
			for _, id := range ids {
				if _, err := os.Stat(filepath.Join(reopened.SessionsDir(), id+".jsonl")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("recovery must not resurrect or keep session %s: %v", id, err)
				}
			}
			if _, err := os.Stat(manifestPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("recovery must remove the manifest, got %v", err)
			}
			list, err = reopened.LoadSessions()
			if err != nil || len(list) != 0 {
				t.Fatalf("recovered store must list no sessions, got %d err=%v", len(list), err)
			}
		})
	}
}

func TestAppendCommitReturnsNormalizedCommitMatchingPersistedRecord(t *testing.T) {
	st, _ := newSessionStore(t, "abcd7777")
	queued := TurnRecord{ID: "turn_1", Kind: TurnChild, State: TurnQueued, Input: "go"}
	normalized, err := st.AppendCommit("abcd7777", Commit{
		Meta:     &SessionMeta{Title: "normalized"},
		Turn:     &queued,
		Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "hi"}}},
		Compaction: &CompactionEntry{
			ID: "cmp_1", Trigger: "manual", Summary: "sum",
		},
		Consumed: []ResultRef{{ChildID: "child", TurnID: "turn_1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if normalized.Meta == nil || normalized.Meta.ID != "abcd7777" || normalized.Meta.Title != "normalized" {
		t.Fatalf("normalized meta mismatch: %+v", normalized.Meta)
	}
	if normalized.Turn == nil || normalized.Turn.QueuedAt.IsZero() {
		t.Fatalf("normalized turn must default queued_at: %+v", normalized.Turn)
	}
	if len(normalized.Messages) != 1 || normalized.Messages[0].Timestamp.IsZero() {
		t.Fatalf("normalized messages must default ts: %+v", normalized.Messages)
	}
	if normalized.Compaction == nil || normalized.Compaction.Timestamp.IsZero() {
		t.Fatalf("normalized compaction must default ts: %+v", normalized.Compaction)
	}
	if len(normalized.Consumed) != 1 || normalized.Consumed[0].ChildID != "child" || normalized.Consumed[0].TurnID != "turn_1" {
		t.Fatalf("normalized consumed refs mismatch: %+v", normalized.Consumed)
	}
	if !queued.QueuedAt.IsZero() || normalized.Turn == &queued {
		t.Fatalf("normalization must copy caller input: %+v", queued)
	}
	loaded, err := st.loadSession("abcd7777")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "normalized" || len(loaded.Turns) != 1 || !loaded.Turns[0].QueuedAt.Equal(normalized.Turn.QueuedAt) {
		t.Fatalf("persisted record disagrees with returned commit: %+v", loaded)
	}
	if !loaded.Messages[0].Timestamp.Equal(normalized.Messages[0].Timestamp) || !loaded.Compactions[0].Timestamp.Equal(normalized.Compaction.Timestamp) {
		t.Fatalf("persisted timestamps disagree with returned commit: %+v", loaded)
	}
	if len(loaded.Consumed) != 1 || loaded.Consumed[0] != normalized.Consumed[0] {
		t.Fatalf("persisted consumed refs disagree with returned commit: %+v", loaded.Consumed)
	}
}

func TestLoadSessionRejectsCommitRecordsWithoutTimestamps(t *testing.T) {
	st, p := newSessionStore(t, "abab3434")
	appendRaw(t, p, `{"type":"commit","messages":[{"role":"user","content":"missing timestamp"}]}`+"\n")
	if _, err := st.loadSession("abab3434"); err == nil || !strings.Contains(err.Error(), "message timestamp is required") {
		t.Fatalf("v3 commit without a message timestamp must be rejected explicitly, got %v", err)
	}
	st, p = newSessionStore(t, "cdcd5656")
	appendRaw(t, p, `{"type":"commit","compaction":{"id":"cmp","trigger":"manual","summary":"s"}}`+"\n")
	if _, err := st.loadSession("cdcd5656"); err == nil || !strings.Contains(err.Error(), "compaction timestamp is required") {
		t.Fatalf("v3 commit without a compaction timestamp must be rejected explicitly, got %v", err)
	}
}
