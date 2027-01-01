package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

func TestWaitSubagentsAnyAndAllModesWithDeduplication(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}}, tool.NewInspectTool())
	p := h.providers["p"]
	parent := h.createSession(t, "local")

	releaseA := make(chan struct{})
	releaseB := make(chan struct{})
	parentStarted := make(chan struct{})
	parentGate := newReleaseGate(t)
	parentResumed := make(chan struct{}, 1)
	var childA, childB string
	var mu sync.Mutex
	parentCalls := 0

	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if req.SessionID == parent.ID {
			if strings.HasPrefix(lastUserContent(req), "<subagent-result") {
				select {
				case parentResumed <- struct{}{}:
				default:
				}
				return respond(ctx, textReply("unexpected parent resume", llm.Usage{}), onDelta)
			}
			mu.Lock()
			parentCalls++
			call := parentCalls
			mu.Unlock()
			switch call {
			case 1:
				close(parentStarted)
				parentGate.wait()
				return respond(ctx, reply{tools: []llm.ToolCall{
					{ID: "inspect_a", Name: "task_inspect", Arguments: fmt.Sprintf(`{"task_id":%q,"include_output":true}`, childA)},
					{ID: "inspect_b", Name: "task_inspect", Arguments: fmt.Sprintf(`{"task_id":%q,"include_output":true}`, childB)},
				}}, onDelta)
			case 2:
				return respond(ctx, textReply("parent done", llm.Usage{}), onDelta)
			default:
				return llm.ChatResponse{}, errors.New("unexpected parent call")
			}
		}
		prompt := lastUserContent(req)
		if strings.Contains(prompt, "task-A") {
			select {
			case <-releaseA:
				return respond(ctx, textReply("result from A", llm.Usage{}), onDelta)
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
		}
		select {
		case <-releaseB:
			return respond(ctx, textReply("result from B", llm.Usage{}), onDelta)
		case <-ctx.Done():
			return llm.ChatResponse{}, ctx.Err()
		}
	})

	held := startChat(h, parent.ID, "hold parent")
	awaitSignal(t, parentStarted)
	childA = scheduleSubagent(t, h, parent.ID, "Task A", "run task-A")
	childB = scheduleSubagent(t, h, parent.ID, "Task B", "run task-B")
	awaitChildStatus(t, h, parent.ID, childA, tool.SubagentRunning)
	awaitChildStatus(t, h, parent.ID, childB, tool.SubagentRunning)

	anyCh := make(chan tool.WaitSubagentsResult, 1)
	errCh := make(chan error, 1)
	go func() {
		res, waitErr := h.rt.WaitSubagents(context.Background(), parent.ID, tool.WaitSubagentsRequest{
			TaskIDs: []string{childA, childB},
			Mode:    tool.WaitModeAny,
			Timeout: 5 * time.Second,
		})
		if waitErr != nil {
			errCh <- waitErr
			return
		}
		anyCh <- res
	}()

	close(releaseA)
	var anyRes tool.WaitSubagentsResult
	select {
	case waitErr := <-errCh:
		t.Fatalf("WaitSubagents(any) failed: %v", waitErr)
	case anyRes = <-anyCh:
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for WaitSubagents(any)")
	}
	if anyRes.TimedOut || len(anyRes.Items) != 2 {
		t.Fatalf("unexpected any result: %+v", anyRes)
	}
	if !anyRes.Items[0].Settled || anyRes.Items[0].Output == nil || anyRes.Items[0].Output.Content != "result from A" {
		t.Fatalf("childA wait item mismatch: %+v", anyRes.Items[0])
	}
	if anyRes.Items[1].Settled {
		t.Fatalf("childB should still be running: %+v", anyRes.Items[1])
	}
	if len(anyRes.Items[0].Inspection.Consumed) != 1 || anyRes.Items[0].Inspection.Consumed[0].ChildID != childA {
		t.Fatalf("settled child result must carry its consumption ref, got %+v", anyRes.Items[0].Inspection.Consumed)
	}

	allCh := make(chan tool.WaitSubagentsResult, 1)
	go func() {
		res, waitErr := h.rt.WaitSubagents(context.Background(), parent.ID, tool.WaitSubagentsRequest{
			TaskIDs: []string{childA, childB},
			Mode:    tool.WaitModeAll,
			Timeout: 5 * time.Second,
		})
		if waitErr != nil {
			errCh <- waitErr
			return
		}
		allCh <- res
	}()

	close(releaseB)
	var allRes tool.WaitSubagentsResult
	select {
	case waitErr := <-errCh:
		t.Fatalf("WaitSubagents(all) failed: %v", waitErr)
	case allRes = <-allCh:
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for WaitSubagents(all)")
	}
	if allRes.TimedOut || !allRes.Items[0].Settled || !allRes.Items[1].Settled {
		t.Fatalf("unexpected all result: %+v", allRes)
	}
	if allRes.Items[1].Output == nil || allRes.Items[1].Output.Content != "result from B" {
		t.Fatalf("childB output mismatch: %+v", allRes.Items[1])
	}

	parentGate.release()
	outcome := await(t, "held parent chat", held)
	if outcome.err != nil {
		t.Fatalf("held parent chat failed: %v", outcome.err)
	}

	select {
	case <-parentResumed:
		t.Fatal("parent must not resume after wait results are consumed")
	case <-time.After(150 * time.Millisecond):
	}
	if entries := sessionNotificationEntries(t, h, parent.ID); len(entries) != 0 {
		t.Fatalf("expected 0 async notifications after wait deduplication, got %d", len(entries))
	}
	detail, err := h.rt.GetSession(parent.ID)
	if err != nil {
		t.Fatalf("get parent: %v", err)
	}
	var toolOutputs []string
	for _, entry := range detail.Messages {
		if entry.Role == llm.RoleTool && entry.ToolName == "task_inspect" {
			toolOutputs = append(toolOutputs, entry.Content)
		}
	}
	if len(toolOutputs) != 2 || !strings.Contains(toolOutputs[0], "result from A") || !strings.Contains(toolOutputs[1], "result from B") {
		t.Fatalf("parent inspect tool results must render both settled children, got %+v", toolOutputs)
	}
}

