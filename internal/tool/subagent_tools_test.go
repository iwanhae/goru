package tool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"goru/internal/llm"
)

type subagentScheduleCall struct {
	caller string
	req    ScheduleSubagentRequest
}

type subagentSendCall struct {
	caller  string
	taskID  string
	message string
}

type subagentStopCall struct {
	caller string
	taskID string
}

type subagentInspectCall struct {
	caller string
	taskID string
	opts   InspectSubagentOptions
}

type subagentWaitCall struct {
	caller string
	req    WaitSubagentsRequest
}

type fakeSubagentService struct {
	scheduleCalls  []subagentScheduleCall
	scheduleResult ScheduleSubagentResult
	scheduleErr    error

	sendCalls []subagentSendCall
	sendErr   error

	stopCalls  []subagentStopCall
	stopResult bool
	stopErr    error

	listCalls  []string
	listResult SubagentList
	listErr    error

	inspectCalls  []subagentInspectCall
	inspectResult SubagentInspection
	inspectErr    error

	waitCalls  []subagentWaitCall
	waitResult WaitSubagentsResult
	waitErr    error
}

func (f *fakeSubagentService) ScheduleSubagent(_ context.Context, caller string, req ScheduleSubagentRequest) (ScheduleSubagentResult, error) {
	f.scheduleCalls = append(f.scheduleCalls, subagentScheduleCall{caller: caller, req: req})
	return f.scheduleResult, f.scheduleErr
}

func (f *fakeSubagentService) SendSubagentMessage(_ context.Context, caller, taskID, message string) error {
	f.sendCalls = append(f.sendCalls, subagentSendCall{caller: caller, taskID: taskID, message: message})
	return f.sendErr
}

func (f *fakeSubagentService) StopSubagent(_ context.Context, caller, taskID string) (bool, error) {
	f.stopCalls = append(f.stopCalls, subagentStopCall{caller: caller, taskID: taskID})
	return f.stopResult, f.stopErr
}

func (f *fakeSubagentService) ListSubagents(_ context.Context, caller string) (SubagentList, error) {
	f.listCalls = append(f.listCalls, caller)
	return f.listResult, f.listErr
}

func (f *fakeSubagentService) InspectSubagent(_ context.Context, caller, taskID string, opts InspectSubagentOptions) (SubagentInspection, error) {
	f.inspectCalls = append(f.inspectCalls, subagentInspectCall{caller: caller, taskID: taskID, opts: opts})
	return f.inspectResult, f.inspectErr
}

func (f *fakeSubagentService) WaitSubagents(_ context.Context, caller string, req WaitSubagentsRequest) (WaitSubagentsResult, error) {
	f.waitCalls = append(f.waitCalls, subagentWaitCall{caller: caller, req: req})
	return f.waitResult, f.waitErr
}

func (f *fakeSubagentService) callCount() int {
	return len(f.scheduleCalls) + len(f.sendCalls) + len(f.stopCalls) + len(f.listCalls) + len(f.inspectCalls) + len(f.waitCalls)
}

func withSubagentTestContext(svc SubagentService, caller string) context.Context {
	return WithCallerSessionID(WithSubagentService(context.Background(), svc), caller)
}

func subagentParamDescription(t *testing.T, spec llm.ToolSpec, name string) string {
	t.Helper()
	props, ok := spec.Parameters["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties missing on %s", spec.Name)
	}
	prop, ok := props[name].(map[string]any)
	if !ok {
		t.Fatalf("property %s missing on %s", name, spec.Name)
	}
	desc, ok := prop["description"].(string)
	if !ok {
		t.Fatalf("property %s description missing on %s", name, spec.Name)
	}
	return desc
}

func taskTestMaxDepth() int { return 1 }

func TestTaskToolRequiresAgentCatalogAndMaxDepth(t *testing.T) {
	if _, err := NewTaskTool(nil, taskTestMaxDepth); err == nil {
		t.Fatal("expected nil agents catalog function to be rejected")
	}
	if _, err := NewTaskTool(func() []SubagentAgent { return nil }, nil); err == nil {
		t.Fatal("expected nil max depth function to be rejected")
	}
}

