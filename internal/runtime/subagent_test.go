package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

func subagentTestConfig(concurrency int) store.Config {
	cfg := testConfig()
	cfg.Agent.Subagents.Concurrency = concurrency
	return cfg
}

func TestSubagentDefaultConcurrencyAndQueuedInspection(t *testing.T) {
	cfg := subagentTestConfig(0)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan string, 10)
	release := newReleaseGate(t)
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "<subagent-result") {
			return respond(ctx, textReply("parent resume done", llm.Usage{}), onDelta)
		}
		started <- last
		select {
		case <-release.ch:
		case <-ctx.Done():
			return llm.ChatResponse{}, ctx.Err()
		}
		return respond(ctx, textReply("result for "+last, llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	children := make([]string, 0, 6)
	for i := 1; i <= 6; i++ {
		children = append(children, scheduleSubagent(t, h, parent.ID, "task", "task-"+string(rune('0'+i))))
	}
	startedFirst := make([]string, 0, 5)
	for len(startedFirst) < 5 {
		select {
		case got := <-started:
			startedFirst = append(startedFirst, got)
		case <-time.After(awaitTimeout):
			t.Fatalf("timed out waiting for the initial concurrent batch, got %v", startedFirst)
		}
	}
	slices.Sort(startedFirst)
	if got := strings.Join(startedFirst, ","); got != "task-1,task-2,task-3,task-4,task-5" {
		t.Fatalf("expected the first queued batch to fill all five slots, got %s", got)
	}
	select {
	case got := <-started:
		t.Fatalf("task beyond the default concurrency limit started early: %q", got)
	case <-time.After(100 * time.Millisecond):
	}
	inspection := awaitChildStatus(t, h, parent.ID, children[5], tool.SubagentQueued)
	if inspection.Queued == nil || inspection.Running != nil || inspection.Idle != nil {
		t.Fatalf("queued inspection must populate only Queued: %+v", inspection)
	}
	if inspection.Queued.Position != 1 || inspection.Queued.Ahead != 0 || inspection.Queued.Running != 5 || inspection.Queued.Concurrency != 5 || inspection.Queued.Since.IsZero() {
		t.Fatalf("unexpected queued inspection: %+v", inspection.Queued)
	}
	running := awaitChildStatus(t, h, parent.ID, children[0], tool.SubagentRunning)
	if running.Running == nil || running.Queued != nil || running.Idle != nil {
		t.Fatalf("running inspection must populate only Running: %+v", running)
	}
	if running.Running.Step != 1 || running.Running.MaxSteps != 5 || running.Running.StartedAt.IsZero() || running.Running.PendingMessages != 0 {
		t.Fatalf("unexpected running inspection: %+v", running.Running)
	}
	summary, err := h.rt.ListSubagents(context.Background(), parent.ID)
	if err != nil {
		t.Fatalf("list subagents: %v", err)
	}
	if len(summary.Subagents) != 6 || summary.Capacity.Active != 5 || summary.Capacity.Concurrency != 5 || summary.Capacity.Queued != 1 {
		t.Fatalf("expected 6 subagent summaries with one queued, got %+v", summary)
	}
	release.release()
	for _, childID := range children {
		awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	}
}

func TestSubagentConcurrencyReloadIncreasesAndDecreases(t *testing.T) {
	t.Run("increase starts queued work", func(t *testing.T) {
		cfg := subagentTestConfig(1)
		h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		p := h.providers["p"]
		started := make(chan string, 4)
		release := newReleaseGate(t)
		p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			last := lastUserContent(req)
			if strings.HasPrefix(last, "<subagent-result") {
				return respond(ctx, textReply("parent resume done", llm.Usage{}), onDelta)
			}
			started <- last
			select {
			case <-release.ch:
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
			return respond(ctx, textReply("done "+last, llm.Usage{}), onDelta)
		})
		parent := h.createSession(t, "local")
		first := scheduleSubagent(t, h, parent.ID, "first", "first")
		second := scheduleSubagent(t, h, parent.ID, "second", "second")
		select {
		case got := <-started:
			if got != "first" {
				t.Fatalf("expected first task to start, got %q", got)
			}
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for first task")
		}
		awaitChildStatus(t, h, parent.ID, second, tool.SubagentQueued)
		reloaded := cfg
		reloaded.Agent.Subagents.Concurrency = 2
		writeReloadedConfig(t, h, reloaded, 2*time.Second)
		select {
		case got := <-started:
			if got != "second" {
				t.Fatalf("expected second task after reload, got %q", got)
			}
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for increased concurrency to start queued task")
		}
		inspection := awaitChildStatus(t, h, parent.ID, first, tool.SubagentRunning)
		if inspection.Running == nil {
			t.Fatalf("expected first task running: %+v", inspection)
		}
		info := awaitChildStatus(t, h, parent.ID, second, tool.SubagentRunning)
		if info.Running == nil {
			t.Fatalf("expected second task running after reload: %+v", info)
		}
		release.release()
		awaitChildStatus(t, h, parent.ID, first, tool.SubagentIdle)
		awaitChildStatus(t, h, parent.ID, second, tool.SubagentIdle)
	})

	t.Run("decrease applies to later dispatches", func(t *testing.T) {
		cfg := subagentTestConfig(2)
		h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		p := h.providers["p"]
		started := make(chan string, 6)
		var mu sync.Mutex
		gates := map[string]chan struct{}{"one": make(chan struct{}), "two": make(chan struct{}), "three": make(chan struct{})}
		release := func(name string) {
			mu.Lock()
			gate := gates[name]
			mu.Unlock()
			close(gate)
		}
		p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			last := lastUserContent(req)
			if strings.HasPrefix(last, "<subagent-result") {
				return respond(ctx, textReply("parent resume done", llm.Usage{}), onDelta)
			}
			started <- last
			mu.Lock()
			gate := gates[last]
			mu.Unlock()
			if gate == nil {
				return llm.ChatResponse{}, errors.New("unexpected child prompt " + last)
			}
			select {
			case <-gate:
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
			return respond(ctx, textReply("done "+last, llm.Usage{}), onDelta)
		})
		parent := h.createSession(t, "local")
		one := scheduleSubagent(t, h, parent.ID, "one", "one")
		two := scheduleSubagent(t, h, parent.ID, "two", "two")
		three := scheduleSubagent(t, h, parent.ID, "three", "three")
		seen := make(map[string]bool)
		for len(seen) < 2 {
			select {
			case got := <-started:
				seen[got] = true
			case <-time.After(awaitTimeout):
				t.Fatal("timed out waiting for the initial concurrent pair")
			}
		}
		awaitChildStatus(t, h, parent.ID, three, tool.SubagentQueued)
		reloaded := cfg
		reloaded.Agent.Subagents.Concurrency = 1
		writeReloadedConfig(t, h, reloaded, 2*time.Second)
		release("one")
		awaitChildStatus(t, h, parent.ID, one, tool.SubagentIdle)
		select {
		case got := <-started:
			t.Fatalf("third task must not start while another job still occupies the single slot, got %q", got)
		case <-time.After(150 * time.Millisecond):
		}
		release("two")
		awaitChildStatus(t, h, parent.ID, two, tool.SubagentIdle)
		select {
		case got := <-started:
			if got != "three" {
				t.Fatalf("expected third task to start after both earlier jobs finished, got %q", got)
			}
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for third task")
		}
		release("three")
		awaitChildStatus(t, h, parent.ID, three, tool.SubagentIdle)
	})
}

