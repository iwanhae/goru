package record

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func testTS() time.Time {
	return time.Date(2027, 1, 2, 3, 4, 5, 6000000, time.UTC)
}

func TestEncodeDecodeRoundTripForAllRecordKinds(t *testing.T) {
	ts := testTS()
	schema := SchemaVersion
	cases := []struct {
		name   string
		rec    Record
		want   []string
		absent []string
	}{
		{
			name: "meta first line",
			rec: Record{Kind: KindMeta, TS: ts, Meta: &Meta{
				Schema:    &schema,
				ID:        "abcd1234",
				Title:     "starter",
				Workdir:   "/repo",
				Model:     "fast",
				Shell:     "auto",
				Parent:    "parent01",
				Depth:     2,
				Agent:     "coder",
				CreatedAt: ts,
			}},
			want: []string{`"kind":"meta"`, `"schema":4`, `"parent":"parent01"`, `"created_at":"2027-01-02T03:04:05.006Z"`},
		},
		{
			name: "meta later line omits schema",
			rec: Record{Kind: KindMeta, TS: ts, Meta: &Meta{
				ID:        "abcd1234",
				Title:     "",
				Workdir:   "/repo",
				Model:     "fast",
				Shell:     "auto",
				Parent:    "",
				Depth:     0,
				Agent:     "",
				CreatedAt: ts,
			}},
			absent: []string{`"schema"`},
			want:   []string{`"title":""`, `"parent":""`, `"depth":0`, `"agent":""`},
		},
		{
			name: "user",
			rec:  Record{Kind: KindUser, TS: ts, User: &User{Text: "hello"}},
			want: []string{`"kind":"user"`, `"text":"hello"`},
		},
		{
			name: "model with tool calls",
			rec: Record{Kind: KindModel, TS: ts, Model: &Model{
				Text:      "calling",
				Reasoning: "think",
				ToolCalls: []ToolCall{{ID: "c1", Name: "read", Arguments: `{"path":"a"}`}},
				Usage:     Usage{PromptTokens: 10, CompletionTokens: 4, TotalTokens: 14},
			}},
			want: []string{`"tool_calls":[{"id":"c1","name":"read","arguments":"{\"path\":\"a\"}"}]`, `"total_tokens":14`},
		},
		{
			name: "model terminal keeps empty tool_calls array",
			rec: Record{Kind: KindModel, TS: ts, Model: &Model{
				ToolCalls: []ToolCall{},
				Usage:     Usage{},
			}},
			want: []string{`"text":""`, `"reasoning":""`, `"tool_calls":[]`, `"usage":{}`},
		},
		{
			name: "tool",
			rec: Record{Kind: KindTool, TS: ts, Tool: &Tool{
				CallID:     "c1",
				Name:       "read",
				Content:    "data",
				IsError:    true,
				DurationMs: 9,
			}},
			want: []string{`"call_id":"c1"`, `"is_error":true`, `"duration_ms":9`},
		},
		{
			name: "compaction",
			rec: Record{Kind: KindCompaction, TS: ts, Compaction: &CompactionEntry{
				ID:            "cmp_1",
				Trigger:       "auto",
				Summary:       "summary",
				FirstKept:     2,
				TokensBefore:  120,
				ReadFiles:     []string{"a.go"},
				ModifiedFiles: []string{"b.go"},
			}},
			want: []string{`"first_kept":2`, `"tokens_before":120`, `"read_files":["a.go"]`, `"modified_files":["b.go"]`},
		},
		{
			name: "compaction empty file lists",
			rec: Record{Kind: KindCompaction, TS: ts, Compaction: &CompactionEntry{
				ID:            "cmp_2",
				Trigger:       "manual",
				FirstKept:     0,
				ReadFiles:     []string{},
				ModifiedFiles: []string{},
			}},
			want: []string{`"read_files":[]`, `"modified_files":[]`, `"summary":""`},
		},
		{
			name: "system compact request with instructions",
			rec:  Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemCompactRequest, Instructions: "keep tests"}},
			want: []string{`"variant":"compact_request"`, `"instructions":"keep tests"`},
		},
		{
			name:   "system compact request omits empty instructions",
			rec:    Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemCompactRequest}},
			absent: []string{`"instructions"`},
			want:   []string{`"variant":"compact_request"`},
		},
		{
			name: "system subagent result keeps empty fields",
			rec: Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemSubagentResult, Result: &SubagentResult{
				Child:     "child01",
				ResultSeq: 7,
				Agent:     "",
				Title:     "",
				Status:    SubagentStatusCompleted,
				Content:   "",
				Bytes:     0,
			}}},
			want: []string{`"variant":"subagent_result"`, `"child":"child01"`, `"result_seq":7`, `"agent":""`, `"title":""`, `"content":""`, `"bytes":0`},
		},
		{
			name: "system subagent result full payload",
			rec: Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemSubagentResult, Result: &SubagentResult{
				Child:     "child01",
				ResultSeq: 12,
				Agent:     "reviewer",
				Title:     "Audit",
				Status:    SubagentStatusFailed,
				Content:   "boom",
				Bytes:     1024,
			}}},
			want: []string{`"status":"failed"`, `"bytes":1024`},
		},
		{
			name: "system error message",
			rec:  Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemError, Message: "failed"}},
			want: []string{`"variant":"error"`, `"message":"failed"`},
		},
		{
			name: "system interrupted message",
			rec:  Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemInterrupted, Message: "restart"}},
			want: []string{`"variant":"interrupted"`},
		},
		{
			name: "system canceled message",
			rec:  Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemCanceled, Message: "stopped"}},
			want: []string{`"variant":"canceled"`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := Encode(tc.rec)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			for _, want := range tc.want {
				if !bytes.Contains(encoded, []byte(want)) {
					t.Fatalf("encoded %s missing %s", encoded, want)
				}
			}
			for _, absent := range tc.absent {
				if bytes.Contains(encoded, []byte(absent)) {
					t.Fatalf("encoded %s unexpectedly contains %s", encoded, absent)
				}
			}
			decoded, err := Decode(encoded)
			if err != nil {
				t.Fatalf("Decode(%s): %v", encoded, err)
			}
			if !reflect.DeepEqual(decoded, tc.rec) {
				t.Fatalf("round trip mismatch:\n got %#v\nwant %#v", decoded, tc.rec)
			}
			viaJSON, err := json.Marshal(tc.rec)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if !bytes.Equal(viaJSON, encoded) {
				t.Fatalf("json.Marshal output %s differs from Encode %s", viaJSON, encoded)
			}
		})
	}
}

