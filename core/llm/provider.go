package llm

import (
	"context"
	"time"
)

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Message struct {
	Role       Role       `json:"role,omitempty"`
	Content    string     `json:"content,omitempty"`
	Reasoning  string     `json:"reasoning,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolName   string     `json:"tool_name,omitempty"`
}

type StreamDelta struct {
	Content   string
	Reasoning string
}

type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ChatRequest struct {
	Model     string
	Messages  []Message
	Tools     []ToolSpec
	SessionID string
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

type ChatResponse struct {
	Message Message
	Usage   Usage
}

type Provider interface {
	Chat(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (ChatResponse, error)
}

type ModelInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
}

type ModelLister interface {
	ListModels(ctx context.Context) ([]ModelInfo, error)
}

type QuotaWindow struct {
	Key      string     `json:"key"`
	Label    string     `json:"label"`
	UsedPct  int        `json:"used_pct"`
	Limited  bool       `json:"limited,omitempty"`
	ResetsAt *time.Time `json:"resets_at,omitempty"`
}

type Quota struct {
	Windows []QuotaWindow
}

const (
	QuotaErrorUnauthorized    = "unauthorized"
	QuotaErrorUnavailable     = "unavailable"
	QuotaErrorInvalidResponse = "invalid_response"
)

type QuotaError struct {
	Code    string
	Message string
}

func (e *QuotaError) Error() string {
	return e.Message
}

type QuotaReporter interface {
	Quota(ctx context.Context) (Quota, error)
}