func TestSubagentLiveActivityInspectionAndStop(t *testing.T) {
	cfg := subagentTestConfig(1)
	blockStarted := make(chan struct{}, 1)
	blockTool := &testStubTool{
		name: "shell",
		execute: func(ctx context.Context, _ json.RawMessage) tool.Result {
			select {
			case blockStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return tool.Result{Output: "cancelled", IsError: true}
		},
	}
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}}, blockTool)
	p := h.providers["p"]
	longDelta := strings.Repeat("가", 300) + "LATEST-END"
	longArgument := `{"command":"` + strings.Repeat("나", 300) + `"}`
	childCalls := 0
	p.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		childCalls++
		if childCalls == 1 {
			onDelta(llm.StreamDelta{Content: longDelta})
			return respond(ctx, toolReply("tc-live", "shell", longArgument, llm.Usage{TotalTokens: 7}), onDelta)
		}
		return respond(ctx, textReply("unexpected", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "live task", "run live tool")
	awaitSignal(t, blockStarted)
	inspection := awaitChildStatus(t, h, parent.ID, childID, tool.SubagentRunning)
	running := inspection.Running
	if running == nil || running.Step != 1 || running.MaxSteps != 5 || running.StartedAt.IsZero() {
		t.Fatalf("unexpected live inspection before follow-up: %+v", inspection)
	}
	if !strings.HasPrefix(running.Activity, "tool shell:") || len(running.Activity) > liveActivityMaxBytes || !utf8.ValidString(running.Activity) {
		t.Fatalf("unexpected bounded tool activity: %q len=%d", running.Activity, len(running.Activity))
	}
	if len(running.Latest) > liveLatestMaxBytes || !utf8.ValidString(running.Latest) || !strings.HasSuffix(running.Latest, "LATEST-END") {
		t.Fatalf("unexpected bounded latest update: %q len=%d", running.Latest, len(running.Latest))
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "pending follow-up"); err != nil {
		t.Fatalf("send follow-up while running: %v", err)
	}
	inspection = awaitChildStatus(t, h, parent.ID, childID, tool.SubagentRunning)
	if inspection.Running.PendingMessages != 1 {
		t.Fatalf("expected one pending message, got %+v", inspection.Running)
	}
	stopped, err := h.rt.StopSubagent(context.Background(), parent.ID, childID)
	if err != nil || !stopped {
		t.Fatalf("stop running child: stopped=%v err=%v", stopped, err)
	}
	idle := awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	if idle.Idle == nil || idle.Queued != nil || idle.Running != nil {
		t.Fatalf("stopped child must inspect idle: %+v", idle)
	}
	time.Sleep(100 * time.Millisecond)
	if got := p.requestCount(); got != 1 {
		t.Fatalf("stopped child mailbox must not run, provider calls=%d", got)
	}
	if entries := sessionNotificationEntries(t, h, parent.ID); len(entries) != 0 {
		t.Fatalf("stopped child must not notify parent, got %+v", entries)
	}
}

