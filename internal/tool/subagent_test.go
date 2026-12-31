package tool

import (
	"context"
	"testing"
)

type stubSubagentService struct{}

func (stubSubagentService) ScheduleSubagent(context.Context, string, ScheduleSubagentRequest) (ScheduleSubagentResult, error) {
	return ScheduleSubagentResult{}, nil
}

func (stubSubagentService) SendSubagentMessage(context.Context, string, string, string) error {
	return nil
}

func (stubSubagentService) StopSubagent(context.Context, string, string) (bool, error) {
	return false, nil
}

func (stubSubagentService) ListSubagents(context.Context, string) (SubagentList, error) {
	return SubagentList{}, nil
}

func (stubSubagentService) InspectSubagent(context.Context, string, string, InspectSubagentOptions) (SubagentInspection, error) {
	return SubagentInspection{}, nil
}

func (stubSubagentService) WaitSubagents(context.Context, string, WaitSubagentsRequest) (WaitSubagentsResult, error) {
	return WaitSubagentsResult{}, nil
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
