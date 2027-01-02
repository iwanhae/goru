package session

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"goru/core/llm"
	"goru/core/record"
	"goru/core/tool"
)

const (
	StatusIdle    = "idle"
	StatusRunning = "running"

	RunKindChat    = "chat"
	RunKindCompact = "compact"

	InputStateRunning = "running"
	InputStateQueued  = "queued"

	EventRecord  = "record"
	EventRun     = "run"
	EventMailbox = "mailbox"
	EventAgent   = "agent"

	AgentEventStepStart       = "step_start"
	AgentEventReasoningDelta  = "reasoning_delta"
	AgentEventAssistantDelta  = "assistant_delta"
	AgentEventToolCall        = "tool_call"
	AgentEventToolOutputDelta = "tool_output_delta"
	AgentEventToolResult      = "tool_result"
	AgentEventUsage           = "usage"
	AgentEventCompactionStart = "compaction_start"
	AgentEventCompactionEnd   = "compaction_end"
	AgentEventDone            = "done"
	AgentEventError           = "error"
)

var (
	ErrClosed         = errors.New("session is closed")
	ErrEmptyInput     = errors.New("input text is required")
	ErrNothingCompact = errors.New("nothing to compact")
)

type ToolExecutor interface {
	Specs() []llm.ToolSpec
	Execute(ctx context.Context, name string, args json.RawMessage) tool.Result
}

type InputKind string

const (
	InputUser       InputKind = "user"
	InputSystemNote InputKind = "note"
)

type Input struct {
	Kind InputKind
	Text string
}

type CompactionConfig struct {
	ReserveTokens    int
	KeepRecentTokens int
	Provider         llm.Provider
	Model            string
}

type CompactConfig struct {
	Provider         llm.Provider
	Model            string
	SessionID        string
	KeepRecentTokens int
	Redact           func(string) string
	OnRunComplete    func(RunSummary)
}

type RunConfig struct {
	Provider             llm.Provider
	Model                string
	SessionID            string
	Registry             ToolExecutor
	MaxSteps             int
	SystemPrompt         string
	ContextWindow        int
	ContextWindowDefault bool
	Compaction           *CompactionConfig
	Redact               func(string) string
	ToolContext          func(context.Context) context.Context
	OnRunComplete        func(RunSummary)
}

type RunOutcome string

const (
	OutcomeCompleted RunOutcome = "completed"
	OutcomeFailed    RunOutcome = "failed"
	OutcomeCanceled  RunOutcome = "canceled"
)

type RunSummary struct {
	RunID       string
	Kind        string
	Outcome     RunOutcome
	TerminalSeq int
	Text        string
	Error       string
}

type AcceptedInput struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Seq   uint64 `json:"seq"`
	State string `json:"state"`
}

type QueuedInput struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	Seq  uint64 `json:"seq"`
}

type InFlightTool struct {
	Tool      string    `json:"tool"`
	Arguments string    `json:"arguments,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

type ActiveRun struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	Step      int           `json:"step,omitempty"`
	MaxSteps  int           `json:"max_steps,omitempty"`
	Activity  string        `json:"activity,omitempty"`
	InFlight  *InFlightTool `json:"in_flight,omitempty"`
	StartedAt time.Time     `json:"started_at,omitempty"`
}

type AgentEvent struct {
	Type                 string                  `json:"type"`
	Step                 int                     `json:"step,omitempty"`
	MaxSteps             int                     `json:"max_steps,omitempty"`
	Text                 string                  `json:"text,omitempty"`
	ToolCallID           string                  `json:"tool_call_id,omitempty"`
	ToolName             string                  `json:"tool_name,omitempty"`
	Arguments            string                  `json:"arguments,omitempty"`
	Output               string                  `json:"output,omitempty"`
	IsError              bool                    `json:"is_error,omitempty"`
	DurationMs           int64                   `json:"duration_ms,omitempty"`
	Usage                *llm.Usage              `json:"usage,omitempty"`
	ContextTokens        int                     `json:"context_tokens,omitempty"`
	ContextWindow        int                     `json:"context_window,omitempty"`
	ContextWindowDefault bool                    `json:"context_window_default,omitempty"`
	Trigger              string                  `json:"trigger,omitempty"`
	Compaction           *record.CompactionEntry `json:"compaction,omitempty"`
	Error                string                  `json:"error,omitempty"`
}

type Event struct {
	Type         string         `json:"type"`
	Record       *record.Record `json:"record,omitempty"`
	Run          *ActiveRun     `json:"run,omitempty"`
	QueuedInputs *[]QueuedInput `json:"queued_inputs,omitempty"`
	Event        *AgentEvent    `json:"event,omitempty"`
}

type Snapshot struct {
	Records      []record.Record
	Status       string
	ActiveRun    *ActiveRun
	QueuedInputs []QueuedInput
}

type Subscription struct {
	Snapshot Snapshot
	Events   <-chan Event
	Close    func()
}