func TestSubagentSendMailboxOrderingAndSettleNotification(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan string, 10)
	var mu sync.Mutex
	gates := map[string]chan struct{}{
		"first":  make(chan struct{}),
		"second": make(chan struct{}),
		"third":  make(chan struct{}),
	}
	parentResumeCalls := 0
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "<subagent-result") {
			mu.Lock()
			parentResumeCalls++
			mu.Unlock()
			return respond(ctx, textReply("parent resume done", llm.Usage{}), onDelta)
		}
		started <- last
		mu.Lock()
		gate := gates[last]
		mu.Unlock()
		if gate == nil {
			return llm.ChatResponse{}, errors.New("unexpected child prompt " + last)
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return llm.ChatResponse{}, ctx.Err()
		}
		return respond(ctx, textReply(last+" done", llm.Usage{TotalTokens: 5}), onDelta)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "mailbox task", "first")
	select {
	case got := <-started:
		if got != "first" {
			t.Fatalf("expected first prompt to start, got %q", got)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for first prompt")
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "second"); err != nil {
		t.Fatalf("send second: %v", err)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "third"); err != nil {
		t.Fatalf("send third: %v", err)
	}
	running := awaitChildStatus(t, h, parent.ID, childID, tool.SubagentRunning)
	if running.Running.PendingMessages != 2 {
		t.Fatalf("expected two pending mailbox messages, got %+v", running.Running)
	}
	select {
	case got := <-started:
		t.Fatalf("mailbox message started before the running turn settled: %q", got)
	case <-time.After(100 * time.Millisecond):
	}
	close(gates["first"])
	select {
	case got := <-started:
		if got != "second" {
			t.Fatalf("expected second prompt after first settled, got %q", got)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for second prompt")
	}
	close(gates["second"])
	select {
	case got := <-started:
		if got != "third" {
			t.Fatalf("expected third prompt after second settled, got %q", got)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for third prompt")
	}
	close(gates["third"])
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	waitForCondition(t, "parent resume notification", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return parentResumeCalls == 1
	})
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	calls := parentResumeCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected exactly one parent notification after all mailbox turns settled, got %d", calls)
	}
	var childRequests []string
	var parentNotifications []string
	p.mu.Lock()
	requests := append([]llm.ChatRequest(nil), p.requests...)
	p.mu.Unlock()
	for _, req := range requests {
		last := lastUserContent(req)
		switch req.SessionID {
		case childID:
			childRequests = append(childRequests, last)
		case parent.ID:
			if strings.HasPrefix(last, "<subagent-result") {
				parentNotifications = append(parentNotifications, last)
			}
		}
	}
	if got := strings.Join(childRequests, ","); got != "first,second,third" {
		t.Fatalf("unexpected child mailbox execution order: %s", got)
	}
	if len(parentNotifications) != 1 {
		t.Fatalf("expected one notification message to parent, got %+v", parentNotifications)
	}
	if !strings.Contains(parentNotifications[0], "third done") || strings.Contains(parentNotifications[0], "first done") || strings.Contains(parentNotifications[0], "second done") {
		t.Fatalf("parent notification must carry only the settled final result: %s", parentNotifications[0])
	}
	var secondRequest llm.ChatRequest
	for _, req := range requests {
		if req.SessionID == childID && lastUserContent(req) == "second" {
			secondRequest = req
			break
		}
	}
	contents := messageContents(secondRequest)
	if !strings.Contains(contents, "first") || !strings.Contains(contents, "first done") || !strings.Contains(contents, "second") {
		t.Fatalf("later child turns must keep child history and append new message: %s", contents)
	}
	idle := awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	if idle.Idle == nil || idle.Idle.Last != "third done" || idle.Idle.LastError != "" || idle.Idle.LastActivity.IsZero() {
		t.Fatalf("unexpected idle inspection after settle: %+v", idle.Idle)
	}
}