func TestTaskToolSpecListsAgentsDynamically(t *testing.T) {
	catalog := []SubagentAgent{
		{Name: "general", Description: "General-purpose agent."},
		{Name: "coder", Description: "Writes code."},
	}
	maxDepth := 1
	task, err := NewTaskTool(func() []SubagentAgent {
		return catalog
	}, func() int { return maxDepth })
	if err != nil {
		t.Fatal(err)
	}

	spec := task.Spec()
	if spec.Name != "task_create" {
		t.Fatalf("name = %q, want task_create", spec.Name)
	}
	for _, phrase := range []string{"background", "task_id", "task_wait", "task_inspect", "fresh context", "no parent conversation history", "prompt", "child session title", "max_depth (currently 1)"} {
		if !strings.Contains(spec.Description, phrase) {
			t.Fatalf("description %q does not contain %q", spec.Description, phrase)
		}
	}
	for _, param := range []string{"workdir", "shell", "model"} {
		if desc := subagentParamDescription(t, spec, param); !strings.Contains(desc, "Optional") {
			t.Fatalf("%s description %q does not document the optional override", param, desc)
		}
	}
	desc := subagentParamDescription(t, spec, "subagent_type")
	if !strings.Contains(desc, "default: general") {
		t.Fatalf("subagent_type description %q does not document the default", desc)
	}
	generalIdx := strings.Index(desc, "general: General-purpose agent.")
	coderIdx := strings.Index(desc, "coder: Writes code.")
	if generalIdx < 0 || coderIdx < 0 || generalIdx > coderIdx {
		t.Fatalf("subagent_type description does not list agents in order:\n%s", desc)
	}
	catalog = []SubagentAgent{
		{Name: "general", Description: "General-purpose agent."},
		{Name: "reviewer", Description: "Reviews code."},
	}
	maxDepth = 3
	updated := subagentParamDescription(t, task.Spec(), "subagent_type")
	if !strings.Contains(updated, "reviewer: Reviews code.") || strings.Contains(updated, "coder:") {
		t.Fatalf("Spec did not refresh the agent catalog:\n%s", updated)
	}
	if !strings.Contains(task.Spec().Description, "max_depth (currently 3)") {
		t.Fatalf("Spec did not refresh the max depth:\n%s", task.Spec().Description)
	}
}

