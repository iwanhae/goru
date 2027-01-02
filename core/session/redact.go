package session

import (
	"slices"
	"unicode/utf8"

	"goru/core/llm"
	"goru/core/record"
)

type redactedError struct {
	err error
	msg string
}

func (e *redactedError) Error() string {
	return e.msg
}

func (e *redactedError) Unwrap() error {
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
	sanitized := redact(err.Error())
	if sanitized == err.Error() {
		return err
	}
	return &redactedError{err: err, msg: sanitized}
}

func redactMessage(redact func(string) string, msg llm.Message) llm.Message {
	if redact == nil {
		return msg
	}
	out := msg
	out.Content = redact(out.Content)
	out.Reasoning = redact(out.Reasoning)
	if len(out.ToolCalls) > 0 {
		out.ToolCalls = slices.Clone(out.ToolCalls)
		for i := range out.ToolCalls {
			out.ToolCalls[i].Arguments = redact(out.ToolCalls[i].Arguments)
		}
	}
	return out
}

func redactCompaction(redact func(string) string, c record.CompactionEntry) record.CompactionEntry {
	if redact == nil {
		return c
	}
	out := c
	out.Summary = redact(out.Summary)
	if len(out.ReadFiles) > 0 {
		out.ReadFiles = slices.Clone(out.ReadFiles)
		for i := range out.ReadFiles {
			out.ReadFiles[i] = redact(out.ReadFiles[i])
		}
	}
	if len(out.ModifiedFiles) > 0 {
		out.ModifiedFiles = slices.Clone(out.ModifiedFiles)
		for i := range out.ModifiedFiles {
			out.ModifiedFiles[i] = redact(out.ModifiedFiles[i])
		}
	}
	return out
}

func redactRecord(redact func(string) string, rec record.Record) record.Record {
	if redact == nil {
		return rec
	}
	out := rec
	switch rec.Kind {
	case record.KindUser:
		if rec.User != nil {
			u := *rec.User
			u.Text = redact(u.Text)
			out.User = &u
		}
	case record.KindModel:
		if rec.Model != nil {
			m := *rec.Model
			m.Text = redact(m.Text)
			m.Reasoning = redact(m.Reasoning)
			if len(m.ToolCalls) > 0 {
				m.ToolCalls = slices.Clone(m.ToolCalls)
				for i := range m.ToolCalls {
					m.ToolCalls[i].Arguments = redact(m.ToolCalls[i].Arguments)
				}
			}
			out.Model = &m
		}
	case record.KindTool:
		if rec.Tool != nil {
			t := *rec.Tool
			t.Content = redact(t.Content)
			out.Tool = &t
		}
	case record.KindCompaction:
		if rec.Compaction != nil {
			c := redactCompaction(redact, *rec.Compaction)
			out.Compaction = &c
		}
	case record.KindSystem:
		if rec.System != nil {
			s := *rec.System
			s.Instructions = redact(s.Instructions)
			s.Message = redact(s.Message)
			out.System = &s
		}
	}
	return out
}

func trimHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func trimTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