func TestSubagentStopClearsQueueMailboxAndAllowsResend(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan string, 10)
	var mu sync.Mutex
	seen := []string{}
	parentResumes := []string{}
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		mu.Lock()
		if strings.HasPrefix(last, "<subagent-result") {
			parentResumes = append(parentResumes, last)
			mu.Unlock()
			return respond(ctx, textReply("parent resume done", llm.Usage{}), onDelta)
		}
		seen = append(seen, last)
		mu.Unlock()
		started <- last
		if last == "first" || last == "hold" {
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		if last == "never" {
			return respond(ctx, textReply("never should not run", llm.Usage{}), onDelta)
		}
		return respond(ctx, textReply(last+" done", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "stop task", "first")
	select {
	case got := <-started:
		if got != "first" {
			t.Fatalf("expected first prompt, got %q", got)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for first prompt")
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "queued"); err != nil {
		t.Fatalf("send queued message: %v", err)
	}
	stopped, err := h.rt.StopSubagent(context.Background(), parent.ID, childID)
	if err != nil || !stopped {
		t.Fatalf("stop running child: stopped=%v err=%v", stopped, err)
	}
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	if stopped, err := h.rt.StopSubagent(context.Background(), parent.ID, childID); err != nil || stopped {
		t.Fatalf("stop idle child must report false: stopped=%v err=%v", stopped, err)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	gotSeen := append([]string(nil), seen...)
	gotResumes := append([]string(nil), parentResumes...)
	mu.Unlock()
	if got := strings.Join(gotSeen, ","); got != "first" {
		t.Fatalf("stopped mailbox message must not execute, saw %q", got)
	}
	if len(gotResumes) != 0 {
		t.Fatalf("stopped child must not notify parent, got %+v", gotResumes)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "revived"); err != nil {
		t.Fatalf("resend after stop: %v", err)
	}
	select {
	case got := <-started:
		if got != "revived" {
			t.Fatalf("expected revived prompt, got %q", got)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for revived prompt")
	}
	waitForCondition(t, "revived result notification", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, item := range parentResumes {
			if strings.Contains(item, "revived done") {
				return true
			}
		}
		return false
	})
	mu.Lock()
	gotSeen = append([]string(nil), seen...)
	mu.Unlock()
	if got := strings.Join(gotSeen, ","); got != "first,revived" {
		t.Fatalf("expected queued message cleared and revived turn run, saw %q", got)
	}
	holdChild := scheduleSubagent(t, h, parent.ID, "hold", "hold")
	select {
	case got := <-started:
		if got != "hold" {
			t.Fatalf("expected hold prompt, got %q", got)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for hold prompt")
	}
	queuedChild := scheduleSubagent(t, h, parent.ID, "never", "never")
	awaitChildStatus(t, h, parent.ID, queuedChild, tool.SubagentQueued)
	stopped, err = h.rt.StopSubagent(context.Background(), parent.ID, queuedChild)
	if err != nil || !stopped {
		t.Fatalf("stop queued child: stopped=%v err=%v", stopped, err)
	}
	idle := awaitChildStatus(t, h, parent.ID, queuedChild, tool.SubagentIdle)
	if idle.Idle == nil {
		t.Fatalf("stopped queued child must inspect idle: %+v", idle)
	}
	cancelled, err := h.rt.CancelSession(holdChild)
	if err != nil || !cancelled {
		t.Fatalf("cancel held child: cancelled=%v err=%v", cancelled, err)
	}
	awaitChildStatus(t, h, parent.ID, holdChild, tool.SubagentIdle)
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	gotSeen = append([]string(nil), seen...)
	mu.Unlock()
	if slicesContains(gotSeen, "never") {
		t.Fatalf("stopped queued child must never run: %v", gotSeen)
	}
}

func slicesContains(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func TestSendSubagentMessageRejectsCancellation(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	parent := h.createSession(t, "local")
	parentStarted := make(chan struct{})
	release := newReleaseGate(t)
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if req.SessionID == parent.ID {
			close(parentStarted)
			release.wait()
			return respond(ctx, textReply("late success", llm.Usage{}), onDelta)
		}
		return respond(ctx, textReply("child done", llm.Usage{}), onDelta)
	})
	held := startChat(h, parent.ID, "hold parent")
	awaitSignal(t, parentStarted)
	childID := scheduleSubagent(t, h, parent.ID, "child", "initial")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	before, err := loadStoredSession(h.st, childID)
	if err != nil {
		t.Fatal(err)
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := h.rt.SendSubagentMessage(cancelledCtx, parent.ID, childID, "never"); !errors.Is(err, context.Canceled) {
		t.Fatalf("send with a cancelled context must fail with context.Canceled, got %v", err)
	}
	if cancelled, err := h.rt.CancelSession(parent.ID); err != nil || !cancelled {
		t.Fatalf("cancel running parent: cancelled=%v err=%v", cancelled, err)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "after cancel"); !errors.Is(err, context.Canceled) {
		t.Fatalf("send after caller cancellation must fail with context.Canceled, got %v", err)
	}
	detail, err := h.rt.GetSession(childID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.QueuedTurns) != 0 {
		t.Fatalf("cancelled send must not enqueue work, got %+v", detail.QueuedTurns)
	}
	after, err := loadStoredSession(h.st, childID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Turns) != len(before.Turns) {
		t.Fatalf("cancelled send must not persist a turn, before=%d after=%d", len(before.Turns), len(after.Turns))
	}
	release.release()
	outcome := await(t, "cancelled parent chat", held)
	if !errors.Is(outcome.err, context.Canceled) {
		t.Fatalf("parent chat must end canceled, got %v", outcome.err)
	}
}

func TestSubagentServiceValidationAndOwnership(t *testing.T) {
	cfg := subagentTestConfig(2)
	cfg.Agent.Subagents.Agents = map[string]store.SubagentConfig{
		"worker": {
			Description: "worker agent",
			Prompt:      "do worker work",
			Tools:       []string{"read"},
		},
	}
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "<subagent-result") {
			return respond(ctx, textReply("parent resume done", llm.Usage{}), onDelta)
		}
		if strings.Contains(last, "hold") {
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		return respond(ctx, textReply("done "+last, llm.Usage{}), onDelta)
	})
	parentA := h.createSession(t, "local")
	parentB := h.createSession(t, "local")
	childHold := scheduleSubagent(t, h, parentA.ID, "hold task", "hold")
	awaitChildStatus(t, h, parentA.ID, childHold, tool.SubagentRunning)

	if _, err := h.rt.ScheduleSubagent(context.Background(), "missing-caller", tool.ScheduleSubagentRequest{Description: "x", Prompt: "y"}); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("missing caller schedule: expected ErrSubagentNotFound, got %v", err)
	}
	if _, err := h.rt.ListSubagents(context.Background(), "missing-caller"); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("missing caller list: expected ErrSubagentNotFound, got %v", err)
	}
	if _, err := h.rt.InspectSubagent(context.Background(), "missing-caller", childHold, tool.InspectSubagentOptions{}); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("missing caller inspect: expected ErrSubagentNotFound, got %v", err)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), "missing-caller", childHold, "hi"); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("missing caller send: expected ErrSubagentNotFound, got %v", err)
	}
	if _, err := h.rt.StopSubagent(context.Background(), "missing-caller", childHold); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("missing caller stop: expected ErrSubagentNotFound, got %v", err)
	}

	if _, err := h.rt.ScheduleSubagent(context.Background(), parentA.ID, tool.ScheduleSubagentRequest{Description: " ", Prompt: "p"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank description: expected ErrInvalidInput, got %v", err)
	}
	if _, err := h.rt.ScheduleSubagent(context.Background(), parentA.ID, tool.ScheduleSubagentRequest{Description: "d", Prompt: " "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank prompt: expected ErrInvalidInput, got %v", err)
	}
	_, err := h.rt.ScheduleSubagent(context.Background(), parentA.ID, tool.ScheduleSubagentRequest{Description: "d", Prompt: "p", SubagentType: "ghost"})
	unknown := unknownTypeError(t, err)
	if unknown.Type != "ghost" || len(unknown.Available) != 2 || unknown.Available[0] != store.GeneralSubagentName || unknown.Available[1] != "worker" {
		t.Fatalf("unexpected unknown type error: %+v", unknown)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parentA.ID, childHold, "   "); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank message: expected ErrInvalidInput, got %v", err)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parentB.ID, childHold, "hi"); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("non-child send: expected ErrSubagentNotFound, got %v", err)
	}
	if _, err := h.rt.StopSubagent(context.Background(), parentB.ID, childHold); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("non-child stop: expected ErrSubagentNotFound, got %v", err)
	}
	if _, err := h.rt.InspectSubagent(context.Background(), parentB.ID, childHold, tool.InspectSubagentOptions{}); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("non-child inspect: expected ErrSubagentNotFound, got %v", err)
	}
	if _, err := h.rt.InspectSubagent(context.Background(), parentA.ID, parentB.ID, tool.InspectSubagentOptions{}); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("sibling session inspect: expected ErrSubagentNotFound, got %v", err)
	}
	if _, err := h.rt.StopSubagent(context.Background(), parentA.ID, "missing-child"); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("missing child stop: expected ErrSubagentNotFound, got %v", err)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parentA.ID, "missing-child", "hi"); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("missing child send: expected ErrSubagentNotFound, got %v", err)
	}
	if _, err := h.rt.InspectSubagent(context.Background(), parentA.ID, "missing-child", tool.InspectSubagentOptions{}); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("missing child inspect: expected ErrSubagentNotFound, got %v", err)
	}
	listB, err := h.rt.ListSubagents(context.Background(), parentB.ID)
	if err != nil || len(listB.Subagents) != 0 {
		t.Fatalf("parent B must see no children: %+v err=%v", listB, err)
	}
	listA, err := h.rt.ListSubagents(context.Background(), parentA.ID)
	if err != nil || len(listA.Subagents) != 1 || listA.Subagents[0].ID != childHold || listA.Subagents[0].Status != tool.SubagentRunning || listA.Subagents[0].Agent != store.GeneralSubagentName || listA.Subagents[0].Title != "hold task" {
		t.Fatalf("unexpected parent A children: %+v err=%v", listA, err)
	}
	if _, err := h.rt.CancelSession(childHold); err != nil {
		t.Fatalf("cancel held child: %v", err)
	}
	awaitChildStatus(t, h, parentA.ID, childHold, tool.SubagentIdle)
	if stopped, err := h.rt.StopSubagent(context.Background(), parentA.ID, childHold); err != nil || stopped {
		t.Fatalf("stop idle child must report false: stopped=%v err=%v", stopped, err)
	}
	doneChild := scheduleSubagent(t, h, parentA.ID, "done task", "quick")
	awaitChildStatus(t, h, parentA.ID, doneChild, tool.SubagentIdle)
	if stopped, err := h.rt.StopSubagent(context.Background(), parentA.ID, doneChild); err != nil || stopped {
		t.Fatalf("stop finished child must report false: stopped=%v err=%v", stopped, err)
	}
}