func TestTaskToolValidatesAndSchedules(t *testing.T) {
	task, err := NewTaskTool(func() []SubagentAgent {
		return []SubagentAgent{{Name: "general", Description: "General-purpose agent."}, {Name: "coder", Description: "Writes code."}}
	}, taskTestMaxDepth)
	if err != nil {
		t.Fatal(err)
	}
	svc := &fakeSubagentService{scheduleResult: ScheduleSubagentResult{
		ID: "task-1", Status: SubagentRunning, Active: 1, Concurrency: 5, Queued: 0,
		Workdir: "/repo", Shell: "sh", Model: "p/m", Depth: 1, MaxDepth: 1,
	}}
	ctx := withSubagentTestContext(svc, "parent-1")

	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"missing description", `{"prompt":"do it"}`, "description is required"},
		{"blank description", `{"description":"   ","prompt":"do it"}`, "description is required"},
		{"missing prompt", `{"description":"work"}`, "prompt is required"},
		{"blank prompt", `{"description":"work","prompt":"   "}`, "prompt is required"},
		{"empty workdir", `{"description":"work","prompt":"do it","workdir":"  "}`, "workdir must not be empty"},
		{"empty shell", `{"description":"work","prompt":"do it","shell":""}`, "shell must not be empty"},
		{"empty model", `{"description":"work","prompt":"do it","model":" "}`, "model must not be empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := task.Execute(ctx, json.RawMessage(tc.raw))
			if !res.IsError || res.Output != tc.want {
				t.Fatalf("result = %+v, want error %q", res, tc.want)
			}
		})
	}
	if len(svc.scheduleCalls) != 0 {
		t.Fatalf("invalid arguments called service %d times", len(svc.scheduleCalls))
	}

	wantOutput := "task_id: task-1\nstatus: running\nactive: 1/5\nqueued: 0\nworkdir: /repo\nshell: sh\nmodel: p/m\ndepth: 1/1"
	res := task.Execute(ctx, json.RawMessage(`{"description":"  fix build  ","prompt":"  run tests and fix  "}`))
	if res.IsError || res.Output != wantOutput {
		t.Fatalf("schedule result = %+v, want %q", res, wantOutput)
	}
	if len(svc.scheduleCalls) != 1 {
		t.Fatalf("schedule calls = %d, want 1", len(svc.scheduleCalls))
	}
	call := svc.scheduleCalls[0]
	if call.caller != "parent-1" {
		t.Fatalf("caller = %q, want parent-1", call.caller)
	}
	wantReq := ScheduleSubagentRequest{Description: "fix build", Prompt: "run tests and fix", SubagentType: ""}
	if call.req != wantReq {
		t.Fatalf("request = %+v, want %+v", call.req, wantReq)
	}

	res = task.Execute(ctx, json.RawMessage(`{"description":"review","prompt":"check it","subagent_type":"  coder  ","workdir":"  sub  ","shell":" bash ","model":" alt "}`))
	if res.IsError || res.Output != wantOutput {
		t.Fatalf("typed schedule result = %+v", res)
	}
	call = svc.scheduleCalls[1]
	wantReq = ScheduleSubagentRequest{Description: "review", Prompt: "check it", SubagentType: "coder", Workdir: "sub", Shell: "bash", Model: "alt"}
	if call.req != wantReq {
		t.Fatalf("request = %+v, want %+v", call.req, wantReq)
	}

	svc.scheduleResult = ScheduleSubagentResult{
		ID: "task-2", Status: SubagentQueued, QueuePosition: 2, Ahead: 1, Active: 5, Concurrency: 5, Queued: 2,
		Workdir: "/repo", Shell: "auto", Model: "p/m", Depth: 1, MaxDepth: 2,
	}
	res = task.Execute(ctx, json.RawMessage(`{"description":"queued","prompt":"wait"}`))
	wantQueued := "task_id: task-2\nstatus: queued\nqueue_position: 2\nahead: 1\nactive: 5/5\nqueued: 2\nworkdir: /repo\nshell: auto\nmodel: p/m\ndepth: 1/2"
	if res.IsError || res.Output != wantQueued {
		t.Fatalf("queued schedule result = %+v, want %q", res, wantQueued)
	}

	svc.scheduleErr = UnknownSubagentTypeError{Type: "reviewer", Available: []string{"general", "coder"}}
	res = task.Execute(ctx, json.RawMessage(`{"description":"review","prompt":"check it","subagent_type":"reviewer"}`))
	if !res.IsError || res.Output != `unknown subagent_type "reviewer"; available: general, coder` {
		t.Fatalf("unknown type result = %+v", res)
	}

	svc.scheduleErr = errors.New("queue is full")
	res = task.Execute(ctx, json.RawMessage(`{"description":"review","prompt":"check it"}`))
	if !res.IsError || res.Output != "queue is full" {
		t.Fatalf("service error result = %+v", res)
	}
}

func TestTaskToolRejectsInvalidArguments(t *testing.T) {
	task, err := NewTaskTool(func() []SubagentAgent {
		return []SubagentAgent{{Name: "general", Description: "General-purpose agent."}}
	}, taskTestMaxDepth)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "unknown field",
			raw:  `{"description":"work","prompt":"do it","bogus":true}`,
			want: `invalid arguments: unknown field "bogus" (allowed: description, prompt, subagent_type, workdir, shell, model)`,
		},
		{
			name: "wrong type",
			raw:  `{"description":"work","prompt":7}`,
			want: "invalid arguments: prompt must be a string",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := task.Execute(context.Background(), json.RawMessage(tc.raw))
			if !res.IsError || res.Output != tc.want {
				t.Fatalf("result = %+v, want error %q", res, tc.want)
			}
		})
	}
}

