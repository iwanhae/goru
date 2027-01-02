package record

import (
	"testing"
	"time"
)

func TestEncodeDecodeRoundTripAndStrictValidation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	cases := []Record{
		{Kind: KindUser, TS: now, User: &User{Text: "hello"}},
		{Kind: KindModel, TS: now, Model: &Model{Text: "hi", ToolCalls: []ToolCall{{ID: "c1", Name: "read", Arguments: `{"path":"a.go"}`}}, Usage: Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}}},
		{Kind: KindTool, TS: now, Tool: &Tool{CallID: "c1", Name: "read", Content: "ok", DurationMs: 4}},
		{Kind: KindCompaction, TS: now, Compaction: &CompactionEntry{ID: "cmp_1", Trigger: "manual", Summary: "sum", FirstKept: 2, TokensBefore: 100, ReadFiles: []string{"a.go"}, ModifiedFiles: []string{}}},
		{Kind: KindSystem, TS: now, System: &System{Variant: SystemNote, Message: "task completed"}},
		{Kind: KindSystem, TS: now, System: &System{Variant: SystemCompactRequest, Instructions: "keep errors"}},
	}

	for _, rec := range cases {
		raw, err := Encode(rec)
		if err != nil {
			t.Fatalf("Encode(%s): %v", rec.Kind, err)
		}
		got, err := Decode(raw)
		if err != nil {
			t.Fatalf("Decode(%s): %v", rec.Kind, err)
		}
		if got.Kind != rec.Kind {
			t.Fatalf("kind = %q, want %q", got.Kind, rec.Kind)
		}
	}

	if _, err := Decode([]byte(`{"kind":"meta","ts":"2026-01-01T00:00:00Z"}`)); err == nil {
		t.Fatalf("expected legacy meta record kind to fail")
	}
	if _, err := Decode([]byte(`{"kind":"user","ts":"2026-01-01T00:00:00Z","text":"hi","extra":1}`)); err == nil {
		t.Fatalf("expected unknown field to fail")
	}
}

func TestSequenceValidatorRejectsUnansweredToolCalls(t *testing.T) {
	now := time.Now().UTC()
	v := NewSequenceValidator()
	if err := v.Apply(Record{
		Kind:  KindModel,
		TS:    now,
		Model: &Model{ToolCalls: []ToolCall{{ID: "c1", Name: "read", Arguments: "{}"}}},
	}); err != nil {
		t.Fatalf("apply model: %v", err)
	}
	if err := v.Apply(Record{Kind: KindUser, TS: now, User: &User{Text: "interrupt"}}); err == nil {
		t.Fatalf("expected user record while tool call is pending to fail")
	}
	if err := v.Apply(Record{Kind: KindTool, TS: now, Tool: &Tool{CallID: "c1", Name: "read", Content: "ok"}}); err != nil {
		t.Fatalf("apply matching tool: %v", err)
	}
	if err := v.Apply(Record{Kind: KindUser, TS: now, User: &User{Text: "next"}}); err != nil {
		t.Fatalf("apply user after tool closed: %v", err)
	}
}