func TestCloseCancelsSubagentJobsAndDisablesService(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan string, 4)
	ctxDone := make(chan struct{}, 1)
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		started <- last
		<-ctx.Done()
		select {
		case ctxDone <- struct{}{}:
		default:
		}
		return llm.ChatResponse{}, ctx.Err()
	})
	parent := h.createSession(t, "local")
	scheduleSubagent(t, h, parent.ID, "running", "running")
	scheduleSubagent(t, h, parent.ID, "queued", "queued")
	select {
	case <-started:
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for running child")
	}
	h.rt.Close()
	h.rt.Close()
	select {
	case <-ctxDone:
	case <-time.After(awaitTimeout):
		t.Fatal("Close must cancel the active child job context")
	}
	time.Sleep(100 * time.Millisecond)
	if got := p.requestCount(); got != 1 {
		t.Fatalf("queued job must not start after Close, provider calls=%d", got)
	}
	if _, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{Description: "d", Prompt: "p"}); !errors.Is(err, tool.ErrSubagentsUnavailable) {
		t.Fatalf("schedule after Close: expected ErrSubagentsUnavailable, got %v", err)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, "child", "hi"); !errors.Is(err, tool.ErrSubagentsUnavailable) {
		t.Fatalf("send after Close: expected ErrSubagentsUnavailable, got %v", err)
	}
	if _, err := h.rt.StopSubagent(context.Background(), parent.ID, "child"); !errors.Is(err, tool.ErrSubagentsUnavailable) {
		t.Fatalf("stop after Close: expected ErrSubagentsUnavailable, got %v", err)
	}
	if _, err := h.rt.ListSubagents(context.Background(), parent.ID); !errors.Is(err, tool.ErrSubagentsUnavailable) {
		t.Fatalf("list after Close: expected ErrSubagentsUnavailable, got %v", err)
	}
	if _, err := h.rt.InspectSubagent(context.Background(), parent.ID, "child", tool.InspectSubagentOptions{}); !errors.Is(err, tool.ErrSubagentsUnavailable) {
		t.Fatalf("inspect after Close: expected ErrSubagentsUnavailable, got %v", err)
	}
	if _, err := h.rt.WaitSubagents(context.Background(), parent.ID, tool.WaitSubagentsRequest{TaskIDs: []string{"child"}}); !errors.Is(err, tool.ErrSubagentsUnavailable) {
		t.Fatalf("wait after Close: expected ErrSubagentsUnavailable, got %v", err)
	}
}