func TestSendToolValidatesAndSends(t *testing.T) {
	send := NewSendTool()
	svc := &fakeSubagentService{}
	ctx := withSubagentTestContext(svc, "parent-1")

	res := send.Execute(ctx, json.RawMessage(`{"message":"hi"}`))
	if !res.IsError || res.Output != "task_id is required" {
		t.Fatalf("missing task_id result = %+v", res)
	}
	res = send.Execute(ctx, json.RawMessage(`{"task_id":"   ","message":"hi"}`))
	if !res.IsError || res.Output != "task_id is required" {
		t.Fatalf("blank task_id result = %+v", res)
	}
	res = send.Execute(ctx, json.RawMessage(`{"task_id":"task-1","message":"   "}`))
	if !res.IsError || res.Output != "message is required" {
		t.Fatalf("blank message result = %+v", res)
	}
	if len(svc.sendCalls) != 0 {
		t.Fatalf("invalid arguments called service %d times", len(svc.sendCalls))
	}

	res = send.Execute(ctx, json.RawMessage(`{"task_id":" task-1 ","message":"follow up"}`))
	if res.IsError || res.Output != "queued message for subagent task-1" {
		t.Fatalf("send result = %+v", res)
	}
	if len(svc.sendCalls) != 1 {
		t.Fatalf("send calls = %d, want 1", len(svc.sendCalls))
	}
	call := svc.sendCalls[0]
	if call.caller != "parent-1" || call.taskID != "task-1" || call.message != "follow up" {
		t.Fatalf("send call = %+v", call)
	}

	svc.sendErr = ErrSubagentNotFound
	res = send.Execute(ctx, json.RawMessage(`{"task_id":"missing-task","message":"hi"}`))
	if !res.IsError || res.Output != `unknown subagent "missing-task"; call task_list to see your subagents` {
		t.Fatalf("not found result = %+v", res)
	}

	svc.sendErr = errors.New("queue closed")
	res = send.Execute(ctx, json.RawMessage(`{"task_id":"task-1","message":"hi"}`))
	if !res.IsError || res.Output != "queue closed" {
		t.Fatalf("service error result = %+v", res)
	}
}

func TestStopToolReportsStoppedOrIdle(t *testing.T) {
	stop := NewStopTool()
	svc := &fakeSubagentService{stopResult: true}
	ctx := withSubagentTestContext(svc, "parent-1")

	res := stop.Execute(ctx, json.RawMessage(`{"task_id":" task-1 "}`))
	if res.IsError || res.Output != "stopped subagent task-1" {
		t.Fatalf("stopped result = %+v", res)
	}
	if len(svc.stopCalls) != 1 || svc.stopCalls[0].caller != "parent-1" || svc.stopCalls[0].taskID != "task-1" {
		t.Fatalf("stop calls = %+v", svc.stopCalls)
	}

	svc.stopResult = false
	res = stop.Execute(ctx, json.RawMessage(`{"task_id":"task-1"}`))
	if res.IsError || res.Output != "subagent task-1 is idle" {
		t.Fatalf("idle result = %+v", res)
	}

	res = stop.Execute(ctx, json.RawMessage(`{"task_id":"  "}`))
	if !res.IsError || res.Output != "task_id is required" {
		t.Fatalf("missing task_id result = %+v", res)
	}

	svc.stopErr = ErrSubagentNotFound
	res = stop.Execute(ctx, json.RawMessage(`{"task_id":"missing-task"}`))
	if !res.IsError || res.Output != `unknown subagent "missing-task"; call task_list to see your subagents` {
		t.Fatalf("not found result = %+v", res)
	}
}

func TestListToolFormatsSubagents(t *testing.T) {
	list := NewListTool()
	svc := &fakeSubagentService{}
	ctx := withSubagentTestContext(svc, "parent-1")

	svc.listResult = SubagentList{Capacity: SubagentCapacity{Concurrency: 5}}
	res := list.Execute(ctx, json.RawMessage(`{}`))
	if res.IsError || res.Output != "active: 0/5, queued: 0\nNo subagents" {
		t.Fatalf("empty list result = %+v", res)
	}
	if len(svc.listCalls) != 1 || svc.listCalls[0] != "parent-1" {
		t.Fatalf("list calls = %v, want [parent-1]", svc.listCalls)
	}

	svc.listResult = SubagentList{
		Capacity: SubagentCapacity{Active: 1, Concurrency: 5, Queued: 1},
		Subagents: []SubagentSummary{
			{ID: "task-1", Agent: "general", Title: "Fix build", Status: SubagentRunning},
			{ID: "task-2", Agent: "coder", Title: "Add tests", Status: SubagentQueued},
		},
	}
	res = list.Execute(ctx, json.RawMessage(`{}`))
	want := "active: 1/5, queued: 1\ntask-1  running  general  Fix build\ntask-2  queued  coder  Add tests"
	if res.IsError || res.Output != want {
		t.Fatalf("list result = %+v, want %q", res, want)
	}

	svc.listErr = errors.New("store offline")
	res = list.Execute(ctx, json.RawMessage(`{}`))
	if !res.IsError || res.Output != "store offline" {
		t.Fatalf("list error result = %+v", res)
	}

	res = list.Execute(ctx, json.RawMessage(`{"task_id":"task-1"}`))
	if !res.IsError || res.Output != `invalid arguments: unknown field "task_id" (allowed: none)` {
		t.Fatalf("list unknown field result = %+v", res)
	}
}

