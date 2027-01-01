package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goru/internal/record"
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

func transcriptKinds(t *testing.T, path string) []string {
	t.Helper()
	raw := bytes.TrimSuffix(readTranscript(t, path), []byte("\n"))
	var kinds []string
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var rec struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("unmarshal transcript line %q: %v", line, err)
		}
		kinds = append(kinds, rec.Kind)
	}
	return kinds
}

func transcriptLines(t *testing.T, path string) int {
	t.Helper()
	return bytes.Count(readTranscript(t, path), []byte{'\n'})
}

func mustAppendRecord(t *testing.T, st *Store, id string, rec record.Record) (record.Record, int) {
	t.Helper()
	appended, seq, err := st.AppendRecord(id, rec)
	if err != nil {
		t.Fatalf("AppendRecord(%s): %v", id, err)
	}
	return appended, seq
}

func userRecord(text string) record.Record {
	return record.Record{Kind: record.KindUser, User: &record.User{Text: text}}
}

func modelRecord(ts time.Time, calls ...record.ToolCall) record.Record {
	if calls == nil {
		calls = []record.ToolCall{}
	}
	return record.Record{Kind: record.KindModel, TS: ts, Model: &record.Model{ToolCalls: calls, Usage: record.Usage{}}}
}

func toolRecord(ts time.Time, callID, name string) record.Record {
	return record.Record{Kind: record.KindTool, TS: ts, Tool: &record.Tool{CallID: callID, Name: name, Content: "ok"}}
}

func encodeRecordLine(t *testing.T, rec record.Record) string {
	t.Helper()
	line, err := record.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	return string(line) + "\n"
}

func laterMetaRecord(id string, createdAt time.Time, title string) record.Record {
	return record.Record{
		Kind: record.KindMeta,
		Meta: &record.Meta{
			ID:        id,
			Title:     title,
			Workdir:   "/w",
			Model:     "m",
			Shell:     "auto",
			CreatedAt: createdAt,
		},
	}
}

func metaJSONWithoutSchema(id, created string) string {
	return fmt.Sprintf(`{"kind":"meta","ts":"2027-01-02T03:04:05Z","id":%q,"title":"t","workdir":"/w","model":"m","shell":"auto","parent":"","depth":0,"agent":"","created_at":%q}`, id, created)
}

