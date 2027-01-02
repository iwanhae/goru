package workspace

import (
	"time"

	"goru/core/record"
	"goru/core/session"
)

const (
	RunKindChat    = session.RunKindChat
	RunKindCompact = session.RunKindCompact

	SessionStatusRunning = session.StatusRunning
	SessionStatusIdle    = session.StatusIdle

	InputKindChat    = "chat"
	InputKindCompact = "compact"

	InputStateRunning = session.InputStateRunning
	InputStateQueued  = session.InputStateQueued
)

var UserAgent = "goru-coding/1.0"

type (
	Compaction = record.CompactionEntry
	Event      = session.AgentEvent
)

type SessionMeta struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Workdir   string    `json:"workdir,omitempty"`
	Model     string    `json:"model,omitempty"`
	Shell     string    `json:"shell"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type SessionSummary struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Workdir   string    `json:"workdir,omitempty"`
	Model     string    `json:"model,omitempty"`
	Shell     string    `json:"shell"`
	Status    string    `json:"status"`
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

type RunView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Step      int       `json:"step,omitempty"`
	MaxSteps  int       `json:"max_steps,omitempty"`
	Activity  string    `json:"activity,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
}

type QueuedInput struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	Seq  uint64 `json:"seq"`
}

type AcceptedInput struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Seq   uint64 `json:"seq"`
	State string `json:"state"`
}

type SessionDetail struct {
	ID                   string          `json:"id"`
	Title                string          `json:"title"`
	Workdir              string          `json:"workdir,omitempty"`
	Model                string          `json:"model,omitempty"`
	Shell                string          `json:"shell"`
	Status               string          `json:"status"`
	ActiveRun            *RunView        `json:"active_run,omitempty"`
	ContextWindow        int             `json:"context_window"`
	ContextWindowDefault bool            `json:"context_window_default,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
	Records              []record.Record `json:"records"`
	QueuedInputs         []QueuedInput   `json:"queued_inputs"`
}

type SessionEvent struct {
	Type         string         `json:"type"`
	Session      *SessionDetail `json:"session,omitempty"`
	Record       *record.Record `json:"record,omitempty"`
	Run          *RunView       `json:"run,omitempty"`
	QueuedInputs *[]QueuedInput `json:"queued_inputs,omitempty"`
	Event        *Event         `json:"event,omitempty"`
}

type SessionSubscription struct {
	Snapshot SessionDetail
	Events   <-chan SessionEvent
	Close    func()
}

type PatchSessionInput struct {
	Title *string `json:"title"`
	Model *string `json:"model"`
	Shell *string `json:"shell"`
}