func TestInspectToolFormatsStates(t *testing.T) {
	inspect := NewInspectTool()
	svc := &fakeSubagentService{}
	ctx := withSubagentTestContext(svc, "parent-1")
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	activity := time.Date(2026, 1, 3, 4, 5, 6, 0, time.FixedZone("KST", 9*3600))
	cases := []struct {
		name       string
		inspection SubagentInspection
		want       string
	}{
		{
			name: "queued",
			inspection: SubagentInspection{
				ID:       "task-1",
				Agent:    "coder",
				Title:    "Fix bug",
				Status:   SubagentQueued,
				Workdir:  "/repo",
				Shell:    "sh",
				Model:    "p/m",
				Depth:    1,
				MaxDepth: 2,
				Queued:   &SubagentQueuedState{Position: 2, Ahead: 1, Running: 3, Concurrency: 5, Queued: 4, Since: since},
			},
			want: "id: task-1\nagent: coder\ntitle: Fix bug\nstatus: queued\nworkdir: /repo\nshell: sh\nmodel: p/m\ndepth: 1/2\nqueue_position: 2\nahead: 1\nrunning: 3\nconcurrency: 5\nqueued: 4\nqueued_since: 2026-01-02T03:04:05Z",
		},
		{
			name: "running with max steps",
			inspection: SubagentInspection{
				ID:      "task-1",
				Agent:   "coder",
				Title:   "Fix bug",
				Status:  SubagentRunning,
				Running: &SubagentRunningState{Step: 3, MaxSteps: 10, Activity: "reading files", Latest: "read read.go", PendingMessages: 2},
			},
			want: "id: task-1\nagent: coder\ntitle: Fix bug\nstatus: running\nstep: 3/10\nelapsed: 0s\nactivity: reading files\nlatest: read read.go\npending_messages: 2",
		},
		{
			name: "running without max steps",
			inspection: SubagentInspection{
				ID:      "task-1",
				Agent:   "coder",
				Title:   "Fix bug",
				Status:  SubagentRunning,
				Running: &SubagentRunningState{Step: 4},
			},
			want: "id: task-1\nagent: coder\ntitle: Fix bug\nstatus: running\nstep: 4\nelapsed: 0s\nactivity: \nlatest: \npending_messages: 0",
		},
		{
			name: "idle with empty last and no error",
			inspection: SubagentInspection{
				ID:     "task-1",
				Agent:  "coder",
				Title:  "Fix bug",
				Status: SubagentIdle,
				Idle:   &SubagentIdleState{},
			},
			want: "id: task-1\nagent: coder\ntitle: Fix bug\nstatus: idle",
		},
		{
			name: "idle with activity and error",
			inspection: SubagentInspection{
				ID:     "task-1",
				Agent:  "coder",
				Title:  "Fix bug",
				Status: SubagentIdle,
				Idle:   &SubagentIdleState{LastActivity: activity, Last: "waiting for user", LastError: "step failed"},
			},
			want: "id: task-1\nagent: coder\ntitle: Fix bug\nstatus: idle\nlast_activity: 2026-01-02T19:05:06Z\nlast: waiting for user\nlast_error: step failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc.inspectResult = tc.inspection
			res := inspect.Execute(ctx, json.RawMessage(`{"task_id":" task-1 "}`))
			if res.IsError || res.Output != tc.want {
				t.Fatalf("inspect result = %+v, want output %q", res, tc.want)
			}
		})
	}
	if len(svc.inspectCalls) != len(cases) {
		t.Fatalf("inspect calls = %d, want %d", len(svc.inspectCalls), len(cases))
	}
	for _, call := range svc.inspectCalls {
		if call.caller != "parent-1" || call.taskID != "task-1" {
			t.Fatalf("inspect call = %+v", call)
		}
	}

	svc.inspectResult = SubagentInspection{
		ID:      "task-1",
		Agent:   "coder",
		Title:   "Fix bug",
		Status:  SubagentRunning,
		Running: &SubagentRunningState{Step: 1, StartedAt: time.Now().Add(5 * time.Second)},
	}
	res := inspect.Execute(ctx, json.RawMessage(`{"task_id":"task-1"}`))
	if res.IsError || !strings.Contains(res.Output, "\nelapsed: 0s\n") {
		t.Fatalf("future start must clamp elapsed to 0s, got %+v", res)
	}
	svc.inspectResult.Running.StartedAt = time.Now().Add(-5 * time.Second)
	res = inspect.Execute(ctx, json.RawMessage(`{"task_id":"task-1"}`))
	if res.IsError || !strings.Contains(res.Output, "\nelapsed: 5s\n") {
		t.Fatalf("past start must show elapsed time, got %+v", res)
	}
}

