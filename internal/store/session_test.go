package store

import (
	"bytes"
	"encoding/json"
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

func TestAppendMessagesPersistsAStepAsOneRecord(t *testing.T) {
	st, p := newSessionStore(t, "aaaa1111")
	entries := toolStepEntries()

	if err := st.AppendMessages("aaaa1111", entries...); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,messages"; got != want {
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
	if !rec.TS.Equal(entries[0].Timestamp) {
		t.Fatalf("expected the record timestamp to mirror the first message, got %v want %v", rec.TS, entries[0].Timestamp)
	}

	loaded, err := st.LoadSession("aaaa1111")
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

	if err := st.AppendTurn("aaaa1111", nil, MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "next turn"}}); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,messages,messages"; got != want {
		t.Fatalf("a turn without meta must use the messages record type, got %q", got)
	}
	if err := st.AppendTurn("aaaa1111", &SessionMeta{ID: "aaaa1111", Title: "titled", UpdatedAt: time.Now().UTC()}, MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "titled turn"}}); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,messages,messages,turn"; got != want {
		t.Fatalf("a turn with meta must land as one combined record, got %q", got)
	}
	loaded, err = st.LoadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "titled" || loaded.Messages[len(loaded.Messages)-1].Content != "titled turn" {
		t.Fatalf("the combined turn record must load both meta and message: %+v", loaded)
	}
}

func TestSessionMetaShellRoundTripsWithoutStoreValidation(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: "abab1212", Title: "shell", Shell: "custom-shell"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadSession("abab1212")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "custom-shell" {
		t.Fatalf("created shell did not round-trip: %+v", loaded.Meta)
	}
	if err := st.UpdateSessionMeta("abab1212", SessionMeta{ID: "abab1212", Title: "shell", Shell: "sh"}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.LoadSession("abab1212")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "sh" {
		t.Fatalf("updated shell did not round-trip: %+v", loaded.Meta)
	}
	if err := st.UpdateSessionMeta("abab1212", SessionMeta{ID: "abab1212", Title: "shell"}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.LoadSession("abab1212")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Shell != "" {
		t.Fatalf("omitted shell must load empty, got %q", loaded.Meta.Shell)
	}
}

func TestTornStepRecordLoadsNothingFromTheStep(t *testing.T) {
	st, p := newSessionStore(t, "bbbb2222")

	if err := st.AppendMessages("bbbb2222", toolStepEntries()...); err != nil {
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

	loaded, err := st.LoadSession("bbbb2222")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(loaded.Messages) != 0 {
		t.Fatalf("a torn step record must not load a partial step, got %+v", loaded.Messages)
	}
	list, err := st.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0] != loaded.Meta {
		t.Fatalf("the session list must agree with the torn transcript: %+v", list)
	}

	if err := st.AppendMessages("bbbb2222", MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "after the torn step"}}); err != nil {
		t.Fatalf("append after a torn step record: %v", err)
	}
	loaded, err = st.LoadSession("bbbb2222")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Content != "after the torn step" {
		t.Fatalf("only the record appended after the repair may load: %+v", loaded.Messages)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,messages"; got != want {
		t.Fatalf("the repair must remove the torn record completely, got %q", got)
	}
}

