package tool

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var subagentManagementTools = []string{"task_create", "task_send", "task_stop", "task_list", "task_inspect", "task_wait"}

func SubagentManagementToolNames() []string {
	return slices.Clone(subagentManagementTools)
}

func IsSubagentManagementTool(name string) bool {
	return slices.Contains(subagentManagementTools, name)
}

type SubagentStatus string

const (
	SubagentQueued  SubagentStatus = "queued"
	SubagentRunning SubagentStatus = "running"
	SubagentIdle    SubagentStatus = "idle"
)

type SubagentAgent struct {
	Name        string
	Description string
}

type ScheduleSubagentRequest struct {
	Description  string
	Prompt       string
	SubagentType string
	Workdir      string
	Shell        string
	Model        string
}

type ScheduleSubagentResult struct {
	ID            string
	Status        SubagentStatus
	QueuePosition int
	Ahead         int
	Active        int
	Concurrency   int
	Queued        int
	Workdir       string
	Shell         string
	Model         string
	Depth         int
	MaxDepth      int
}

type SubagentSummary struct {
	ID     string
	Agent  string
	Title  string
	Status SubagentStatus
}

type SubagentCapacity struct {
	Active      int
	Concurrency int
	Queued      int
}

type SubagentList struct {
	Capacity  SubagentCapacity
	Subagents []SubagentSummary
}

type SubagentQueuedState struct {
	Position    int
	Ahead       int
	Running     int
	Concurrency int
	Queued      int
	Since       time.Time
}

type SubagentToolInFlight struct {
	Tool      string    `json:"tool"`
	Arguments string    `json:"arguments,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
}

type SubagentTraceEntry struct {
	Step       int    `json:"step,omitempty"`
	Tool       string `json:"tool"`
	Arguments  string `json:"arguments,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	Snippet    string `json:"snippet,omitempty"`
}

type SubagentRunningState struct {
	Step            int
	MaxSteps        int
	StartedAt       time.Time
	Activity        string
	Latest          string
	InFlight        *SubagentToolInFlight
	Trace           []SubagentTraceEntry
	PendingMessages int
}

type SubagentIdleState struct {
	LastActivity time.Time
	LastStatus   string
	Last         string
	LastError    string
	OutputBytes  int
	Trace        []SubagentTraceEntry
}

type InspectSubagentOptions struct {
	IncludeOutput bool
	OutputOffset  int
	OutputLimit   int
}

type SubagentOutputSlice struct {
	Content    string
	TotalBytes int
	Offset     int
	Returned   int
	HasMore    bool
}

type SubagentInspection struct {
	ID       string
	Agent    string
	Title    string
	Status   SubagentStatus
	Workdir  string
	Shell    string
	Model    string
	Depth    int
	MaxDepth int
	Queued   *SubagentQueuedState
	Running  *SubagentRunningState
	Idle     *SubagentIdleState
	Output   *SubagentOutputSlice
	Consumed []ResultRef
}

type WaitSubagentMode string

const (
	WaitModeAny WaitSubagentMode = "any"
	WaitModeAll WaitSubagentMode = "all"
)

type WaitSubagentsRequest struct {
	TaskIDs []string
	Mode    WaitSubagentMode
	Timeout time.Duration
}

type SubagentWaitItem struct {
	Inspection SubagentInspection
	Settled    bool
	Status     string
	Error      string
	Output     *SubagentOutputSlice
}

type WaitSubagentsResult struct {
	Mode     WaitSubagentMode
	TimedOut bool
	Items    []SubagentWaitItem
}

type ResultRef struct {
	ChildID string
	TurnID  string
}

type SubagentService interface {
	ScheduleSubagent(ctx context.Context, callerSessionID string, req ScheduleSubagentRequest) (ScheduleSubagentResult, error)
	SendSubagentMessage(ctx context.Context, callerSessionID, taskID, message string) error
	StopSubagent(ctx context.Context, callerSessionID, taskID string) (stopped bool, err error)
	ListSubagents(ctx context.Context, callerSessionID string) (SubagentList, error)
	InspectSubagent(ctx context.Context, callerSessionID, taskID string, opts InspectSubagentOptions) (SubagentInspection, error)
	WaitSubagents(ctx context.Context, callerSessionID string, req WaitSubagentsRequest) (WaitSubagentsResult, error)
}

var (
	ErrSubagentNotFound     = errors.New("subagent not found")
	ErrSubagentsUnavailable = errors.New("subagents are unavailable")
)

type UnknownSubagentTypeError struct {
	Type      string
	Available []string
}

func (e UnknownSubagentTypeError) Error() string {
	available := strings.Join(e.Available, ", ")
	if available == "" {
		available = "none"
	}
	return fmt.Sprintf("unknown subagent_type %q; available: %s", e.Type, available)
}

type subagentServiceKey struct{}

type callerSessionIDKey struct{}

func WithSubagentService(ctx context.Context, svc SubagentService) context.Context {
	if svc == nil {
		return ctx
	}
	return context.WithValue(ctx, subagentServiceKey{}, svc)
}

func subagentServiceFromContext(ctx context.Context) SubagentService {
	svc, _ := ctx.Value(subagentServiceKey{}).(SubagentService)
	return svc
}

func WithCallerSessionID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, callerSessionIDKey{}, id)
}

func callerSessionIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(callerSessionIDKey{}).(string)
	return id
}