func TestInspectToolRejectsInvalidStateAndMapsErrors(t *testing.T) {
	inspect := NewInspectTool()
	svc := &fakeSubagentService{}
	ctx := withSubagentTestContext(svc, "parent-1")

	res := inspect.Execute(ctx, json.RawMessage(`{"task_id":"   "}`))
	if !res.IsError || res.Output != "task_id is required" {
		t.Fatalf("missing task_id result = %+v", res)
	}

	mismatches := []SubagentInspection{
		{ID: "task-1", Status: SubagentQueued},
		{ID: "task-1", Status: SubagentQueued, Queued: &SubagentQueuedState{}, Running: &SubagentRunningState{}},
		{ID: "task-1", Status: SubagentRunning, Queued: &SubagentQueuedState{}},
		{ID: "task-1", Status: SubagentStatus("unknown"), Idle: &SubagentIdleState{}},
	}
	for i, inspection := range mismatches {
		svc.inspectResult = inspection
		res = inspect.Execute(ctx, json.RawMessage(`{"task_id":"task-1"}`))
		if !res.IsError || res.Output != "invalid subagent inspection state" {
			t.Fatalf("mismatch %d result = %+v", i, res)
		}
	}

	svc.inspectErr = ErrSubagentNotFound
	res = inspect.Execute(ctx, json.RawMessage(`{"task_id":"missing-task"}`))
	if !res.IsError || res.Output != `unknown subagent "missing-task"; call task_list to see your subagents` {
		t.Fatalf("not found result = %+v", res)
	}
}

func TestSubagentToolsRequireServiceAndCaller(t *testing.T) {
	task, err := NewTaskTool(func() []SubagentAgent {
		return []SubagentAgent{{Name: "general", Description: "General-purpose agent."}}
	}, taskTestMaxDepth)
	if err != nil {
		t.Fatal(err)
	}
	svc := &fakeSubagentService{
		scheduleResult: ScheduleSubagentResult{ID: "task-1", Status: SubagentRunning, Workdir: "/repo", Shell: "auto", Model: "p/m", Depth: 1, MaxDepth: 1},
		stopResult:     true,
		inspectResult:  SubagentInspection{ID: "task-1", Status: SubagentIdle, Idle: &SubagentIdleState{}},
	}
	tools := []struct {
		name string
		tool Tool
		raw  string
	}{
		{"task_create", task, `{"description":"work","prompt":"do it"}`},
		{"task_send", NewSendTool(), `{"task_id":"task-1","message":"hi"}`},
		{"task_stop", NewStopTool(), `{"task_id":"task-1"}`},
		{"task_list", NewListTool(), `{}`},
		{"task_inspect", NewInspectTool(), `{"task_id":"task-1"}`},
		{"task_wait", NewWaitTool(), `{"task_ids":["task-1"]}`},
	}
	contexts := []struct {
		name string
		ctx  context.Context
	}{
		{"no service or caller", context.Background()},
		{"no service", WithCallerSessionID(context.Background(), "parent-1")},
		{"no caller", WithSubagentService(context.Background(), svc)},
		{"blank caller", WithCallerSessionID(WithSubagentService(context.Background(), svc), "   ")},
	}
	for _, tc := range tools {
		for _, cc := range contexts {
			t.Run(tc.name+"/"+cc.name, func(t *testing.T) {
				res := tc.tool.Execute(cc.ctx, json.RawMessage(tc.raw))
				if !res.IsError || res.Output != "subagents are not available" {
					t.Fatalf("result = %+v", res)
				}
			})
		}
	}
	if svc.callCount() != 0 {
		t.Fatalf("unavailable context called service %d times", svc.callCount())
	}
}