func TestCreateSessionWritesSchema4MetaRecord(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "aaaa1111"
	created := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	err = st.CreateSession(SessionMeta{
		ID:        id,
		Title:     "starter",
		Workdir:   "/repo",
		Model:     "fast",
		Shell:     "  SH  ",
		ParentID:  "parent01",
		Depth:     1,
		Agent:     "coder",
		CreatedAt: created,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.SessionsDir(), id+".jsonl")
	if got := transcriptLines(t, path); got != 1 {
		t.Fatalf("created session must hold one meta line, got %d", got)
	}
	line := bytes.TrimSpace(readTranscript(t, path))
	decoded, err := record.Decode(line)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != record.KindMeta || decoded.Meta == nil || decoded.Meta.Schema == nil || *decoded.Meta.Schema != sessionSchemaVersion {
		t.Fatalf("line 0 must be schema 4 meta, got %+v", decoded)
	}
	if !decoded.TS.Equal(created) || !decoded.Meta.CreatedAt.Equal(created) {
		t.Fatalf("meta timestamps mismatch: ts=%v created_at=%v want %v", decoded.TS, decoded.Meta.CreatedAt, created)
	}
	if decoded.Meta.ID != id || decoded.Meta.Title != "starter" || decoded.Meta.Workdir != "/repo" || decoded.Meta.Model != "fast" || decoded.Meta.Shell != "sh" || decoded.Meta.Parent != "parent01" || decoded.Meta.Depth != 1 || decoded.Meta.Agent != "coder" {
		t.Fatalf("meta payload mismatch: %+v", decoded.Meta)
	}
	loaded, err := st.loadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.ID != id || loaded.Meta.Title != "starter" || loaded.Meta.ParentID != "parent01" || loaded.Meta.Depth != 1 || loaded.Meta.Agent != "coder" || loaded.Meta.Shell != "sh" {
		t.Fatalf("loaded meta mismatch: %+v", loaded.Meta)
	}
	if !loaded.Meta.CreatedAt.Equal(created) || !loaded.Meta.UpdatedAt.Equal(created) || len(loaded.Records) != 1 {
		t.Fatalf("loaded session mismatch: meta=%+v records=%d", loaded.Meta, len(loaded.Records))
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
	if loaded.Meta.CreatedAt.IsZero() || !loaded.Meta.UpdatedAt.Equal(loaded.Records[0].TS) {
		t.Fatalf("created meta must derive updated_at from its record ts: %+v", loaded.Meta)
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
	createdAt := loaded.Meta.CreatedAt
	rec, _, err := st.AppendRecord("abab1213", record.Record{Kind: record.KindMeta, Meta: &record.Meta{ID: "abab1213", Title: "updated", Shell: " PowerShell ", CreatedAt: createdAt}})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Meta.Shell != "powershell" {
		t.Fatalf("returned meta shell must normalize, got %q", rec.Meta.Shell)
	}
	loaded, err = st.loadSession("abab1213")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "updated" || loaded.Meta.Shell != "powershell" {
		t.Fatalf("updated meta mismatch: %+v", loaded.Meta)
	}
	if _, _, err := st.AppendRecord("abab1213", record.Record{Kind: record.KindMeta, Meta: &record.Meta{ID: "abab1213", Title: "cleared", Shell: "", CreatedAt: createdAt}}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.loadSession("abab1213")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "auto" {
		t.Fatalf("omitted shell in later meta must normalize to auto, got %q", loaded.Meta.Shell)
	}

	if err := st.CreateSession(SessionMeta{ID: "abab1214", Title: "bad", Shell: "custom-shell"}); err == nil || !strings.Contains(err.Error(), "unknown shell") {
		t.Fatalf("unknown shell on create must be rejected, got %v", err)
	}
	path := filepath.Join(st.SessionsDir(), "abab1213.jsonl")
	before := readTranscript(t, path)
	if _, _, err := st.AppendRecord("abab1213", record.Record{Kind: record.KindMeta, Meta: &record.Meta{ID: "abab1213", Title: "bad", Shell: "custom-shell", CreatedAt: createdAt}}); err == nil || !strings.Contains(err.Error(), "unknown shell") {
		t.Fatalf("unknown shell in later meta must be rejected, got %v", err)
	}
	if after := readTranscript(t, path); !bytes.Equal(before, after) {
		t.Fatal("rejected shell meta must not append to the transcript")
	}

	invalidPath := filepath.Join(st.SessionsDir(), "abab1216.jsonl")
	schema := sessionSchemaVersion
	invalidRec := record.Record{Kind: record.KindMeta, TS: createdAt, Meta: &record.Meta{Schema: &schema, ID: "abab1216", Title: "bad", Shell: "custom-shell", CreatedAt: createdAt}}
	invalid, err := record.Encode(invalidRec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(invalidPath, append(invalid, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.loadSession("abab1216"); err == nil || !strings.Contains(err.Error(), "unknown shell") {
		t.Fatalf("unknown shell in persisted session must fail load, got %v", err)
	}
}

func TestAppendRecordReturnsRecordAndSeq(t *testing.T) {
	st, path := newSessionStore(t, "aaaa1111")
	ts1 := time.Date(2027, 1, 2, 4, 0, 0, 0, time.UTC)
	first, seq := mustAppendRecord(t, st, "aaaa1111", userRecord("first"))
	if seq != 1 {
		t.Fatalf("first appended record seq = %d, want 1", seq)
	}
	if first.TS.IsZero() || first.Kind != record.KindUser || first.User.Text != "first" {
		t.Fatalf("returned record must be filled and match input: %+v", first)
	}
	second, seq := mustAppendRecord(t, st, "aaaa1111", record.Record{
		Kind: record.KindModel,
		TS:   ts1,
		Model: &record.Model{
			Text:      "answer",
			Reasoning: "why",
			ToolCalls: []record.ToolCall{{ID: "c1", Name: "read", Arguments: "{}"}},
			Usage:     record.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5},
		},
	})
	if seq != 2 || !second.TS.Equal(ts1) {
		t.Fatalf("second append = seq %d ts %v, want seq 2 ts %v", seq, second.TS, ts1)
	}
	third, seq := mustAppendRecord(t, st, "aaaa1111", record.Record{
		Kind: record.KindTool,
		TS:   ts1.Add(time.Second),
		Tool: &record.Tool{CallID: "c1", Name: "read", Content: "ok", IsError: true, DurationMs: 12},
	})
	if seq != 3 {
		t.Fatalf("third append seq = %d, want 3", seq)
	}
	if got, want := strings.Join(transcriptKinds(t, path), ","), "meta,user,model,tool"; got != want {
		t.Fatalf("transcript kinds = %q, want %q", got, want)
	}
	loaded, err := st.loadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 4 {
		t.Fatalf("expected meta plus three records, got %d", len(loaded.Records))
	}
	if loaded.Records[0].Kind != record.KindMeta || loaded.Records[1].Kind != record.KindUser || loaded.Records[2].Kind != record.KindModel || loaded.Records[3].Kind != record.KindTool {
		t.Fatalf("unexpected record order: %+v", loaded.Records)
	}
	if !loaded.Records[1].TS.Equal(first.TS) || !loaded.Records[2].TS.Equal(ts1) || !loaded.Records[3].TS.Equal(third.TS) {
		t.Fatal("loaded record timestamps must match returned records")
	}
	if loaded.Records[2].Model.Text != "answer" || loaded.Records[2].Model.Reasoning != "why" || loaded.Records[2].Model.Usage.TotalTokens != 5 {
		t.Fatalf("model record mismatch: %+v", loaded.Records[2].Model)
	}
	if loaded.Records[3].Tool.CallID != "c1" || loaded.Records[3].Tool.Name != "read" || loaded.Records[3].Tool.Content != "ok" || !loaded.Records[3].Tool.IsError || loaded.Records[3].Tool.DurationMs != 12 {
		t.Fatalf("tool record mismatch: %+v", loaded.Records[3].Tool)
	}
	if !loaded.Meta.UpdatedAt.Equal(third.TS) {
		t.Fatalf("updated_at = %v, want last record ts %v", loaded.Meta.UpdatedAt, third.TS)
	}
}

func TestAppendRecordRejectsInvalidAndMissingSessions(t *testing.T) {
	st, path := newSessionStore(t, "aaaa1111")
	before := readTranscript(t, path)
	if _, _, err := st.AppendRecord("aaaa1111", record.Record{Kind: record.KindUser}); err == nil || !strings.Contains(err.Error(), "invalid record") {
		t.Fatalf("record without payload must be rejected, got %v", err)
	}
	if after := readTranscript(t, path); !bytes.Equal(before, after) {
		t.Fatal("invalid record must not append to the transcript")
	}
	unencodable := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, _, err := st.AppendRecord("aaaa1111", record.Record{Kind: record.KindUser, TS: unencodable, User: &record.User{Text: "bad time"}}); err == nil || !strings.Contains(err.Error(), "marshal session record") {
		t.Fatalf("unencodable timestamp must fail before writing, got %v", err)
	}
	if after := readTranscript(t, path); !bytes.Equal(before, after) {
		t.Fatal("encoding failure must leave the transcript untouched")
	}
	if _, _, err := st.AppendRecord("eeee5555", userRecord("missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing session, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(st.SessionsDir(), "eeee5555.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("append must never create a session transcript, got %v", err)
	}
}

func TestAppendRecordEnforcesMetaInvariants(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "aaaa1111"
	created := time.Date(2027, 1, 2, 3, 0, 0, 0, time.UTC)
	if err := st.CreateSession(SessionMeta{ID: id, Title: "shape", CreatedAt: created}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.SessionsDir(), id+".jsonl")
	before := readTranscript(t, path)

	schema := sessionSchemaVersion
	schemaMeta := laterMetaRecord(id, created, "hijack")
	schemaMeta.Meta.Schema = &schema
	if _, _, err := st.AppendRecord(id, schemaMeta); err == nil || !strings.Contains(err.Error(), "schema is only allowed on the first meta record") {
		t.Fatalf("later meta with schema must be rejected, got %v", err)
	}
	if _, _, err := st.AppendRecord(id, laterMetaRecord("bbbb2222", created, "hijack")); err == nil || !strings.Contains(err.Error(), "session id mismatch") {
		t.Fatalf("meta with different id must be rejected, got %v", err)
	}
	if _, _, err := st.AppendRecord(id, laterMetaRecord(id, created.Add(time.Second), "hijack")); err == nil || !strings.Contains(err.Error(), "created_at mismatch") {
		t.Fatalf("meta with different created_at must be rejected, got %v", err)
	}
	emptyID := laterMetaRecord("", created, "hijack")
	if _, _, err := st.AppendRecord(id, emptyID); err == nil || !strings.Contains(err.Error(), "meta id is required") {
		t.Fatalf("meta with empty id must be rejected, got %v", err)
	}
	if after := readTranscript(t, path); !bytes.Equal(before, after) {
		t.Fatal("rejected meta records must leave the transcript untouched")
	}

	updateTS := created.Add(time.Minute)
	update := laterMetaRecord(id, created, "renamed")
	update.TS = updateTS
	update.Meta.Shell = "  SH "
	update.Meta.Workdir = "/new"
	update.Meta.Parent = "parent01"
	update.Meta.Depth = 2
	update.Meta.Agent = "reviewer"
	appended, seq := mustAppendRecord(t, st, id, update)
	if seq != 1 || appended.Meta.Shell != "sh" {
		t.Fatalf("valid later meta = seq %d record %+v", seq, appended)
	}
	loaded, err := st.loadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "renamed" || loaded.Meta.Shell != "sh" || loaded.Meta.Workdir != "/new" || loaded.Meta.ParentID != "parent01" || loaded.Meta.Depth != 2 || loaded.Meta.Agent != "reviewer" {
		t.Fatalf("later meta must replace metadata: %+v", loaded.Meta)
	}
	if !loaded.Meta.CreatedAt.Equal(created) || !loaded.Meta.UpdatedAt.Equal(updateTS) {
		t.Fatalf("meta timestamps mismatch: %+v", loaded.Meta)
	}
	if len(loaded.Records) != 2 || loaded.Records[0].Meta.Title != "shape" || loaded.Records[1].Meta.Title != "renamed" {
		t.Fatalf("records must keep both meta records in seq order: %+v", loaded.Records)
	}
}

func TestLoadSessionEnforcesMetaInvariantsAndSchema(t *testing.T) {
	const created = "2027-01-02T03:04:05Z"
	const id = "cccc3333"
	base := metaJSONWithoutSchema(id, created)
	withSchema := strings.Replace(base, `"title"`, `"schema":4,"title"`, 1)
	schema3 := strings.Replace(base, `"title"`, `"schema":3,"title"`, 1)
	cases := []struct {
		name  string
		lines []string
		want  string
	}{
		{name: "legacy schema 3", lines: []string{schema3}, want: "unsupported schema 3 (want 4)"},
		{name: "missing schema on line 0", lines: []string{base}, want: "first record must be schema 4 meta"},
		{name: "non meta line 0", lines: []string{`{"kind":"user","ts":"2027-01-02T03:04:05Z","text":"hi"}`}, want: "first record must be schema 4 meta"},
		{name: "empty file", lines: nil, want: "missing schema 4 meta record"},
		{name: "line 0 id mismatch", lines: []string{strings.Replace(withSchema, id, "bbbb2222", 1)}, want: "session id mismatch"},
		{name: "later schema", lines: []string{withSchema, withSchema}, want: "schema is only allowed on line 0"},
		{name: "later id mismatch", lines: []string{withSchema, strings.Replace(base, id, "dddd4444", 1)}, want: "session id mismatch"},
		{name: "later created_at mismatch", lines: []string{withSchema, metaJSONWithoutSchema(id, "2027-01-03T03:04:05Z")}, want: "created_at mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(st.SessionsDir(), id+".jsonl")
			var content string
			if len(tc.lines) > 0 {
				content = strings.Join(tc.lines, "\n") + "\n"
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := st.loadSession(id); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("load error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestLoadSessionToleratesTornFinalLine(t *testing.T) {
	st, path := newSessionStore(t, "ffff6666")
	mustAppendRecord(t, st, "ffff6666", userRecord("first"))
	appendRaw(t, path, `{"kind":"user","ts":"2027-01-02T03:04:05Z","text":"tor`)

	loaded, err := st.loadSession("ffff6666")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 2 || loaded.Records[1].User.Text != "first" {
		t.Fatalf("a torn final line must be dropped: %+v", loaded.Records)
	}
	list, err := st.LoadSessions()
	if err != nil || len(list) != 1 || len(list[0].Records) != 2 {
		t.Fatalf("LoadSessions must tolerate the torn final line: %+v err=%v", list, err)
	}
	appended, seq := mustAppendRecord(t, st, "ffff6666", userRecord("second"))
	if seq != 2 || appended.User.Text != "second" {
		t.Fatalf("append after torn tail = seq %d %+v", seq, appended)
	}
	appendRaw(t, path, `{"kind":"user","ts":"2027-01-02T03:04:06Z","text":"complete but unterminated"}`)
	loaded, err = st.loadSession("ffff6666")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 3 || loaded.Records[2].User.Text != "second" {
		t.Fatalf("an unterminated complete JSON line must still be dropped: %+v", loaded.Records)
	}
	if _, seq := mustAppendRecord(t, st, "ffff6666", userRecord("third")); seq != 3 {
		t.Fatalf("third append seq = %d, want 3", seq)
	}
	loaded, err = st.loadSession("ffff6666")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 4 || loaded.Records[1].User.Text != "first" || loaded.Records[2].User.Text != "second" || loaded.Records[3].User.Text != "third" {
		t.Fatalf("records appended after torn tails must stay ordered: %+v", loaded.Records)
	}
	if got, want := strings.Join(transcriptKinds(t, path), ","), "meta,user,user,user"; got != want {
		t.Fatalf("transcript kinds = %q, want %q", got, want)
	}
	if got := transcriptLines(t, path); got != 4 {
		t.Fatalf("expected four terminated lines, got %d", got)
	}
}

func TestRepairDropsATornTailLongerThanTheScanWindow(t *testing.T) {
	st, path := newSessionStore(t, "dddd4444")
	huge, err := record.Encode(record.Record{
		Kind: record.KindUser,
		TS:   time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC),
		User: &record.User{Text: strings.Repeat("<&\x01", (1<<20)/3)},
	})
	if err != nil {
		t.Fatal(err)
	}
	torn := huge[:len(huge)*3/4]
	if len(torn) <= 1<<20 {
		t.Fatalf("fixture must leave a torn tail wider than the scan window, got %d bytes", len(torn))
	}
	appendRaw(t, path, string(torn))

	loaded, err := st.loadSession("dddd4444")
	if err != nil || len(loaded.Records) != 1 {
		t.Fatalf("an unterminated record must not load: records=%d err=%v", len(loaded.Records), err)
	}
	mustAppendRecord(t, st, "dddd4444", userRecord("after the long tear"))
	loaded, err = st.loadSession("dddd4444")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 2 || loaded.Records[1].User.Text != "after the long tear" {
		t.Fatalf("records appended after the long tear must load: %+v", loaded.Records)
	}
	if got, want := strings.Join(transcriptKinds(t, path), ","), "meta,user"; got != want {
		t.Fatalf("the long torn tail must be gone, got %q", got)
	}
	if size := len(readTranscript(t, path)); size > 4096 {
		t.Fatalf("the repaired transcript must not keep the torn bytes, got %d bytes", size)
	}
}

func TestAppendRecordRefusesFileWithSingleUnterminatedRecord(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.SessionsDir(), "eeee5555.jsonl")
	torn := `{"kind":"meta","ts":"2027-01-02T03:04:05Z","schema":4,"id":"eeee5555"`
	if err := os.WriteFile(path, []byte(torn), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AppendRecord("eeee5555", userRecord("must not land")); err == nil || !strings.Contains(err.Error(), "refusing to append") {
		t.Fatalf("append onto a single unterminated record must fail explicitly, got %v", err)
	}
	if got := readTranscript(t, path); string(got) != torn {
		t.Fatalf("a rejected append must leave the file untouched, got %q", got)
	}
	if _, err := st.loadSession("eeee5555"); err == nil || !strings.Contains(err.Error(), "missing schema 4 meta record") {
		t.Fatalf("a file holding no complete meta record must fail explicitly, got %v", err)
	}
	if _, err := st.LoadSessions(); err == nil {
		t.Fatal("session list must surface an unreadable transcript")
	}
}

func TestLoadSessionRejectsMalformedCompleteLines(t *testing.T) {
	cases := []struct {
		name string
		line string
		want string
	}{
		{name: "malformed JSON", line: `{"kind":"user","ts":"2027-01-02T03:04:05Z","text":"tor`, want: "decode record"},
		{name: "unknown field", line: `{"kind":"user","ts":"2027-01-02T03:04:05Z","text":"x","extra":1}`, want: `unknown field "extra"`},
		{name: "trailing data", line: `{"kind":"user","ts":"2027-01-02T03:04:05Z","text":"x"} {}`, want: "trailing data"},
		{name: "blank line", line: ``, want: "blank line"},
		{name: "missing required field", line: `{"kind":"user","ts":"2027-01-02T03:04:05Z"}`, want: `missing required field "text"`},
		{name: "unknown kind", line: `{"kind":"turn","ts":"2027-01-02T03:04:05Z"}`, want: "unknown record kind"},
		{name: "unknown variant", line: `{"kind":"system","ts":"2027-01-02T03:04:05Z","variant":"mystery"}`, want: "unknown system variant"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, path := newSessionStore(t, "cccc3333")
			appendRaw(t, path, tc.line+"\n")
			if _, err := st.loadSession("cccc3333"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("load error = %v, want containing %q", err, tc.want)
			}
			if _, err := st.LoadSessions(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadSessions error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestLoadSessionRejectsInvalidToolSequences(t *testing.T) {
	base := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name    string
		records []record.Record
		want    string
	}{
		{
			name:    "orphan tool",
			records: []record.Record{toolRecord(base, "c1", "read")},
			want:    "no pending tool call",
		},
		{
			name: "duplicate answered tool",
			records: []record.Record{
				modelRecord(base, record.ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				toolRecord(base.Add(time.Second), "c1", "read"),
				toolRecord(base.Add(2*time.Second), "c1", "read"),
			},
			want: "no pending tool call",
		},
		{
			name: "model while pending",
			records: []record.Record{
				modelRecord(base, record.ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				modelRecord(base.Add(time.Second)),
			},
			want: "not allowed while 1 tool call(s) are pending",
		},
		{
			name: "user while pending",
			records: []record.Record{
				modelRecord(base, record.ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				{Kind: record.KindUser, TS: base.Add(time.Second), User: &record.User{Text: "blocked"}},
			},
			want: "not allowed while 1 tool call(s) are pending",
		},
		{
			name: "unknown pending call",
			records: []record.Record{
				modelRecord(base, record.ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				toolRecord(base.Add(time.Second), "c2", "read"),
			},
			want: "does not match a pending tool call",
		},
		{
			name: "tool name mismatch",
			records: []record.Record{
				modelRecord(base, record.ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				toolRecord(base.Add(time.Second), "c1", "shell"),
			},
			want: `has name "shell", want "read"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, path := newSessionStore(t, "cccc3333")
			var raw strings.Builder
			for _, rec := range tc.records {
				raw.WriteString(encodeRecordLine(t, rec))
			}
			appendRaw(t, path, raw.String())
			if _, err := st.loadSession("cccc3333"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("load error = %v, want containing %q", err, tc.want)
			}
			if _, err := st.LoadSessions(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadSessions error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestAppendRecordEnforcesToolSequence(t *testing.T) {
	st, path := newSessionStore(t, "aaaa1111")
	loaded, err := st.loadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	created := loaded.Meta.CreatedAt
	base := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

	before := readTranscript(t, path)
	if _, _, err := st.AppendRecord("aaaa1111", toolRecord(base, "c1", "read")); err == nil || !strings.Contains(err.Error(), "no pending tool call") {
		t.Fatalf("orphan tool append error = %v", err)
	}
	if got := readTranscript(t, path); !bytes.Equal(before, got) {
		t.Fatal("rejected orphan tool must not append")
	}

	readCall := record.ToolCall{ID: "c1", Name: "read", Arguments: "{}"}
	shellCall := record.ToolCall{ID: "c2", Name: "shell", Arguments: "{}"}
	if _, seq := mustAppendRecord(t, st, "aaaa1111", modelRecord(base, readCall, shellCall)); seq != 1 {
		t.Fatalf("model seq = %d, want 1", seq)
	}
	before = readTranscript(t, path)
	if _, _, err := st.AppendRecord("aaaa1111", userRecord("blocked")); err == nil || !strings.Contains(err.Error(), "not allowed while 2 tool call(s) are pending") {
		t.Fatalf("user while pending error = %v", err)
	}
	if _, _, err := st.AppendRecord("aaaa1111", modelRecord(base.Add(time.Second))); err == nil || !strings.Contains(err.Error(), "not allowed while 2 tool call(s) are pending") {
		t.Fatalf("model while pending error = %v", err)
	}
	if _, _, err := st.AppendRecord("aaaa1111", toolRecord(base.Add(time.Second), "c1", "shell")); err == nil || !strings.Contains(err.Error(), `want "read"`) {
		t.Fatalf("wrong tool name error = %v", err)
	}
	if _, _, err := st.AppendRecord("aaaa1111", toolRecord(base.Add(time.Second), "c3", "read")); err == nil || !strings.Contains(err.Error(), "does not match a pending tool call") {
		t.Fatalf("unknown call id error = %v", err)
	}
	if got := readTranscript(t, path); !bytes.Equal(before, got) {
		t.Fatal("records rejected while tools are pending must not append")
	}

	metaRec := laterMetaRecord("aaaa1111", created, "during run")
	metaRec.TS = base.Add(2 * time.Second)
	if _, seq := mustAppendRecord(t, st, "aaaa1111", metaRec); seq != 2 {
		t.Fatalf("meta while pending seq = %d, want 2", seq)
	}
	if _, seq := mustAppendRecord(t, st, "aaaa1111", toolRecord(base.Add(3*time.Second), "c2", "shell")); seq != 3 {
		t.Fatalf("first tool seq = %d, want 3", seq)
	}
	partial, err := st.loadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if len(partial.Records) != 4 || partial.Meta.Title != "during run" {
		t.Fatalf("trailing pending calls and interspersed meta must load: %+v", partial)
	}

	before = readTranscript(t, path)
	if _, _, err := st.AppendRecord("aaaa1111", toolRecord(base.Add(4*time.Second), "c2", "shell")); err == nil || !strings.Contains(err.Error(), "does not match a pending tool call") {
		t.Fatalf("duplicate answered tool error = %v", err)
	}
	if got := readTranscript(t, path); !bytes.Equal(before, got) {
		t.Fatal("duplicate answered tool must not append")
	}

	if _, seq := mustAppendRecord(t, st, "aaaa1111", toolRecord(base.Add(4*time.Second), "c1", "read")); seq != 4 {
		t.Fatalf("second tool seq = %d, want 4", seq)
	}
	if _, seq := mustAppendRecord(t, st, "aaaa1111", userRecord("after tools")); seq != 5 {
		t.Fatalf("user after tools seq = %d, want 5", seq)
	}
	final, err := st.loadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Records) != 6 {
		t.Fatalf("expected six records after clearing pending calls, got %d", len(final.Records))
	}
	if got, want := strings.Join(transcriptKinds(t, path), ","), "meta,model,meta,tool,tool,user"; got != want {
		t.Fatalf("transcript kinds = %q, want %q", got, want)
	}
}

func TestAppendRecordRejectsInvalidAfterCachedAppends(t *testing.T) {
	st, path := newSessionStore(t, "eeee6666")
	loaded, err := st.loadSession("eeee6666")
	if err != nil {
		t.Fatal(err)
	}
	created := loaded.Meta.CreatedAt
	base := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, seq := mustAppendRecord(t, st, "eeee6666", userRecord("one")); seq != 1 {
		t.Fatalf("first user seq = %d, want 1", seq)
	}
	if _, seq := mustAppendRecord(t, st, "eeee6666", modelRecord(base, record.ToolCall{ID: "c1", Name: "read", Arguments: "{}"})); seq != 2 {
		t.Fatalf("model seq = %d, want 2", seq)
	}
	before := readTranscript(t, path)
	if _, _, err := st.AppendRecord("eeee6666", userRecord("blocked")); err == nil || !strings.Contains(err.Error(), "not allowed while 1 tool call(s) are pending") {
		t.Fatalf("cached sequence rejection error = %v", err)
	}
	if _, _, err := st.AppendRecord("eeee6666", laterMetaRecord("bbbb2222", created, "wrong id")); err == nil || !strings.Contains(err.Error(), "session id mismatch") {
		t.Fatalf("cached meta id rejection error = %v", err)
	}
	if _, _, err := st.AppendRecord("eeee6666", laterMetaRecord("eeee6666", created.Add(time.Second), "wrong created")); err == nil || !strings.Contains(err.Error(), "created_at mismatch") {
		t.Fatalf("cached meta created_at rejection error = %v", err)
	}
	if _, _, err := st.AppendRecord("eeee6666", record.Record{Kind: record.KindCompaction, Compaction: &record.CompactionEntry{ID: "cmp1", Trigger: "manual", Summary: "s", FirstKept: 10}}); err == nil || !strings.Contains(err.Error(), "compaction first_kept 10 exceeds record seq 3") {
		t.Fatalf("cached compaction rejection error = %v", err)
	}
	if _, _, err := st.AppendRecord("eeee6666", toolRecord(base.Add(time.Second), "c2", "read")); err == nil || !strings.Contains(err.Error(), "does not match a pending tool call") {
		t.Fatalf("cached tool rejection error = %v", err)
	}
	if got := readTranscript(t, path); !bytes.Equal(before, got) {
		t.Fatal("records rejected by cached validation must not append")
	}
	if _, seq := mustAppendRecord(t, st, "eeee6666", toolRecord(base.Add(2*time.Second), "c1", "read")); seq != 3 {
		t.Fatalf("tool after rejected appends seq = %d, want 3", seq)
	}
	if _, seq := mustAppendRecord(t, st, "eeee6666", userRecord("two")); seq != 4 {
		t.Fatalf("user after tool seq = %d, want 4", seq)
	}
	final, err := st.loadSession("eeee6666")
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Records) != 5 {
		t.Fatalf("expected five records, got %d", len(final.Records))
	}
	if got, want := strings.Join(transcriptKinds(t, path), ","), "meta,user,model,tool,user"; got != want {
		t.Fatalf("transcript kinds = %q, want %q", got, want)
	}
}

func TestAppendRecordDetectsExternalFileChanges(t *testing.T) {
	t.Run("external append advances seq", func(t *testing.T) {
		st, path := newSessionStore(t, "eeee1111")
		if _, seq := mustAppendRecord(t, st, "eeee1111", userRecord("cached")); seq != 1 {
			t.Fatalf("cached append seq = %d, want 1", seq)
		}
		external := record.Record{Kind: record.KindUser, TS: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC), User: &record.User{Text: "external"}}
		appendRaw(t, path, encodeRecordLine(t, external))
		if _, seq := mustAppendRecord(t, st, "eeee1111", userRecord("next")); seq != 3 {
			t.Fatalf("append after external edit seq = %d, want 3", seq)
		}
		loaded, err := st.loadSession("eeee1111")
		if err != nil {
			t.Fatal(err)
		}
		if len(loaded.Records) != 4 || loaded.Records[1].User.Text != "cached" || loaded.Records[2].User.Text != "external" || loaded.Records[3].User.Text != "next" {
			t.Fatalf("external append ordering mismatch: %+v", loaded.Records)
		}
	})

	t.Run("external truncate resets seq", func(t *testing.T) {
		st, path := newSessionStore(t, "eeee2222")
		mustAppendRecord(t, st, "eeee2222", userRecord("one"))
		mustAppendRecord(t, st, "eeee2222", userRecord("two"))
		raw := readTranscript(t, path)
		firstLine := raw[:bytes.IndexByte(raw, '\n')+1]
		if err := os.WriteFile(path, firstLine, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, seq := mustAppendRecord(t, st, "eeee2222", userRecord("after truncate")); seq != 1 {
			t.Fatalf("append after external truncate seq = %d, want 1", seq)
		}
		loaded, err := st.loadSession("eeee2222")
		if err != nil {
			t.Fatal(err)
		}
		if len(loaded.Records) != 2 || loaded.Records[1].User.Text != "after truncate" {
			t.Fatalf("truncated session reload mismatch: %+v", loaded.Records)
		}
	})

	t.Run("external malformed line fails", func(t *testing.T) {
		st, path := newSessionStore(t, "eeee3333")
		mustAppendRecord(t, st, "eeee3333", userRecord("one"))
		appendRaw(t, path, `{"kind":"user","ts":"2027-01-02T03:04:05Z","text":"tor`+"\n")
		corrupt := readTranscript(t, path)
		if _, _, err := st.AppendRecord("eeee3333", userRecord("must not land")); err == nil || !strings.Contains(err.Error(), "decode record") {
			t.Fatalf("append over externally corrupted line error = %v", err)
		}
		if after := readTranscript(t, path); !bytes.Equal(corrupt, after) {
			t.Fatal("failed append over corrupted file must not modify it")
		}
		if _, err := st.loadSession("eeee3333"); err == nil || !strings.Contains(err.Error(), "decode record") {
			t.Fatalf("load of externally corrupted file error = %v", err)
		}
	})

	t.Run("external replace resets seq", func(t *testing.T) {
		st, path := newSessionStore(t, "eeee4444")
		mustAppendRecord(t, st, "eeee4444", userRecord("cached"))
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		schema := sessionSchemaVersion
		created := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
		fresh := record.Record{Kind: record.KindMeta, TS: created, Meta: &record.Meta{Schema: &schema, ID: "eeee4444", Title: "fresh meta", Shell: "auto", CreatedAt: created}}
		if err := os.WriteFile(path, []byte(encodeRecordLine(t, fresh)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, seq := mustAppendRecord(t, st, "eeee4444", userRecord("after replace")); seq != 1 {
			t.Fatalf("append after external replace seq = %d, want 1", seq)
		}
		loaded, err := st.loadSession("eeee4444")
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Meta.Title != "fresh meta" || len(loaded.Records) != 2 || loaded.Records[1].User.Text != "after replace" {
			t.Fatalf("replaced session mismatch: meta=%+v records=%+v", loaded.Meta, loaded.Records)
		}
	})

	t.Run("external remove and recreate", func(t *testing.T) {
		st, path := newSessionStore(t, "eeee8888")
		mustAppendRecord(t, st, "eeee8888", userRecord("cached"))
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AppendRecord("eeee8888", userRecord("missing")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("append to removed session error = %v, want os.ErrNotExist", err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed append must not recreate session file: %v", err)
		}
		schema := sessionSchemaVersion
		created := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
		fresh := record.Record{Kind: record.KindMeta, TS: created, Meta: &record.Meta{Schema: &schema, ID: "eeee8888", Title: "recreated externally", Shell: "auto", CreatedAt: created}}
		if err := os.WriteFile(path, []byte(encodeRecordLine(t, fresh)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, seq := mustAppendRecord(t, st, "eeee8888", userRecord("after")); seq != 1 {
			t.Fatalf("append after external recreate seq = %d, want 1", seq)
		}
		loaded, err := st.loadSession("eeee8888")
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Meta.Title != "recreated externally" || len(loaded.Records) != 2 || loaded.Records[1].User.Text != "after" {
			t.Fatalf("externally recreated session mismatch: meta=%+v records=%+v", loaded.Meta, loaded.Records)
		}
	})

	t.Run("torn tail after cached state", func(t *testing.T) {
		st, path := newSessionStore(t, "eeee5555")
		mustAppendRecord(t, st, "eeee5555", userRecord("before"))
		appendRaw(t, path, `{"kind":"user","ts":"2027-01-02T03:04:05Z","text":"tor`)
		if _, seq := mustAppendRecord(t, st, "eeee5555", userRecord("after")); seq != 2 {
			t.Fatalf("append after torn tail seq = %d, want 2", seq)
		}
		loaded, err := st.loadSession("eeee5555")
		if err != nil {
			t.Fatal(err)
		}
		if len(loaded.Records) != 3 || loaded.Records[1].User.Text != "before" || loaded.Records[2].User.Text != "after" {
			t.Fatalf("torn tail repair mismatch: %+v", loaded.Records)
		}
		if got, want := strings.Join(transcriptKinds(t, path), ","), "meta,user,user"; got != want {
			t.Fatalf("transcript kinds = %q, want %q", got, want)
		}
		if got := transcriptLines(t, path); got != 3 {
			t.Fatalf("torn tail must be truncated before append, got %d lines", got)
		}
	})
}

func TestDeleteSessionEvictsCachedAppendState(t *testing.T) {
	st, path := newSessionStore(t, "eeee7777")
	if _, seq := mustAppendRecord(t, st, "eeee7777", modelRecord(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC), record.ToolCall{ID: "c1", Name: "read", Arguments: "{}"})); seq != 1 {
		t.Fatalf("model seq = %d, want 1", seq)
	}
	if err := st.DeleteSession("eeee7777"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted session file still exists: %v", err)
	}
	if err := st.CreateSession(SessionMeta{ID: "eeee7777", Title: "recreated"}); err != nil {
		t.Fatal(err)
	}
	if _, seq := mustAppendRecord(t, st, "eeee7777", userRecord("fresh")); seq != 1 {
		t.Fatalf("append after recreate seq = %d, want 1", seq)
	}
	loaded, err := st.loadSession("eeee7777")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "recreated" || len(loaded.Records) != 2 || loaded.Records[1].User.Text != "fresh" {
		t.Fatalf("recreated session mismatch: meta=%+v records=%+v", loaded.Meta, loaded.Records)
	}
	if got, want := strings.Join(transcriptKinds(t, path), ","), "meta,user"; got != want {
		t.Fatalf("transcript kinds = %q, want %q", got, want)
	}
}

func TestCompactionFirstKeptBounds(t *testing.T) {
	st, path := newSessionStore(t, "cccc3333")
	mustAppendRecord(t, st, "cccc3333", userRecord("seed"))
	before := readTranscript(t, path)
	_, _, err := st.AppendRecord("cccc3333", record.Record{
		Kind:       record.KindCompaction,
		Compaction: &record.CompactionEntry{ID: "cmp1", Trigger: "manual", Summary: "s", FirstKept: 3},
	})
	if err == nil || !strings.Contains(err.Error(), "first_kept 3 exceeds record seq 2") {
		t.Fatalf("first_kept beyond the new record seq must fail, got %v", err)
	}
	if after := readTranscript(t, path); !bytes.Equal(before, after) {
		t.Fatal("rejected compaction must not append")
	}
	_, _, err = st.AppendRecord("cccc3333", record.Record{
		Kind:       record.KindCompaction,
		Compaction: &record.CompactionEntry{ID: "cmp1", Trigger: "manual", Summary: "s", FirstKept: -1},
	})
	if err == nil || !strings.Contains(err.Error(), "first_kept must be >= 0") {
		t.Fatalf("negative first_kept must fail, got %v", err)
	}
	compaction, seq := mustAppendRecord(t, st, "cccc3333", record.Record{
		Kind:       record.KindCompaction,
		Compaction: &record.CompactionEntry{ID: "cmp1", Trigger: "manual", Summary: "s", FirstKept: 2},
	})
	if seq != 2 || compaction.Compaction.FirstKept != 2 {
		t.Fatalf("compaction record = seq %d %+v", seq, compaction)
	}
	if _, seq := mustAppendRecord(t, st, "cccc3333", userRecord("next")); seq != 3 {
		t.Fatalf("next seq = %d, want 3", seq)
	}
	loaded, err := st.loadSession("cccc3333")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 4 || loaded.Records[2].Compaction.FirstKept != 2 {
		t.Fatalf("loaded compaction mismatch: %+v", loaded.Records)
	}

	rawSt, path := newSessionStore(t, "cccc4444")
	userLine, err := record.Encode(record.Record{Kind: record.KindUser, TS: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC), User: &record.User{Text: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	badCmp, err := record.Encode(record.Record{
		Kind:       record.KindCompaction,
		TS:         time.Date(2027, 1, 2, 3, 4, 6, 0, time.UTC),
		Compaction: &record.CompactionEntry{ID: "cmp1", Trigger: "manual", Summary: "s", FirstKept: 5, ReadFiles: []string{}, ModifiedFiles: []string{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	appendRaw(t, path, string(userLine)+"\n"+string(badCmp)+"\n")
	if _, err := rawSt.loadSession("cccc4444"); err == nil || !strings.Contains(err.Error(), "compaction first_kept 5 exceeds record seq 2") {
		t.Fatalf("load must reject out-of-bounds first_kept, got %v", err)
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
	mustAppendRecord(t, st, parentID, userRecord("keep me"))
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
	if err != nil || loaded.Meta.Title != "parent" || len(loaded.Records) != 2 || loaded.Records[1].User.Text != "keep me" {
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
				mustAppendRecord(t, st, id, userRecord("work"))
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