func TestDecodeRejectsMalformedRecords(t *testing.T) {
	const ts = "2027-01-02T03:04:05Z"
	validMeta := `{"kind":"meta","ts":"` + ts + `","schema":4,"id":"abcd1234","title":"t","workdir":"/w","model":"m","shell":"auto","parent":"","depth":0,"agent":"","created_at":"` + ts + `"}`
	validSubagent := `{"kind":"system","ts":"` + ts + `","variant":"subagent_result","child":"child01","result_seq":3,"agent":"a","title":"t","status":"completed","content":"c","bytes":1}`
	cases := []struct {
		name string
		line string
		want string
	}{
		{name: "blank", line: "   ", want: "empty record"},
		{name: "null", line: "null", want: "record must be a JSON object"},
		{name: "array", line: "[]", want: "decode record"},
		{name: "missing kind", line: `{"ts":"` + ts + `"}`, want: `missing required field "kind"`},
		{name: "unknown kind", line: `{"kind":"message","ts":"` + ts + `"}`, want: `unknown record kind "message"`},
		{name: "unknown field", line: `{"kind":"user","ts":"` + ts + `","text":"hi","extra":1}`, want: `unknown field "extra"`},
		{name: "trailing object", line: `{"kind":"user","ts":"` + ts + `","text":"a"}{"kind":"user","ts":"` + ts + `","text":"b"}`, want: "trailing data"},
		{name: "trailing garbage", line: `{"kind":"user","ts":"` + ts + `","text":"a"} x`, want: "trailing data"},
		{name: "missing text", line: `{"kind":"user","ts":"` + ts + `"}`, want: `missing required field "text"`},
		{name: "null text", line: `{"kind":"user","ts":"` + ts + `","text":null}`, want: `field "text" must not be null`},
		{name: "wrong text type", line: `{"kind":"user","ts":"` + ts + `","text":5}`, want: `text`},
		{name: "missing ts", line: `{"kind":"user","text":"hi"}`, want: `missing required field "ts"`},
		{name: "zero ts", line: `{"kind":"user","ts":"0001-01-01T00:00:00Z","text":"hi"}`, want: "record ts is required"},
		{name: "meta missing required field", line: `{"kind":"meta","ts":"` + ts + `","schema":4,"id":"abcd1234","title":"t","workdir":"/w","model":"m","shell":"auto","parent":"","depth":0,"agent":""}`, want: `missing required field "created_at"`},
		{name: "meta schema mismatch", line: strings.Replace(validMeta, `"schema":4`, `"schema":3`, 1), want: "unsupported schema 3 (want 4)"},
		{name: "meta null schema", line: strings.Replace(validMeta, `"schema":4`, `"schema":null`, 1), want: `field "schema" must not be null`},
		{name: "model missing usage", line: `{"kind":"model","ts":"` + ts + `","text":"a","reasoning":"","tool_calls":[]}`, want: `missing required field "usage"`},
		{name: "model null tool_calls", line: `{"kind":"model","ts":"` + ts + `","text":"a","reasoning":"","tool_calls":null,"usage":{}}`, want: `field "tool_calls" must not be null`},
		{name: "model tool call unknown field", line: `{"kind":"model","ts":"` + ts + `","text":"a","reasoning":"","tool_calls":[{"id":"c1","name":"read","arguments":"{}","extra":1}],"usage":{}}`, want: `unknown field "extra"`},
		{name: "model tool call missing arguments", line: `{"kind":"model","ts":"` + ts + `","text":"a","reasoning":"","tool_calls":[{"id":"c1","name":"read"}],"usage":{}}`, want: `missing required field "arguments"`},
		{name: "model usage unknown field", line: `{"kind":"model","ts":"` + ts + `","text":"a","reasoning":"","tool_calls":[],"usage":{"extra":1}}`, want: `field "usage": unknown field "extra"`},
		{name: "model negative usage", line: `{"kind":"model","ts":"` + ts + `","text":"a","reasoning":"","tool_calls":[],"usage":{"total_tokens":-1}}`, want: "usage token counts must be >= 0"},
		{name: "model duplicate call ids", line: `{"kind":"model","ts":"` + ts + `","text":"a","reasoning":"","tool_calls":[{"id":"c1","name":"read","arguments":"{}"},{"id":"c1","name":"shell","arguments":"{}"}],"usage":{}}`, want: "duplicated"},
		{name: "tool missing is_error", line: `{"kind":"tool","ts":"` + ts + `","call_id":"c1","name":"read","content":"x","duration_ms":0}`, want: `missing required field "is_error"`},
		{name: "tool negative duration", line: `{"kind":"tool","ts":"` + ts + `","call_id":"c1","name":"read","content":"x","is_error":false,"duration_ms":-1}`, want: "duration_ms must be >= 0"},
		{name: "tool missing call_id value", line: `{"kind":"tool","ts":"` + ts + `","call_id":"","name":"read","content":"x","is_error":false,"duration_ms":0}`, want: "tool call_id is required"},
		{name: "compaction missing first_kept", line: `{"kind":"compaction","ts":"` + ts + `","id":"cmp","trigger":"auto","summary":"s","tokens_before":1,"read_files":[],"modified_files":[]}`, want: `missing required field "first_kept"`},
		{name: "compaction negative first_kept", line: `{"kind":"compaction","ts":"` + ts + `","id":"cmp","trigger":"auto","summary":"s","first_kept":-1,"tokens_before":1,"read_files":[],"modified_files":[]}`, want: "first_kept must be >= 0"},
		{name: "system missing variant", line: `{"kind":"system","ts":"` + ts + `"}`, want: `missing required field "variant"`},
		{name: "system unknown variant", line: `{"kind":"system","ts":"` + ts + `","variant":"mystery"}`, want: `unknown system variant "mystery"`},
		{name: "subagent missing result_seq", line: strings.Replace(validSubagent, `"result_seq":3,`, ``, 1), want: `missing required field "result_seq"`},
		{name: "subagent zero result_seq", line: strings.Replace(validSubagent, `"result_seq":3`, `"result_seq":0`, 1), want: "result_seq must be positive"},
		{name: "subagent invalid status", line: strings.Replace(validSubagent, `"status":"completed"`, `"status":"queued"`, 1), want: `invalid subagent_result status "queued"`},
		{name: "subagent missing child", line: strings.Replace(validSubagent, `"child":"child01",`, ``, 1), want: `missing required field "child"`},
		{name: "error missing message", line: `{"kind":"system","ts":"` + ts + `","variant":"error"}`, want: `missing required field "message"`},
		{name: "error with subagent field", line: `{"kind":"system","ts":"` + ts + `","variant":"error","message":"m","child":"c"}`, want: `unknown field "child"`},
		{name: "compact request with message", line: `{"kind":"system","ts":"` + ts + `","variant":"compact_request","message":"m"}`, want: `unknown field "message"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Decode([]byte(tc.line)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Decode(%s) error = %v, want containing %q", tc.line, err, tc.want)
			}
		})
	}
}

func TestValidateRejectsAmbiguousRecords(t *testing.T) {
	ts := testTS()
	cases := []struct {
		name string
		rec  Record
		want string
	}{
		{
			name: "zero timestamp",
			rec:  Record{Kind: KindUser, User: &User{Text: "hi"}},
			want: "record ts is required",
		},
		{
			name: "unknown kind",
			rec:  Record{Kind: Kind("turn"), TS: ts, User: &User{Text: "hi"}},
			want: `unknown record kind "turn"`,
		},
		{
			name: "missing payload",
			rec:  Record{Kind: KindUser, TS: ts},
			want: "exactly one payload",
		},
		{
			name: "two payloads",
			rec:  Record{Kind: KindUser, TS: ts, User: &User{Text: "hi"}, Model: &Model{}},
			want: "exactly one payload",
		},
		{
			name: "meta negative depth",
			rec:  Record{Kind: KindMeta, TS: ts, Meta: &Meta{ID: "abcd1234", CreatedAt: ts, Depth: -1}},
			want: "depth must be >= 0",
		},
		{
			name: "compact request with result",
			rec:  Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemCompactRequest, Result: &SubagentResult{Child: "c", ResultSeq: 1, Status: SubagentStatusCompleted}}},
			want: "must not have a subagent result",
		},
		{
			name: "error with message and result",
			rec:  Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemError, Result: &SubagentResult{Child: "c", ResultSeq: 1, Status: SubagentStatusCompleted}}},
			want: "must not have a subagent result",
		},
		{
			name: "compact request with message",
			rec:  Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemCompactRequest, Message: "x"}},
			want: "must not have a message",
		},
		{
			name: "subagent result negative bytes",
			rec:  Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemSubagentResult, Result: &SubagentResult{Child: "c", ResultSeq: 1, Status: SubagentStatusCompleted, Bytes: -1}}},
			want: "bytes must be >= 0",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.rec.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want containing %q", err, tc.want)
			}
		})
	}
}