func TestWaitSubagentsTimeoutReturnsLiveProgressAndTrace(t *testing.T) {
	cfg := subagentTestConfig(1)
	var mu sync.Mutex
	step := 0
	p := &scriptedProvider{}
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if len(req.Messages) == 0 || !strings.Contains(req.Messages[0].Content, "<subagent") {
			return respond(ctx, textReply("parent ok", llm.Usage{}), onDelta)
		}
		mu.Lock()
		step++
		cur := step
		mu.Unlock()
		switch cur {
		case 1:
			return respond(ctx, reply{tools: []llm.ToolCall{{
				ID:        "tc_1",
				Name:      "read",
				Arguments: `{"label":"first"}`,
			}}}, onDelta)
		case 2:
			return respond(ctx, reply{tools: []llm.ToolCall{{
				ID:        "tc_2",
				Name:      "read",
				Arguments: `{"label":"second-blocking"}`,
			}}}, onDelta)
		default:
			return respond(ctx, textReply("all steps done", llm.Usage{}), onDelta)
		}
	})

	fastDone := false
	stepTool := &stepBlockingTool{
		name:          "read",
		secondStarted: make(chan struct{}, 1),
		releaseSecond: make(chan struct{}),
		isFirst: func() bool {
			mu.Lock()
			defer mu.Unlock()
			if !fastDone {
				fastDone = true
				return true
			}
			return false
		},
	}
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": p}, stepTool)
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "Multi-step child", "do work")

	select {
	case <-stepTool.secondStarted:
	case <-time.After(awaitTimeout):
		t.Fatal("second tool call did not start")
	}

	waitRes, err := h.rt.WaitSubagents(context.Background(), parent.ID, tool.WaitSubagentsRequest{
		TaskIDs: []string{childID},
		Mode:    tool.WaitModeAll,
		Timeout: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("WaitSubagents timeout error: %v", err)
	}
	if !waitRes.TimedOut || len(waitRes.Items) != 1 || waitRes.Items[0].Settled {
		t.Fatalf("expected timeout snapshot for running child, got %+v", waitRes)
	}
	running := waitRes.Items[0].Inspection.Running
	if running == nil || running.InFlight == nil || running.InFlight.Tool != "read" || !strings.Contains(running.InFlight.Arguments, "second-blocking") {
		t.Fatalf("expected in-flight read tool in timeout snapshot, got %+v", running)
	}
	if len(running.Trace) != 1 || running.Trace[0].Tool != "read" || running.Trace[0].Outcome != "ok" || !strings.Contains(running.Trace[0].Snippet, "first output") {
		t.Fatalf("expected completed first step in trace, got %+v", running.Trace)
	}

	close(stepTool.releaseSecond)
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
}

type stepBlockingTool struct {
	name          string
	isFirst       func() bool
	secondStarted chan struct{}
	releaseSecond chan struct{}
}

func (s *stepBlockingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        s.name,
		Description: "Test tool whose first call returns immediately and second blocks.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"label": map[string]any{"type": "string", "description": "label"},
			},
		},
	}
}

func (s *stepBlockingTool) Execute(ctx context.Context, _ json.RawMessage) tool.Result {
	if s.isFirst() {
		return tool.Result{Output: "first output"}
	}
	select {
	case s.secondStarted <- struct{}{}:
	default:
	}
	select {
	case <-s.releaseSecond:
		return tool.Result{Output: "second output"}
	case <-ctx.Done():
		return tool.Result{Output: "[cancelled]", IsError: true}
	}
}