func TestLoadSessionReadsLegacySingleMessageRecords(t *testing.T) {
	st, p := newSessionStore(t, "cccc3333")
	legacy := strings.Join([]string{
		`{"type":"meta","meta":{"id":"cccc3333","title":"legacy","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},"ts":"2026-01-01T00:00:00Z"}`,
		`{"type":"message","message":{"role":"user","content":"u1","ts":"2026-01-01T00:00:01Z"},"ts":"2026-01-01T00:00:01Z"}`,
		`{"type":"message","message":{"role":"assistant","content":"a1","usage":{"total_tokens":12},"ts":"2026-01-01T00:00:02Z"},"ts":"2026-01-01T00:00:02Z"}`,
		`{"type":"message","message":{"role":"user","content":"u2 without an entry timestamp"},"ts":"2026-01-01T00:00:03Z"}`,
		`{"type":"messages","messages":[{"role":"assistant","tool_calls":[{"id":"c1","name":"read","arguments":"{}"}],"ts":"2026-01-01T00:00:04Z"},{"role":"tool","tool_call_id":"c1","tool_name":"read","content":"legacy tool output","is_error":true,"duration_ms":9,"ts":"2026-01-01T00:00:05Z"}],"ts":"2026-01-01T00:00:04Z"}`,
		`{"type":"compaction","compaction":{"id":"cmp_1","trigger":"manual","first_kept_index":2,"at_message_index":4,"summary":"legacy summary"},"ts":"2026-01-01T00:00:06Z"}`,
		`{"type":"message","message":{"role":"user","content":"after the compaction","ts":"2026-01-01T00:00:07Z"},"ts":"2026-01-01T00:00:07Z"}`,
		"",
	}, "\n")
	if err := os.WriteFile(p, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.LoadSession("cccc3333")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "legacy" || len(loaded.Messages) != 6 {
		t.Fatalf("legacy and current records must all load: %+v", loaded)
	}
	if loaded.Messages[1].Role != llm.RoleAssistant || loaded.Messages[1].Usage == nil || loaded.Messages[1].Usage.TotalTokens != 12 {
		t.Fatalf("legacy usage must survive: %+v", loaded.Messages[1])
	}
	if loaded.Messages[2].Role != llm.RoleUser || loaded.Messages[2].Content != "u2 without an entry timestamp" {
		t.Fatalf("legacy entries must keep their order: %+v", loaded.Messages[2])
	}
	if !loaded.Messages[2].Timestamp.Equal(time.Date(2026, 1, 1, 0, 0, 3, 0, time.UTC)) {
		t.Fatalf("a legacy message without an entry timestamp must inherit its record timestamp, got %v", loaded.Messages[2].Timestamp)
	}
	if loaded.Messages[3].Role != llm.RoleAssistant || len(loaded.Messages[3].ToolCalls) != 1 || loaded.Messages[3].ToolCalls[0].ID != "c1" {
		t.Fatalf("step record assistant mismatch: %+v", loaded.Messages[3])
	}
	if loaded.Messages[4].ToolCallID != "c1" || loaded.Messages[4].ToolName != "read" || !loaded.Messages[4].IsError || loaded.Messages[4].DurationMs != 9 || loaded.Messages[4].Content != "legacy tool output" {
		t.Fatalf("step record tool entry mismatch: %+v", loaded.Messages[4])
	}
	if len(loaded.Compactions) != 1 || loaded.Compactions[0].ID != "cmp_1" || loaded.Compactions[0].Summary != "legacy summary" {
		t.Fatalf("compaction records must keep loading: %+v", loaded.Compactions)
	}
	if !loaded.Compactions[0].Timestamp.Equal(time.Date(2026, 1, 1, 0, 0, 6, 0, time.UTC)) {
		t.Fatalf("a legacy compaction without a timestamp must inherit its record timestamp, got %v", loaded.Compactions[0].Timestamp)
	}
	if !loaded.Meta.UpdatedAt.Equal(time.Date(2026, 1, 1, 0, 0, 7, 0, time.UTC)) {
		t.Fatalf("updated_at must follow the latest message: %v", loaded.Meta.UpdatedAt)
	}
	if loaded.Meta.ParentID != "" || loaded.Meta.Agent != "" {
		t.Fatalf("legacy meta without parent_id or agent must load empty fields: %+v", loaded.Meta)
	}
	if loaded.Messages[0].Kind != "" {
		t.Fatalf("legacy messages without kind must load an empty kind: %+v", loaded.Messages[0])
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
	}{recordTypeMessages, []MessageEntry{entry}, now})
	if err != nil {
		t.Fatal(err)
	}
	torn := line[:len(line)*3/4]
	if len(torn) <= 4<<20 {
		t.Fatalf("the fixture must leave more than 4 MiB of torn bytes, got %d", len(torn))
	}
	appendRaw(t, p, string(torn))

	loaded, err := st.LoadSession("dddd4444")
	if err != nil || len(loaded.Messages) != 0 {
		t.Fatalf("an unterminated record must not load: %+v err=%v", loaded, err)
	}

	if err := st.AppendMessages("dddd4444", MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "after the long tear"}}); err != nil {
		t.Fatalf("append after a torn tail longer than the scan window: %v", err)
	}
	loaded, err = st.LoadSession("dddd4444")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Content != "after the long tear" {
		t.Fatalf("records appended after the long tear must load, got %+v", loaded.Messages)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,messages"; got != want {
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

	if err := st.AppendMessages("eeee5555", MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "must not land"}}); err == nil || !strings.Contains(err.Error(), "refusing to append") {
		t.Fatalf("an append onto a single unterminated record must fail explicitly, got %v", err)
	}
	if got := readTranscript(t, p); string(got) != torn {
		t.Fatalf("a rejected append must leave the file untouched, got %q", got)
	}

	loaded, err := st.LoadSession("eeee5555")
	if err != nil || loaded.Meta.ID != "eeee5555" || len(loaded.Messages) != 0 {
		t.Fatalf("a file holding one unterminated record must load as empty: %+v err=%v", loaded, err)
	}
	list, err := st.ListSessions()
	if err != nil || len(list) != 1 || list[0] != loaded.Meta {
		t.Fatalf("the session list must agree with the unreadable transcript: %+v err=%v", list, err)
	}
}

func TestLoadSessionTreatsAnUnterminatedLastRecordAsTorn(t *testing.T) {
	st, p := newSessionStore(t, "ffff6666")
	if err := st.AppendMessages("ffff6666", MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "first"}, Timestamp: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, p, `{"type":"message","message":{"role":"assistant","content":"complete json without a newline"},"ts":"2026-01-01T00:00:02Z"}`)

	loaded, err := st.LoadSession("ffff6666")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Content != "first" {
		t.Fatalf("a complete-JSON line without its terminator is torn and must not load: %+v", loaded.Messages)
	}
	list, err := st.ListSessions()
	if err != nil || len(list) != 1 || list[0] != loaded.Meta {
		t.Fatalf("the session list must skip the unterminated record: %+v err=%v", list, err)
	}

	if err := st.AppendMessages("ffff6666", MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "second"}}); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, p, `{"type":"messages","messages":[{"role":"assistant","content":"also complete, also unterminated"},"ts":"2026-01-01T00:00:03Z"}]`)
	loaded, err = st.LoadSession("ffff6666")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 2 || loaded.Messages[1].Content != "second" {
		t.Fatalf("memory must not run ahead of the disk state: %+v", loaded.Messages)
	}

	if err := st.AppendMessages("ffff6666", MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "third"}}); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.LoadSession("ffff6666")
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
