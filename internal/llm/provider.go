package llm

import "context"

// Role represents the sender role of a chat message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ToolCall represents a tool invocation requested by the model.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // raw JSON string
}

// Message represents a single message in a conversation.
type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content,omitempty"`
	Reasoning  string     `json:"reasoning,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolName   string     `json:"tool_name,omitempty"`
}

// StreamDelta represents an incremental chunk received during a streaming chat call.
type StreamDelta struct {
	Content   string
	Reasoning string
}

// ToolSpec describes a callable tool passed to an LLM provider.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"` // JSON Schema object
}

// ChatRequest is a provider-agnostic chat completion request.
type ChatRequest struct {
	Model    string
	Messages []Message
	Tools    []ToolSpec
}

// Usage captures token usage reported by an LLM provider.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens,omitempty"`
}

// EffectiveTotal returns TotalTokens when positive, otherwise PromptTokens + CompletionTokens.
func (u Usage) EffectiveTotal() int {
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.PromptTokens + u.CompletionTokens
}

// ChatResponse is a provider-agnostic chat completion response.
type ChatResponse struct {
	Message Message
	Usage   Usage
}

// Provider defines the interface implemented by LLM backends.
type Provider interface {
	Chat(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (ChatResponse, error)
}

// ModelLister is optionally implemented by providers that expose model discovery.
type ModelLister interface {
	ListModels(ctx context.Context) ([]string, error)
}
