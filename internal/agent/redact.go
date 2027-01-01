package agent

import (
	"goru/internal/llm"
)

type TextRedactor func(string) string

type redactedHookError struct {
	err error
	msg string
}

func (e *redactedHookError) Error() string {
	return e.msg
}

func (e *redactedHookError) Unwrap() error {
	return e.err
}

func applyRedactor(redact TextRedactor, text string) string {
	if redact == nil || text == "" {
		return text
	}
	return redact(text)
}

func redactErrorWith(redact TextRedactor, err error) error {
	if err == nil || redact == nil {
		return err
	}
	msg := redact(err.Error())
	if msg == err.Error() {
		return err
	}
	return &redactedHookError{err: err, msg: msg}
}

func redactMessage(redact TextRedactor, msg llm.Message) llm.Message {
	if redact == nil {
		return msg
	}
	out := msg
	out.Content = applyRedactor(redact, msg.Content)
	out.Reasoning = applyRedactor(redact, msg.Reasoning)
	if len(msg.ToolCalls) > 0 {
		calls := make([]llm.ToolCall, len(msg.ToolCalls))
		for i, call := range msg.ToolCalls {
			outCall := call
			outCall.Arguments = applyRedactor(redact, call.Arguments)
			calls[i] = outCall
		}
		out.ToolCalls = calls
	}
	return out
}

func redactHistoryEntries(redact TextRedactor, entries []HistoryEntry) []HistoryEntry {
	if redact == nil {
		return entries
	}
	out := make([]HistoryEntry, len(entries))
	for i, entry := range entries {
		out[i] = HistoryEntry{Message: redactMessage(redact, entry.Message)}
		if entry.SubagentResult != nil {
			result := *entry.SubagentResult
			result.Title = applyRedactor(redact, result.Title)
			result.Content = applyRedactor(redact, result.Content)
			out[i].SubagentResult = &result
		}
	}
	return out
}

func redactCompaction(redact TextRedactor, res CompactionResult) CompactionResult {
	if redact == nil {
		return res
	}
	out := res
	out.Summary = applyRedactor(redact, res.Summary)
	return out
}