func TestWaitSubagentsContextCancellation(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	parent := h.createSession(t, "local")

	release := make(chan struct{})
	defer close(release)
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		select {
		case <-release:
			return respond(ctx, textReply("done", llm.Usage{}), onDelta)
		case <-ctx.Done():
			return llm.ChatResponse{}, ctx.Err()
		}
	})

	childID := scheduleSubagent(t, h, parent.ID, "Blocked", "wait forever")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentRunning)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := h.rt.WaitSubagents(ctx, parent.ID, tool.WaitSubagentsRequest{
			TaskIDs: []string{childID},
			Mode:    tool.WaitModeAll,
			Timeout: 30 * time.Second,
		})
		errCh <- err
	}()

	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("WaitSubagents did not unblock on context cancellation")
	}
}

func TestInspectSubagentReconstructsTraceAfterRestartAndPaginatesLargeOutput(t *testing.T) {
	cfg := subagentTestConfig(1)

	var fullBuilder strings.Builder
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&fullBuilder, "line-%03d: 한글데이터-payload\n", i)
	}
	fullOutput := fullBuilder.String()
	if len(fullOutput) <= notificationMaxBytes*2 {
		t.Fatalf("expected test output > 2x notification limit, got %d bytes", len(fullOutput))
	}

	var mu sync.Mutex
	childStep := 0
	p := &scriptedProvider{}
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if len(req.Messages) == 0 || !strings.Contains(req.Messages[0].Content, "<subagent") {
			return respond(ctx, textReply("parent resumed", llm.Usage{}), onDelta)
		}
		mu.Lock()
		childStep++
		cur := childStep
		mu.Unlock()
		if cur == 1 {
			return respond(ctx, reply{tools: []llm.ToolCall{{
				ID:        "tc_read_1",
				Name:      "read",
				Arguments: `{"path":"README.md"}`,
			}}}, onDelta)
		}
		return respond(ctx, textReply(fullOutput, llm.Usage{}), onDelta)
	})

	readTool := &staticResultTool{name: "read", output: "readme contents"}
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": p}, readTool)
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "Large output child", "produce large output")

	waitForCondition(t, "truncated notification delivered", func() bool {
		return len(sessionNotificationEntries(t, h, parent.ID)) == 1
	})
	notif := sessionNotificationEntries(t, h, parent.ID)[0]
	if notif.SubagentResult == nil || !notif.SubagentResult.Truncated || notif.SubagentResult.OutputBytes != len(fullOutput) {
		t.Fatalf("unexpected notification metadata: %+v", notif.SubagentResult)
	}
	if !strings.Contains(notif.SubagentResult.Content, "Call task_inspect with task_id=") || !strings.Contains(notif.SubagentResult.Content, fmt.Sprintf("%d bytes total", len(fullOutput))) {
		t.Fatalf("notification truncation hint missing task_inspect or byte count: %q", notif.SubagentResult.Content)
	}

	h.rt.Close()
	restarted := restartSubagentHarness(t, h)

	var reassembled strings.Builder
	offset := 0
	const chunkLimit = 1024
	var firstInspection tool.SubagentInspection
	for pages := 0; pages < 20; pages++ {
		insp, err := restarted.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{
			IncludeOutput: true,
			OutputOffset:  offset,
			OutputLimit:   chunkLimit,
		})
		if err != nil {
			t.Fatalf("InspectSubagent(offset=%d): %v", offset, err)
		}
		if pages == 0 {
			firstInspection = insp
		}
		if insp.Output == nil {
			t.Fatalf("expected non-nil Output on page %d", pages)
		}
		if !utf8.ValidString(insp.Output.Content) {
			t.Fatalf("page %d returned invalid UTF-8", pages)
		}
		if insp.Output.TotalBytes != len(fullOutput) {
			t.Fatalf("page %d TotalBytes = %d, want %d", pages, insp.Output.TotalBytes, len(fullOutput))
		}
		reassembled.WriteString(insp.Output.Content)
		if !insp.Output.HasMore {
			break
		}
		nextOffset := insp.Output.Offset + insp.Output.Returned
		if nextOffset <= offset {
			t.Fatalf("pagination stalled at offset %d", offset)
		}
		offset = nextOffset
	}
	if reassembled.String() != fullOutput {
		t.Fatalf("paginated output mismatch: got %d bytes, want %d bytes", reassembled.Len(), len(fullOutput))
	}
	if firstInspection.Idle == nil || len(firstInspection.Idle.Trace) != 1 {
		t.Fatalf("expected reconstructed trace after restart, got %+v", firstInspection.Idle)
	}
	tr := firstInspection.Idle.Trace[0]
	if tr.Tool != "read" || tr.Outcome != "ok" || !strings.Contains(tr.Arguments, "README.md") || !strings.Contains(tr.Snippet, "readme contents") {
		t.Fatalf("unexpected reconstructed trace entry: %+v", tr)
	}
}

