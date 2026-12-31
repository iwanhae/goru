package tool

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var subagentManagementTools = []string{"task", "send", "stop", "list", "inspect"}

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
}

type SubagentSummary struct {
	ID     string
	Agent  string
	Title  string
	Status SubagentStatus
}

type SubagentQueuedState struct {
	Position    int
	Ahead       int
	Running     int
	Concurrency int
	Since       time.Time
}

type SubagentRunningState struct {
	Step            int
	MaxSteps        int
	StartedAt       time.Time
	Activity        string
	Latest          string
	PendingMessages int
}

type SubagentIdleState struct {
	LastActivity time.Time
	LastStatus   string
	Last         string
	LastError    string
}

type SubagentInspection struct {
	ID      string
	Agent   string
	Title   string
	Status  SubagentStatus
	Queued  *SubagentQueuedState
	Running *SubagentRunningState
	Idle    *SubagentIdleState
}

type SubagentService interface {
	ScheduleSubagent(ctx context.Context, callerSessionID string, req ScheduleSubagentRequest) (taskID string, err error)
	SendSubagentMessage(ctx context.Context, callerSessionID, taskID, message string) error
	StopSubagent(ctx context.Context, callerSessionID, taskID string) (stopped bool, err error)
	ListSubagents(ctx context.Context, callerSessionID string) ([]SubagentSummary, error)
	InspectSubagent(ctx context.Context, callerSessionID, taskID string) (SubagentInspection, error)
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
