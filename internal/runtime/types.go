package runtime

import (
	"time"

	"goru/internal/agent"
	"goru/internal/store"
	"goru/internal/tool"
)

type (
	Message    = store.MessageEntry
	Compaction = store.CompactionEntry
	Event      = agent.Event
)

type SessionSummary struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Workdir   string    `json:"workdir,omitempty"`
	Model     string    `json:"model,omitempty"`
	Shell     string    `json:"shell,omitempty"`
	ParentID  string    `json:"parent_id,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	Status    string    `json:"status,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type DiscoveryError struct {
	Provider string `json:"provider"`
	Error    string `json:"error"`
}

type QuotaWindow struct {
	Key      string     `json:"key"`
	Label    string     `json:"label"`
	UsedPct  int        `json:"used_pct"`
	Limited  bool       `json:"limited,omitempty"`
	ResetsAt *time.Time `json:"resets_at,omitempty"`
}

type ProviderQuotaError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ProviderQuota struct {
	Provider string              `json:"provider"`
	Windows  []QuotaWindow       `json:"windows,omitempty"`
	Error    *ProviderQuotaError `json:"error,omitempty"`
}

type ModelOption struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Provider             string `json:"provider"`
	Model                string `json:"model"`
	ContextWindow        int    `json:"context_window"`
	ContextWindowDefault bool   `json:"context_window_default,omitempty"`
	Discovered           bool   `json:"discovered,omitempty"`
}

type ConfigSnapshot struct {
	DefaultModel    string           `json:"default_model"`
	Workdir         string           `json:"workdir"`
	HomeDir         string           `json:"home_dir"`
	Tools           []string         `json:"tools"`
	Shells          []string         `json:"shells"`
	DefaultShell    string           `json:"default_shell"`
	MaxSteps        int              `json:"max_steps"`
	Models          []ModelOption    `json:"models"`
	DiscoveryErrors []DiscoveryError `json:"discovery_errors,omitempty"`
}

type SessionDetail struct {
	ID                   string       `json:"id"`
	Title                string       `json:"title"`
	Workdir              string       `json:"workdir,omitempty"`
	Model                string       `json:"model,omitempty"`
	Shell                string       `json:"shell"`
	ParentID             string       `json:"parent_id,omitempty"`
	Agent                string       `json:"agent,omitempty"`
	Status               string       `json:"status,omitempty"`
	ActiveTurn           *TurnView    `json:"active_turn,omitempty"`
	QueuedTurns          []TurnView   `json:"queued_turns,omitempty"`
	LastTurn             *TurnView    `json:"last_turn,omitempty"`
	ContextWindow        int          `json:"context_window"`
	ContextWindowDefault bool         `json:"context_window_default,omitempty"`
	CreatedAt            time.Time    `json:"created_at"`
	UpdatedAt            time.Time    `json:"updated_at"`
	Messages             []Message    `json:"messages"`
	Compactions          []Compaction `json:"compactions"`
}

type TurnView struct {
	ID        string                     `json:"id"`
	Kind      string                     `json:"kind"`
	State     string                     `json:"state"`
	Input     string                     `json:"input,omitempty"`
	Step      int                        `json:"step,omitempty"`
	MaxSteps  int                        `json:"max_steps,omitempty"`
	Activity  string                     `json:"activity,omitempty"`
	Latest    string                     `json:"latest,omitempty"`
	InFlight  *tool.SubagentToolInFlight `json:"in_flight,omitempty"`
	Trace     []tool.SubagentTraceEntry  `json:"trace,omitempty"`
	Error     string                     `json:"error,omitempty"`
	StartedAt time.Time                  `json:"started_at,omitempty"`
	EndedAt   time.Time                  `json:"ended_at,omitempty"`
}

type SessionEvent struct {
	Type       string         `json:"type"`
	Session    *SessionDetail `json:"session,omitempty"`
	Turn       *TurnView      `json:"turn,omitempty"`
	Messages   []Message      `json:"messages,omitempty"`
	Compaction *Compaction    `json:"compaction,omitempty"`
	Event      *Event         `json:"event,omitempty"`
}

type PatchSessionInput struct {
	Title *string `json:"title"`
	Model *string `json:"model"`
	Shell *string `json:"shell"`
}