type staticResultTool struct {
	name   string
	output string
}

func (s *staticResultTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        s.name,
		Description: "Static test tool.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "path"},
			},
		},
	}
}

func (s *staticResultTool) Execute(_ context.Context, _ json.RawMessage) tool.Result {
	return tool.Result{Output: s.output}
}

func TestWaitSubagentsTimeoutSnapshotIsMetadataOnlyAndNonConsuming(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	parent := h.createSession(t, "local")
	parentStarted := make(chan struct{})
	var parentOnce sync.Once
	releaseBlock := make(chan struct{})
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if req.SessionID == parent.ID {
			if strings.HasPrefix(lastUserContent(req), "<subagent-result") {
				return respond(ctx, textReply("parent resume", llm.Usage{}), onDelta)
			}
			parentOnce.Do(func() { close(parentStarted) })
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		switch lastUserContent(req) {
		case "fail":
			return llm.ChatResponse{}, errors.New("boom failure payload")
		case "block":
			select {
			case <-releaseBlock:
				return respond(ctx, textReply("blocked done", llm.Usage{}), onDelta)
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
		default:
			return llm.ChatResponse{}, errors.New("unexpected prompt")
		}
	})
	held := startChat(h, parent.ID, "hold parent")
	awaitSignal(t, parentStarted)
	failedID := scheduleSubagent(t, h, parent.ID, "fail quick", "fail")
	blockedID := scheduleSubagent(t, h, parent.ID, "block slow", "block")
	awaitChildStatus(t, h, parent.ID, blockedID, tool.SubagentRunning)
	fullInspection := awaitChildStatus(t, h, parent.ID, failedID, tool.SubagentIdle)
	if fullInspection.Idle == nil || fullInspection.Idle.Last == "" || fullInspection.Idle.LastError == "" {
		t.Fatalf("normal inspection must project content and error: %+v", fullInspection.Idle)
	}

	waitRes, err := h.rt.WaitSubagents(context.Background(), parent.ID, tool.WaitSubagentsRequest{
		TaskIDs: []string{failedID, blockedID},
		Mode:    tool.WaitModeAll,
		Timeout: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("WaitSubagents timeout: %v", err)
	}
	if !waitRes.TimedOut || len(waitRes.Items) != 2 {
		t.Fatalf("expected timed-out snapshot for both children, got %+v", waitRes)
	}
	settled := waitRes.Items[0]
	if !settled.Settled || settled.Status != string(store.SubagentStatusFailed) {
		t.Fatalf("expected settled failed child metadata, got %+v", settled)
	}
	if settled.Inspection.Idle == nil || settled.Inspection.Idle.LastStatus != string(store.SubagentStatusFailed) {
		t.Fatalf("expected idle status metadata, got %+v", settled.Inspection)
	}
	if settled.Inspection.Idle.Last != "" || settled.Inspection.Idle.LastError != "" {
		t.Fatalf("timeout snapshot must omit idle content and error text: %+v", settled.Inspection.Idle)
	}
	if settled.Inspection.Idle.OutputBytes == 0 || len(settled.Inspection.Consumed) != 0 || settled.Output != nil {
		t.Fatalf("timeout snapshot must be metadata-only and non-consuming: %+v", settled)
	}
	if waitRes.Items[1].Settled || waitRes.Items[1].Inspection.Running == nil {
		t.Fatalf("expected running child snapshot, got %+v", waitRes.Items[1])
	}

	insp, err := h.rt.InspectSubagent(context.Background(), parent.ID, failedID, tool.InspectSubagentOptions{IncludeOutput: true})
	if err != nil {
		t.Fatalf("InspectSubagent after timeout: %v", err)
	}
	if insp.Idle == nil || insp.Idle.Last == "" || insp.Idle.LastError == "" || insp.Output == nil || !strings.Contains(insp.Output.Content, "boom failure payload") {
		t.Fatalf("timeout snapshot must not consume or hide the result from explicit inspection: %+v", insp)
	}
	if len(insp.Consumed) == 0 {
		t.Fatalf("explicit output inspection must still return consumption refs after a timeout snapshot: %+v", insp)
	}

	if _, err := h.rt.CancelSession(parent.ID); err != nil {
		t.Fatalf("cancel held parent: %v", err)
	}
	close(releaseBlock)
	outcome := await(t, "held parent chat", held)
	if outcome.err == nil {
		t.Fatal("cancelled held parent must finish with an error")
	}
}
