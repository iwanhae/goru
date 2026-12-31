package tool

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

type stubSubagentService struct{}

func (stubSubagentService) ScheduleSubagent(context.Context, string, ScheduleSubagentRequest) (string, error) {
	return "", nil
}

func (stubSubagentService) SendSubagentMessage(context.Context, string, string, string) error {
	return nil
}

func (stubSubagentService) StopSubagent(context.Context, string, string) (bool, error) {
	return false, nil
}

func (stubSubagentService) ListSubagents(context.Context, string) ([]SubagentSummary, error) {
	return nil, nil
}

func (stubSubagentService) InspectSubagent(context.Context, string, string) (SubagentInspection, error) {
	return SubagentInspection{}, nil
}

func TestSubagentContextHelpers(t *testing.T) {
	base := context.Background()
	if got := subagentServiceFromContext(base); got != nil {
		t.Fatalf("unset service = %v, want nil", got)
	}
	if got := callerSessionIDFromContext(base); got != "" {
		t.Fatalf("unset caller session ID = %q, want empty", got)
	}

	svc := &stubSubagentService{}
	ctx := WithSubagentService(base, svc)
	if got := subagentServiceFromContext(ctx); got != svc {
		t.Fatalf("service round-trip = %v, want %v", got, svc)
	}
	if got := WithSubagentService(ctx, nil); got != ctx {
		t.Fatal("nil service must leave the context unchanged")
	}
	if got := WithSubagentService(base, nil); got != base {
		t.Fatal("nil service on a bare context must return it unchanged")
	}

	ctx = WithCallerSessionID(ctx, "session-1")
	if got := callerSessionIDFromContext(ctx); got != "session-1" {
		t.Fatalf("caller session ID round-trip = %q, want session-1", got)
	}
	if got := subagentServiceFromContext(ctx); got != svc {
		t.Fatalf("caller session ID replaced the service: %v", got)
	}
	if got := WithCallerSessionID(ctx, ""); got != ctx {
		t.Fatal("empty caller session ID must leave the context unchanged")
	}
	if got := WithCallerSessionID(base, ""); got != base {
		t.Fatal("empty caller session ID on a bare context must return it unchanged")
	}
}

func TestUnknownSubagentTypeErrorFormatting(t *testing.T) {
	withAvailable := UnknownSubagentTypeError{Type: "reviewer", Available: []string{"general", "coder"}}
	if got, want := withAvailable.Error(), `unknown subagent_type "reviewer"; available: general, coder`; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	withoutAvailable := UnknownSubagentTypeError{Type: "reviewer"}
	if got, want := withoutAvailable.Error(), `unknown subagent_type "reviewer"; available: none`; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestSubagentNotFoundSupportsErrorsIs(t *testing.T) {
	wrapped := fmt.Errorf("inspect subagent: %w", ErrSubagentNotFound)
	if !errors.Is(wrapped, ErrSubagentNotFound) {
		t.Fatal("wrapped ErrSubagentNotFound must match errors.Is")
	}
	if errors.Is(wrapped, ErrSubagentsUnavailable) {
		t.Fatal("ErrSubagentsUnavailable must not match ErrSubagentNotFound")
	}
}

func TestIsSubagentManagementTool(t *testing.T) {
	for _, name := range []string{"task", "send", "stop", "list", "inspect"} {
		if !IsSubagentManagementTool(name) {
			t.Errorf("%q must be a subagent management tool", name)
		}
	}
	for _, name := range []string{"", "read", "Task", "subagent"} {
		if IsSubagentManagementTool(name) {
			t.Errorf("%q must not be a subagent management tool", name)
		}
	}
}
