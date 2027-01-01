package record

import (
	"strings"
	"testing"
	"time"
)

func seqTS(offset int) time.Time {
	return time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC).Add(time.Duration(offset) * time.Second)
}

func seqModel(ts time.Time, calls ...ToolCall) Record {
	if calls == nil {
		calls = []ToolCall{}
	}
	return Record{Kind: KindModel, TS: ts, Model: &Model{ToolCalls: calls, Usage: Usage{}}}
}

func seqTool(ts time.Time, callID, name string) Record {
	return Record{Kind: KindTool, TS: ts, Tool: &Tool{CallID: callID, Name: name, Content: "ok"}}
}

func seqUser(ts time.Time, text string) Record {
	return Record{Kind: KindUser, TS: ts, User: &User{Text: text}}
}

func seqMeta(ts time.Time) Record {
	return Record{Kind: KindMeta, TS: ts, Meta: &Meta{ID: "abcd1234", Title: "t", Shell: "auto", CreatedAt: ts}}
}

func seqSystemError(ts time.Time) Record {
	return Record{Kind: KindSystem, TS: ts, System: &System{Variant: SystemError, Message: "boom"}}
}

func seqCompaction(ts time.Time) Record {
	return Record{Kind: KindCompaction, TS: ts, Compaction: &CompactionEntry{ID: "cmp1", Trigger: "manual", Summary: "s", ReadFiles: []string{}, ModifiedFiles: []string{}}}
}

func TestSequenceValidatorRejectsInvalidToolSequences(t *testing.T) {
	cases := []struct {
		name  string
		steps []Record
		want  string
	}{
		{
			name:  "orphan tool",
			steps: []Record{seqTool(seqTS(0), "c1", "read")},
			want:  "no pending tool call",
		},
		{
			name: "duplicate answered tool",
			steps: []Record{
				seqModel(seqTS(0), ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				seqTool(seqTS(1), "c1", "read"),
				seqTool(seqTS(2), "c1", "read"),
			},
			want: "no pending tool call",
		},
		{
			name: "model while pending",
			steps: []Record{
				seqModel(seqTS(0), ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				seqModel(seqTS(1)),
			},
			want: "not allowed while 1 tool call(s) are pending",
		},
		{
			name: "user while pending",
			steps: []Record{
				seqModel(seqTS(0), ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				seqUser(seqTS(1), "hello"),
			},
			want: "not allowed while 1 tool call(s) are pending",
		},
		{
			name: "system while pending",
			steps: []Record{
				seqModel(seqTS(0), ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				seqSystemError(seqTS(1)),
			},
			want: "not allowed while 1 tool call(s) are pending",
		},
		{
			name: "compaction while pending",
			steps: []Record{
				seqModel(seqTS(0), ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				seqCompaction(seqTS(1)),
			},
			want: "not allowed while 1 tool call(s) are pending",
		},
		{
			name: "unknown pending call id",
			steps: []Record{
				seqModel(seqTS(0), ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				seqTool(seqTS(1), "c2", "read"),
			},
			want: "does not match a pending tool call",
		},
		{
			name: "tool name mismatch",
			steps: []Record{
				seqModel(seqTS(0), ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
				seqTool(seqTS(1), "c1", "shell"),
			},
			want: `has name "shell", want "read"`,
		},
		{
			name: "duplicate call ids in model batch",
			steps: []Record{
				seqModel(seqTS(0),
					ToolCall{ID: "c1", Name: "read", Arguments: "{}"},
					ToolCall{ID: "c1", Name: "shell", Arguments: "{}"},
				),
			},
			want: "duplicated",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := NewSequenceValidator()
			var err error
			for _, step := range tc.steps {
				if err = v.Apply(step); err != nil {
					break
				}
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Apply sequence error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestSequenceValidatorAcceptsPendingBatchAndInterspersedMeta(t *testing.T) {
	var v SequenceValidator
	steps := []Record{
		seqModel(seqTS(0),
			ToolCall{ID: "c1", Name: "read", Arguments: "{}"},
			ToolCall{ID: "c2", Name: "shell", Arguments: "{}"},
		),
		seqMeta(seqTS(1)),
		seqTool(seqTS(2), "c2", "shell"),
		seqMeta(seqTS(3)),
		seqTool(seqTS(4), "c1", "read"),
		seqModel(seqTS(5)),
		seqUser(seqTS(6), "next"),
		seqModel(seqTS(7), ToolCall{ID: "c1", Name: "read", Arguments: "{}"}),
		seqTool(seqTS(8), "c1", "read"),
	}
	for i, step := range steps {
		if err := v.Apply(step); err != nil {
			t.Fatalf("step %d (%q) rejected: %v", i, step.Kind, err)
		}
	}
}
