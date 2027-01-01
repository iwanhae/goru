package record

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const SchemaVersion = 4

type Kind string

const (
	KindMeta       Kind = "meta"
	KindUser       Kind = "user"
	KindModel      Kind = "model"
	KindTool       Kind = "tool"
	KindCompaction Kind = "compaction"
	KindSystem     Kind = "system"
)

type SystemVariant string

const (
	SystemCompactRequest SystemVariant = "compact_request"
	SystemSubagentResult SystemVariant = "subagent_result"
	SystemError          SystemVariant = "error"
	SystemInterrupted    SystemVariant = "interrupted"
	SystemCanceled       SystemVariant = "canceled"
)

type SubagentResultStatus string

const (
	SubagentStatusCompleted   SubagentResultStatus = "completed"
	SubagentStatusFailed      SubagentResultStatus = "failed"
	SubagentStatusCanceled    SubagentResultStatus = "canceled"
	SubagentStatusInterrupted SubagentResultStatus = "interrupted"
)

func (s SubagentResultStatus) IsError() bool {
	return s == SubagentStatusFailed || s == SubagentStatusInterrupted
}

type SubagentResult struct {
	Child     string               `json:"child"`
	ResultSeq int                  `json:"result_seq"`
	Agent     string               `json:"agent"`
	Title     string               `json:"title"`
	Status    SubagentResultStatus `json:"status"`
	Content   string               `json:"content"`
	Bytes     int                  `json:"bytes"`
}

func (r SubagentResult) IsError() bool {
	return r.Status.IsError()
}

func (r SubagentResult) validate() error {
	if r.Child == "" {
		return errors.New("subagent_result child is required")
	}
	if r.ResultSeq <= 0 {
		return errors.New("subagent_result result_seq must be positive")
	}
	switch r.Status {
	case SubagentStatusCompleted, SubagentStatusFailed, SubagentStatusCanceled, SubagentStatusInterrupted:
	default:
		return fmt.Errorf("invalid subagent_result status %q", string(r.Status))
	}
	if r.Bytes < 0 {
		return errors.New("subagent_result bytes must be >= 0")
	}
	return nil
}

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

type Meta struct {
	Schema    *int      `json:"schema,omitempty"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Workdir   string    `json:"workdir"`
	Model     string    `json:"model"`
	Shell     string    `json:"shell"`
	Parent    string    `json:"parent"`
	Depth     int       `json:"depth"`
	Agent     string    `json:"agent"`
	CreatedAt time.Time `json:"created_at"`
}

func (m Meta) validate() error {
	if m.ID == "" {
		return errors.New("meta id is required")
	}
	if m.Schema != nil && *m.Schema != SchemaVersion {
		return fmt.Errorf("unsupported schema %d (want %d)", *m.Schema, SchemaVersion)
	}
	if m.CreatedAt.IsZero() {
		return errors.New("meta created_at is required")
	}
	if m.Depth < 0 {
		return errors.New("meta depth must be >= 0")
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
	Result       *SubagentResult
}

func (s System) validate() error {
	switch s.Variant {
	case SystemCompactRequest:
		if s.Result != nil {
			return errors.New("compact_request system record must not have a subagent result")
		}
		if s.Message != "" {
			return errors.New("compact_request system record must not have a message")
		}
		return nil
	case SystemSubagentResult:
		if s.Result == nil {
			return errors.New("subagent_result system record requires a result")
		}
		if s.Instructions != "" {
			return errors.New("subagent_result system record must not have instructions")
		}
		if s.Message != "" {
			return errors.New("subagent_result system record must not have a message")
		}
		return s.Result.validate()
	case SystemError, SystemInterrupted, SystemCanceled:
		if s.Result != nil {
			return errors.New("message system record must not have a subagent result")
		}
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
	Meta       *Meta
	User       *User
	Model      *Model
	Tool       *Tool
	Compaction *CompactionEntry
	System     *System
}

func (r Record) payloadCount() int {
	count := 0
	if r.Meta != nil {
		count++
	}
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
	case KindMeta:
		if r.Meta == nil || r.payloadCount() != 1 {
			return errors.New("record must have exactly one payload matching its kind")
		}
		return r.Meta.validate()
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
