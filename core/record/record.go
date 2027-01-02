package record

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const SchemaVersion = 5

type Kind string

const (
	KindUser       Kind = "user"
	KindModel      Kind = "model"
	KindTool       Kind = "tool"
	KindCompaction Kind = "compaction"
	KindSystem     Kind = "system"
)

type SystemVariant string

const (
	SystemCompactRequest SystemVariant = "compact_request"
	SystemNote           SystemVariant = "note"
	SystemError          SystemVariant = "error"
	SystemInterrupted    SystemVariant = "interrupted"
	SystemCanceled       SystemVariant = "canceled"
)

type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens,omitempty"`
}

func (u Usage) EffectiveTotal() int {
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.PromptTokens + u.CompletionTokens
}

func (u Usage) validate() error {
	if u.PromptTokens < 0 || u.CompletionTokens < 0 || u.TotalTokens < 0 {
		return errors.New("usage token counts must be >= 0")
	}
	return nil
}

type User struct {
	Text string `json:"text"`
}

type Model struct {
	Text      string     `json:"text"`
	Reasoning string     `json:"reasoning"`
	ToolCalls []ToolCall `json:"tool_calls"`
	Usage     Usage      `json:"usage"`
}

func (m Model) validate() error {
	seen := make(map[string]struct{}, len(m.ToolCalls))
	for i, call := range m.ToolCalls {
		if call.ID == "" {
			return fmt.Errorf("tool_calls[%d].id is required", i)
		}
		if call.Name == "" {
			return fmt.Errorf("tool_calls[%d].name is required", i)
		}
		if _, duplicate := seen[call.ID]; duplicate {
			return fmt.Errorf("tool_calls[%d].id %q is duplicated", i, call.ID)
		}
		seen[call.ID] = struct{}{}
	}
	return m.Usage.validate()
}

type Tool struct {
	CallID     string `json:"call_id"`
	Name       string `json:"name"`
	Content    string `json:"content"`
	IsError    bool   `json:"is_error"`
	DurationMs int64  `json:"duration_ms"`
}

func (t Tool) validate() error {
	if t.CallID == "" {
		return errors.New("tool call_id is required")
	}
	if t.Name == "" {
		return errors.New("tool name is required")
	}
	if t.DurationMs < 0 {
		return errors.New("tool duration_ms must be >= 0")
	}
	return nil
}

type CompactionEntry struct {
	ID            string   `json:"id"`
	Trigger       string   `json:"trigger"`
	Summary       string   `json:"summary"`
	FirstKept     int      `json:"first_kept"`
	TokensBefore  int      `json:"tokens_before"`
	ReadFiles     []string `json:"read_files"`
	ModifiedFiles []string `json:"modified_files"`
}

func (c CompactionEntry) validate() error {
	if c.ID == "" {
		return errors.New("compaction id is required")
	}
	if c.Trigger == "" {
		return errors.New("compaction trigger is required")
	}
	if c.FirstKept < 0 {
		return errors.New("compaction first_kept must be >= 0")
	}
	if c.TokensBefore < 0 {
		return errors.New("compaction tokens_before must be >= 0")
	}
	return nil
}

type System struct {
	Variant      SystemVariant
	Instructions string
	Message      string
}

func (s System) validate() error {
	switch s.Variant {
	case SystemCompactRequest:
		if s.Message != "" {
			return errors.New("compact_request system record must not have a message")
		}
		return nil
	case SystemNote, SystemError, SystemInterrupted, SystemCanceled:
		if s.Instructions != "" {
			return errors.New("message system record must not have instructions")
		}
		return nil
	default:
		return fmt.Errorf("unknown system variant %q", string(s.Variant))
	}
}

type Record struct {
	Kind       Kind
	TS         time.Time
	User       *User
	Model      *Model
	Tool       *Tool
	Compaction *CompactionEntry
	System     *System
}

func (r Record) payloadCount() int {
	count := 0
	if r.User != nil {
		count++
	}
	if r.Model != nil {
		count++
	}
	if r.Tool != nil {
		count++
	}
	if r.Compaction != nil {
		count++
	}
	if r.System != nil {
		count++
	}
	return count
}

func (r Record) Validate() error {
	if r.TS.IsZero() {
		return errors.New("record ts is required")
	}
	switch r.Kind {
	case KindUser:
		if r.User == nil || r.payloadCount() != 1 {
			return errors.New("record must have exactly one payload matching its kind")
		}
		return nil
	case KindModel:
		if r.Model == nil || r.payloadCount() != 1 {
			return errors.New("record must have exactly one payload matching its kind")
		}
		return r.Model.validate()
	case KindTool:
		if r.Tool == nil || r.payloadCount() != 1 {
			return errors.New("record must have exactly one payload matching its kind")
		}
		return r.Tool.validate()
	case KindCompaction:
		if r.Compaction == nil || r.payloadCount() != 1 {
			return errors.New("record must have exactly one payload matching its kind")
		}
		return r.Compaction.validate()
	case KindSystem:
		if r.System == nil || r.payloadCount() != 1 {
			return errors.New("record must have exactly one payload matching its kind")
		}
		return r.System.validate()
	default:
		return fmt.Errorf("unknown record kind %q", string(r.Kind))
	}
}

const CancelledToolResult = "[cancelled before it ran]"

func NotRunToolContent(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "[not run]"
	}
	return "[not run: " + reason + "]"
}

func ClosedToolContent(cancelled bool, reason string) string {
	if cancelled {
		return CancelledToolResult
	}
	return NotRunToolContent(reason)
}

func UnansweredToolContent(err error) string {
	return ClosedToolContent(errors.Is(err, context.Canceled), err.Error())
}
