package workspace

import (
	"time"

	"goru/core/llm"
	"goru/core/record"
	"goru/core/session"
)

const (
	RunKindChat    = session.RunKindChat
	RunKindCompact = session.RunKindCompact

	SessionStatusRunning = session.StatusRunning
	SessionStatusIdle    = session.StatusIdle

	InputStateRunning = session.InputStateRunning
	InputStateQueued  = session.InputStateQueued
)

var UserAgent = "goru-coding/1.0"

type (
	Compaction    = record.CompactionEntry
	Event         = session.AgentEvent
	RunView       = session.ActiveRun
	QueuedInput   = session.QueuedInput
	AcceptedInput = session.AcceptedInput
	QuotaWindow   = llm.QuotaWindow
	SessionEvent  = session.Event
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