func TestInspectToolFormatsTraceAndPaginatedOutput(t *testing.T) {
	inspect := NewInspectTool()
	svc := &fakeSubagentService{
		inspectResult: SubagentInspection{
			ID:     "task-1",
			Agent:  "coder",
			Title:  "Run suite",
			Status: SubagentRunning,
			Running: &SubagentRunningState{
				Step:     2,
				MaxSteps: 10,
				InFlight: &SubagentToolInFlight{
					Tool:      "shell",
					Arguments: `{"command":"sleep 20"}`,
					StartedAt: time.Now().Add(-3 * time.Second),
				},
				Trace: []SubagentTraceEntry{
					{Step: 1, Tool: "read", Arguments: `{"path":"a.go"}`, Outcome: "ok", DurationMs: 12, Snippet: "package main"},
				},
			},
			Output: &SubagentOutputSlice{
				Content:    "hello world",
				TotalBytes: 25,
				Offset:     0,
				Returned:   11,
				HasMore:    true,
			},
		},
	}
	ctx := withSubagentTestContext(svc, "parent-1")

	res := inspect.Execute(ctx, json.RawMessage(`{"task_id":"task-1","output_offset":0,"output_limit":11}`))
	if res.IsError {
		t.Fatalf("unexpected error: %+v", res)
	}
	if len(svc.inspectCalls) != 1 || !svc.inspectCalls[0].opts.IncludeOutput || svc.inspectCalls[0].opts.OutputLimit != 11 {
		t.Fatalf("inspect call opts = %+v", svc.inspectCalls)
	}
	for _, want := range []string{
		`in_flight: shell {"command":"sleep 20"} (elapsed 3s)`,
		`recent_trace:`,
		`  - step 1: read {"path":"a.go"} -> ok (12ms): package main`,
		"output_bytes: 25",
		"output_offset: 0",
		"output_returned: 11",
		"output_more: true",
		"hello world",
		`[Output truncated; showing bytes 0..11 of 25. Call task_inspect with task_id="task-1", include_output=true, output_offset=11 to read more.]`,
	} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("expected %q in inspect output:\n%s", want, res.Output)
		}
	}

	prevCalls := len(svc.inspectCalls)
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{`{"task_id":"task-1","output_offset":-1}`, "output_offset must be >= 0"},
		{`{"task_id":"task-1","output_limit":0}`, "output_limit must be > 0"},
		{`{"task_id":"task-1","output_limit":999999}`, "output_limit must be <= 65536"},
	} {
		r := inspect.Execute(ctx, json.RawMessage(tc.raw))
		if !r.IsError || r.Output != tc.want {
			t.Fatalf("raw %s => %+v, want error %q", tc.raw, r, tc.want)
		}
	}
	if len(svc.inspectCalls) != prevCalls {
		t.Fatalf("validation errors called service %d times", len(svc.inspectCalls)-prevCalls)
	}
}

