package agent

import (
	"goru/internal/llm"
	"goru/internal/record"
)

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

func applyRedactor(redact func(string) string, text string) string {
	if redact == nil || text == "" {
		return text
	}
	return redact(text)
}

func redactErrorWith(redact func(string) string, err error) error {
	if err == nil || redact == nil {
		return err
	}
	msg := redact(err.Error())
	if msg == err.Error() {
		return err
	}
	return &redactedHookError{err: err, msg: msg}
}

func redactMessage(redact func(string) string, msg llm.Message) llm.Message {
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

func redactRecord(redact func(string) string, rec record.Record) record.Record {
	if redact == nil {
		return rec
	}
	out := rec
	switch rec.Kind {
	case record.KindMeta:
		if rec.Meta != nil {
			meta := *rec.Meta
			meta.Title = applyRedactor(redact, meta.Title)
			out.Meta = &meta
		}
	case record.KindUser:
		if rec.User != nil {
			user := *rec.User
			user.Text = applyRedactor(redact, user.Text)
			out.User = &user
		}
	case record.KindModel:
		if rec.Model != nil {
			model := *rec.Model
			model.Text = applyRedactor(redact, model.Text)
			model.Reasoning = applyRedactor(redact, model.Reasoning)
			if len(rec.Model.ToolCalls) > 0 {
				calls := make([]record.ToolCall, len(rec.Model.ToolCalls))
				for i, call := range rec.Model.ToolCalls {
					calls[i] = record.ToolCall{
						ID:        call.ID,
						Name:      call.Name,
						Arguments: applyRedactor(redact, call.Arguments),
					}
				}
				model.ToolCalls = calls
			}
			out.Model = &model
		}
	case record.KindTool:
		if rec.Tool != nil {
			tool := *rec.Tool
			tool.Content = applyRedactor(redact, tool.Content)
			out.Tool = &tool
		}
	case record.KindCompaction:
		if rec.Compaction != nil {
			compaction := *rec.Compaction
			compaction.Summary = applyRedactor(redact, compaction.Summary)
			out.Compaction = &compaction
		}
	case record.KindSystem:
		if rec.System != nil {
			system := *rec.System
			system.Instructions = applyRedactor(redact, system.Instructions)
			system.Message = applyRedactor(redact, system.Message)
			if rec.System.Result != nil {
				result := *rec.System.Result
				result.Title = applyRedactor(redact, result.Title)
				result.Content = applyRedactor(redact, result.Content)
				system.Result = &result
			}
			out.System = &system
		}
	}
	return out
}

func redactRecords(redact func(string) string, records []record.Record) []record.Record {
	if redact == nil {
		return records
	}
	out := make([]record.Record, len(records))
	for i, rec := range records {
		out[i] = redactRecord(redact, rec)
	}
	return out
}

func redactCompaction(redact func(string) string, res CompactionResult) CompactionResult {
	if redact == nil {
		return res
	}
	out := res
	out.Summary = applyRedactor(redact, res.Summary)
	return out
}