func TestWaitToolValidatesAndFormatsResults(t *testing.T) {
	wait := NewWaitTool()
	svc := &fakeSubagentService{}
	ctx := withSubagentTestContext(svc, "parent-1")

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{`{}`, "task_ids is required"},
		{`{"task_ids":[]}`, "task_ids is required"},
		{`{"task_ids":["task-1","  "]}`, "task_ids must not contain empty values"},
		{`{"task_ids":["task-1"],"mode":"first"}`, `invalid mode "first"; allowed: any, all`},
		{`{"task_ids":["task-1"],"timeout_seconds":0}`, "timeout_seconds must be between 1 and 600"},
		{`{"task_ids":["task-1"],"timeout_seconds":601}`, "timeout_seconds must be between 1 and 600"},
		{`{"task_ids":["task-1"],"extra":true}`, `invalid arguments: unknown field "extra" (allowed: task_ids, mode, timeout_seconds)`},
	} {
		res := wait.Execute(ctx, json.RawMessage(tc.raw))
		if !res.IsError || res.Output != tc.want {
			t.Fatalf("raw %s => %+v, want error %q", tc.raw, res, tc.want)
		}
	}
	if len(svc.waitCalls) != 0 {
		t.Fatalf("validation errors called service %d times", len(svc.waitCalls))
	}

	svc.waitResult = WaitSubagentsResult{
		Mode:     WaitModeAll,
		TimedOut: false,
		Items: []SubagentWaitItem{{
			Inspection: SubagentInspection{ID: "task-1", Agent: "general", Title: "Work", Status: SubagentIdle, Idle: &SubagentIdleState{}},
			Settled:    true,
			Status:     "completed",
			Output:     &SubagentOutputSlice{Content: "done!", TotalBytes: 5, Offset: 0, Returned: 5, HasMore: false},
		}},
	}
	res := wait.Execute(ctx, json.RawMessage(`{"task_ids":[" task-1 ","task-1"],"mode":"all","timeout_seconds":15}`))
	if res.IsError {
		t.Fatalf("unexpected error: %+v", res)
	}
	if len(svc.waitCalls) != 1 || len(svc.waitCalls[0].req.TaskIDs) != 1 || svc.waitCalls[0].req.TaskIDs[0] != "task-1" || svc.waitCalls[0].req.Mode != WaitModeAll || svc.waitCalls[0].req.Timeout != 15*time.Second {
		t.Fatalf("wait call = %+v", svc.waitCalls)
	}
	if !strings.Contains(res.Output, "timed_out: false") || !strings.Contains(res.Output, "result_status: completed") || !strings.Contains(res.Output, "done!") {
		t.Fatalf("unexpected wait output:\n%s", res.Output)
	}

	svc.waitResult = WaitSubagentsResult{
		Mode:     WaitModeAny,
		TimedOut: true,
		Items: []SubagentWaitItem{{
			Inspection: SubagentInspection{
				ID:      "task-1",
				Agent:   "general",
				Title:   "Slow",
				Status:  SubagentRunning,
				Running: &SubagentRunningState{Step: 1, MaxSteps: 5, InFlight: &SubagentToolInFlight{Tool: "shell", Arguments: `{"command":"sleep 20"}`}},
			},
			Settled: false,
		}},
	}
	res = wait.Execute(ctx, json.RawMessage(`{"task_ids":["task-1"],"timeout_seconds":5}`))
	if res.IsError || !strings.Contains(res.Output, "timed_out: true") || !strings.Contains(res.Output, "[Wait timed out after 5s]") || !strings.Contains(res.Output, "in_flight: shell") {
		t.Fatalf("unexpected timeout output: %+v", res)
	}

	svc.waitResult = WaitSubagentsResult{
		Mode:     WaitModeAll,
		TimedOut: true,
		Items: []SubagentWaitItem{{
			Inspection: SubagentInspection{
				ID:     "task-2",
				Agent:  "general",
				Title:  "Done",
				Status: SubagentIdle,
				Idle:   &SubagentIdleState{LastStatus: "failed", OutputBytes: 12},
			},
			Settled: true,
		}},
	}
	res = wait.Execute(ctx, json.RawMessage(`{"task_ids":["task-2"],"timeout_seconds":5}`))
	if res.IsError || !strings.Contains(res.Output, "timed_out: true") || !strings.Contains(res.Output, "last_status: failed") || !strings.Contains(res.Output, "output_bytes: 12") || strings.Contains(res.Output, "\nlast:") || strings.Contains(res.Output, "last_error:") || strings.Contains(res.Output, "result_status:") {
		t.Fatalf("metadata-only timeout output leaked content or result fields: %+v", res)
	}

	svc.waitErr = context.Canceled
	res = wait.Execute(ctx, json.RawMessage(`{"task_ids":["task-1"]}`))
	if !res.IsError || res.Output != "[Wait cancelled]" {
		t.Fatalf("cancel result = %+v", res)
	}
}
