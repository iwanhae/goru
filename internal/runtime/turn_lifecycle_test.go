package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

func lastToolMessage(req llm.ChatRequest) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == llm.RoleTool {
			return req.Messages[i].Content
		}
	}
	return ""
}

func taskIDFromToolResult(content string) string {
	for _, line := range strings.Split(content, "\n") {
		if id, ok := strings.CutPrefix(line, "task_id: "); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

func requestIsChild(req llm.ChatRequest) bool {
	return len(req.Messages) > 0 && req.Messages[0].Role == llm.RoleSystem && strings.Contains(req.Messages[0].Content, `<subagent name="general">`)
}

func TestSubagentInspectOutputCommitsConsumptionWithToolResult(t *testing.T) {
	provider := &scriptedProvider{}
	taskTool, err := tool.NewTaskTool(func() []tool.SubagentAgent {
		return []tool.SubagentAgent{{Name: "general", Description: "General-purpose agent."}}
	}, func() int { return 1 })
	if err != nil {
		t.Fatal(err)
	}
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": provider},
		taskTool, tool.NewInspectTool(), tool.NewWaitTool(), tool.NewListTool(),
	)
	parent := h.createSession(t, "local")
	var mu sync.Mutex
	parentCalls := 0
	provider.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if requestIsChild(req) {
			return respond(ctx, textReply("result from child", llm.Usage{}), onDelta)
		}
		mu.Lock()
		parentCalls++
		call := parentCalls
		mu.Unlock()
		switch call {
		case 1:
			return respond(ctx, reply{tools: []llm.ToolCall{{
				ID:        "call_create",
				Name:      "task_create",
				Arguments: `{"description":"Inspect target","prompt":"Produce the result"}`,
			}}}, onDelta)
		case 2:
			childID := taskIDFromToolResult(lastToolMessage(req))
			if childID == "" {
				return llm.ChatResponse{}, errors.New("task_create result missing task id")
			}
			deadline := time.Now().Add(awaitTimeout)
			for {
				detail, getErr := h.rt.GetSession(childID)
				if getErr == nil && detail.Status == "idle" {
					break
				}
				if time.Now().After(deadline) {
					return llm.ChatResponse{}, errors.New("child did not settle before inspect")
				}
				time.Sleep(5 * time.Millisecond)
			}
			return respond(ctx, reply{tools: []llm.ToolCall{{
				ID:        "call_inspect",
				Name:      "task_inspect",
				Arguments: `{"task_id":"` + childID + `","include_output":true}`,
			}}}, onDelta)
		default:
			return respond(ctx, textReply("final report", llm.Usage{}), onDelta)
		}
	})

	events := h.chat(t, parent.ID, "inspect the child")
	mu.Lock()
	calls := parentCalls
	mu.Unlock()
	if calls != 3 {
		t.Fatalf("parent must not resume after inspect output was consumed, parent calls=%d events=%v", calls, eventTypes(events))
	}
	foundOutput := false
	for _, ev := range events {
		if ev.Type == "tool_result" && ev.ToolName == "task_inspect" && !ev.IsError && strings.Contains(ev.Output, "result from child") {
			foundOutput = true
		}
	}
	if !foundOutput {
		t.Fatalf("expected task_inspect output in tool events, got %v", eventTypes(events))
	}
	detail, err := h.rt.GetSession(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(notificationEntriesOf(detail.Messages)); got != 0 {
		t.Fatalf("consumed child result must not produce a notification entry, got %d", got)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if parentCalls != 3 {
		t.Fatalf("stale notification started another parent turn, parent calls=%d", parentCalls)
	}
}

func TestWaitTimeoutDoesNotConsumeUntilInspectOutput(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}}, tool.NewInspectTool())
	p := h.providers["p"]
	parent := h.createSession(t, "local")
	parentStarted := make(chan struct{})
	parentGate := newReleaseGate(t)
	slowRelease := make(chan struct{})
	var fastID string
	var mu sync.Mutex
	parentCalls := 0
	parentResumed := false
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if req.SessionID == parent.ID {
			if strings.HasPrefix(lastUserContent(req), "<subagent-result") {
				mu.Lock()
				parentResumed = true
				mu.Unlock()
				return respond(ctx, textReply("unexpected parent resume", llm.Usage{}), onDelta)
			}
			mu.Lock()
			parentCalls++
			call := parentCalls
			mu.Unlock()
			if call == 1 {
				close(parentStarted)
				parentGate.wait()
				return respond(ctx, reply{tools: []llm.ToolCall{{
					ID: "inspect_fast", Name: "task_inspect",
					Arguments: fmt.Sprintf(`{"task_id":%q,"include_output":true}`, fastID),
				}}}, onDelta)
			}
			if call == 2 {
				return respond(ctx, textReply("parent done", llm.Usage{}), onDelta)
			}
			return respond(ctx, textReply("unexpected parent resume", llm.Usage{}), onDelta)
		}
		if lastUserContent(req) == "slow work" {
			select {
			case <-slowRelease:
				return respond(ctx, textReply("slow done", llm.Usage{}), onDelta)
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
		}
		return respond(ctx, textReply("fast result", llm.Usage{}), onDelta)
	})
	held := startChat(h, parent.ID, "hold parent")
	awaitSignal(t, parentStarted)
	fastID = scheduleSubagent(t, h, parent.ID, "Fast", "fast work")
	slowID := scheduleSubagent(t, h, parent.ID, "Slow", "slow work")
	awaitChildStatus(t, h, parent.ID, fastID, tool.SubagentIdle)
	awaitChildStatus(t, h, parent.ID, slowID, tool.SubagentRunning)

	res, err := h.rt.WaitSubagents(context.Background(), parent.ID, tool.WaitSubagentsRequest{
		TaskIDs: []string{fastID, slowID},
		Mode:    tool.WaitModeAll,
		Timeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("wait timeout: %v", err)
	}
	if !res.TimedOut || len(res.Items) != 2 {
		t.Fatalf("expected timeout snapshot, got %+v", res)
	}
	for _, item := range res.Items {
		if len(item.Inspection.Consumed) != 0 {
			t.Fatalf("timeout snapshot must not consume final results, got %+v", item.Inspection.Consumed)
		}
		if item.Inspection.Idle != nil && (item.Inspection.Idle.Last != "" || item.Inspection.Idle.LastError != "") {
			t.Fatalf("timeout snapshot must not render final content previews, got %+v", item.Inspection.Idle)
		}
	}
	inspection, err := h.rt.InspectSubagent(context.Background(), parent.ID, fastID, tool.InspectSubagentOptions{IncludeOutput: true})
	if err != nil {
		t.Fatalf("inspect settled child: %v", err)
	}
	var refs []store.ResultRef
	for _, ref := range inspection.Consumed {
		refs = append(refs, store.ResultRef{ChildID: ref.ChildID, TurnID: ref.TurnID})
	}
	if len(refs) != 1 || refs[0].ChildID != fastID {
		t.Fatalf("include_output inspection must expose the settled child's consumption ref, got %+v", refs)
	}
	parentGate.release()
	outcome := await(t, "held parent chat", held)
	if outcome.err != nil {
		t.Fatalf("parent chat failed: %v", outcome.err)
	}
	if stopped, err := h.rt.StopSubagent(context.Background(), parent.ID, slowID); err != nil || !stopped {
		t.Fatalf("stop slow child: stopped=%v err=%v", stopped, err)
	}
	close(slowRelease)
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	calls := parentCalls
	resumed := parentResumed
	mu.Unlock()
	if resumed || calls != 2 {
		t.Fatalf("consumed timeout snapshot must not start a parent resume, parent calls=%d resumed=%v", calls, resumed)
	}
}

func TestChatTurnContinuesAfterSessionStreamCloses(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	started := make(chan struct{})
	release := newReleaseGate(t)
	h.providers["p"].setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		close(started)
		select {
		case <-release.ch:
			return respond(ctx, textReply("finished after disconnect", llm.Usage{}), onDelta)
		case <-ctx.Done():
			return llm.ChatResponse{}, ctx.Err()
		}
	})
	sub, err := h.rt.SubscribeSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := h.rt.StartChat(detail.ID, "keep running")
	if err != nil {
		t.Fatal(err)
	}
	if turn.State != string(store.TurnRunning) {
		t.Fatalf("expected running turn, got %+v", turn)
	}
	awaitSignal(t, started)
	sub.Close()
	release.release()
	waitForCondition(t, "turn to finish without a subscriber", func() bool {
		got, err := h.rt.GetSession(detail.ID)
		return err == nil && got.Status == "idle" && sessionHasAssistantContent(got, "finished after disconnect")
	})
}

func TestBackgroundContinuationIsVisibleOnSessionStream(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if strings.HasPrefix(lastUserContent(req), "<subagent-result") {
			return respond(ctx, textReply("resumed visibly", llm.Usage{}), onDelta)
		}
		return respond(ctx, textReply("child complete", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	sub, err := h.rt.SubscribeSession(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	childID := scheduleSubagent(t, h, parent.ID, "Visible child", "work")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	seenContinue := false
	seenCompleted := false
	deadline := time.After(awaitTimeout)
	for !seenCompleted {
		select {
		case ev := <-sub.Events():
			if ev.Type != "turn" || ev.Turn == nil {
				continue
			}
			if ev.Turn.Kind == string(store.TurnContinue) && ev.Turn.State == string(store.TurnRunning) {
				seenContinue = true
				if len(ev.Messages) != 1 || ev.Messages[0].Kind != store.MessageKindSubagentResult {
					t.Fatalf("continuation start must expose its notification input, got %+v", ev.Messages)
				}
			}
			if seenContinue && ev.Turn.Kind == string(store.TurnContinue) && ev.Turn.State == string(store.TurnCompleted) {
				seenCompleted = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for visible continuation: continue=%v completed=%v", seenContinue, seenCompleted)
		}
	}
	waitForCondition(t, "parent resumed assistant", func() bool {
		detail, err := h.rt.GetSession(parent.ID)
		return err == nil && sessionHasAssistantContent(detail, "resumed visibly")
	})
}

func TestCancelRequestedWinsOverLateProviderSuccess(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	started := make(chan struct{})
	release := newReleaseGate(t)
	h.providers["p"].setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		close(started)
		release.wait()
		return respond(ctx, textReply("late success", llm.Usage{}), onDelta)
	})
	if _, err := h.rt.StartChat(detail.ID, "race with completion"); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, started)
	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || !cancelled {
		t.Fatalf("cancel running turn: cancelled=%v err=%v", cancelled, err)
	}
	release.release()
	waitForCondition(t, "cancelled turn to settle", func() bool {
		got, err := h.rt.GetSession(detail.ID)
		return err == nil && got.Status == "idle" && got.LastTurn != nil && got.LastTurn.State == string(store.TurnCanceled)
	})
	got, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastTurn == nil || got.LastTurn.State != string(store.TurnCanceled) {
		t.Fatalf("cancel must win over a late provider success, last turn=%+v", got.LastTurn)
	}
}

func TestCancelParentDismissesEarlierFailedResultOfActiveChild(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	firstRelease := newReleaseGate(t)
	secondStarted := make(chan struct{})
	var mu sync.Mutex
	parentCalls := 0
	parent := h.createSession(t, "local")
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if req.SessionID == parent.ID {
			mu.Lock()
			parentCalls++
			mu.Unlock()
			return llm.ChatResponse{}, errors.New("unexpected parent resume")
		}
		switch lastUserContent(req) {
		case "first":
			firstRelease.wait()
			return llm.ChatResponse{}, errors.New("first failed")
		case "second":
			close(secondStarted)
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		default:
			return respond(ctx, textReply("unexpected", llm.Usage{}), onDelta)
		}
	})
	childID := scheduleSubagent(t, h, parent.ID, "child", "first")
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "second"); err != nil {
		t.Fatal(err)
	}
	firstRelease.release()
	awaitSignal(t, secondStarted)
	if cancelled, err := h.rt.CancelSession(parent.ID); err != nil || !cancelled {
		t.Fatalf("cancel parent: cancelled=%v err=%v", cancelled, err)
	}
	waitForCondition(t, "child to settle after cancel", func() bool {
		inspection, err := h.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{})
		return err == nil && inspection.Status == tool.SubagentIdle
	})
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	calls := parentCalls
	mu.Unlock()
	if calls != 0 {
		t.Fatalf("cancel must dismiss earlier failed results even while the child was active, parent calls=%d", calls)
	}
	detail, err := h.rt.GetSession(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 0 {
		t.Fatalf("cancel must not persist a parent continuation, got %+v", detail.Messages)
	}
}

func TestQueuedChildTurnVisibleInSnapshotAndCancelEvent(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	firstStarted := make(chan struct{})
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if lastUserContent(req) == "block" {
			close(firstStarted)
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		return respond(ctx, textReply("done", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	scheduleSubagent(t, h, parent.ID, "Block", "block")
	awaitSignal(t, firstStarted)
	second := scheduleSubagent(t, h, parent.ID, "Queued", "queued work")
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, second, "more queued work"); err != nil {
		t.Fatal(err)
	}
	detail, err := h.rt.GetSession(second)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.QueuedTurns) != 2 || detail.QueuedTurns[0].State != string(store.TurnQueued) || detail.QueuedTurns[0].Input != "queued work" || detail.QueuedTurns[1].Input != "more queued work" {
		t.Fatalf("snapshot must expose every queued turn input, got %+v", detail.QueuedTurns)
	}
	sub, err := h.rt.SubscribeSession(second)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if len(sub.Snapshot.QueuedTurns) != 2 || sub.Snapshot.QueuedTurns[0].State != string(store.TurnQueued) {
		t.Fatalf("subscription snapshot must include every queued turn, got %+v", sub.Snapshot.QueuedTurns)
	}
	if stopped, err := h.rt.StopSubagent(context.Background(), parent.ID, second); err != nil || !stopped {
		t.Fatalf("stop queued child: stopped=%v err=%v", stopped, err)
	}
	for i := 0; i < 2; i++ {
		select {
		case ev := <-sub.Events():
			if ev.Type != "turn" || ev.Turn == nil || ev.Turn.State != string(store.TurnCanceled) {
				t.Fatalf("expected queued turn cancellation event, got %+v", ev)
			}
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for queued turn cancellation event")
		}
	}
	if _, err := h.rt.CancelSession(parent.ID); err != nil {
		t.Fatal(err)
	}
}

func TestStopSubagentCascadesToRunningGrandchild(t *testing.T) {
	cfg := subagentTestConfig(2)
	cfg.Agent.Subagents.MaxDepth = 2
	provider := &scriptedProvider{}
	taskTool, err := tool.NewTaskTool(func() []tool.SubagentAgent {
		return []tool.SubagentAgent{{Name: "general", Description: "General-purpose agent."}}
	}, func() int { return 2 })
	if err != nil {
		t.Fatal(err)
	}
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": provider}, taskTool)
	h.providers["p"] = provider
	provider.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if !requestIsChild(req) {
			return respond(ctx, textReply("parent ack", llm.Usage{}), onDelta)
		}
		if strings.Contains(lastToolMessage(req), "task_id:") {
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		switch lastUserContent(req) {
		case "grand work":
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		case "child work":
			return respond(ctx, reply{tools: []llm.ToolCall{{
				ID:        "call_grand",
				Name:      "task_create",
				Arguments: `{"description":"Grand","prompt":"grand work"}`,
			}}}, onDelta)
		default:
			return respond(ctx, textReply("unexpected", llm.Usage{}), onDelta)
		}
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "Child", "child work")
	waitForCondition(t, "grandchild running", func() bool {
		list, err := h.rt.ListSubagents(context.Background(), childID)
		return err == nil && len(list.Subagents) == 1 && list.Subagents[0].Status == tool.SubagentRunning
	})
	if stopped, err := h.rt.StopSubagent(context.Background(), parent.ID, childID); err != nil || !stopped {
		t.Fatalf("stop child: stopped=%v err=%v", stopped, err)
	}
	waitForCondition(t, "child and grandchild cancel", func() bool {
		list, err := h.rt.ListSubagents(context.Background(), childID)
		return err == nil && len(list.Subagents) == 1 && list.Subagents[0].Status == tool.SubagentIdle
	})
	childInspection, err := h.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if childInspection.Status != tool.SubagentIdle {
		t.Fatalf("child must settle after stop, got %+v", childInspection)
	}
	time.Sleep(50 * time.Millisecond)
	if entries := sessionNotificationEntries(t, h, parent.ID); len(entries) != 0 {
		t.Fatalf("stopped child must not notify parent, got %+v", entries)
	}
}

func TestInspectAndWaitDoNotReturnPreviousSuccessForFailedTurn(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	secondTurn := 0
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if !requestIsChild(req) {
			return respond(ctx, textReply("parent ack", llm.Usage{}), onDelta)
		}
		switch lastUserContent(req) {
		case "first":
			return respond(ctx, textReply("old success", llm.Usage{}), onDelta)
		case "second":
			secondTurn++
			return llm.ChatResponse{}, errors.New("boom failure")
		default:
			return respond(ctx, textReply("unexpected", llm.Usage{}), onDelta)
		}
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "Child", "first")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	waitForCondition(t, "first parent notification", func() bool {
		return len(sessionNotificationEntries(t, h, parent.ID)) >= 1
	})
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "second"); err != nil {
		t.Fatal(err)
	}
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	inspection, err := h.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{IncludeOutput: true})
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Output == nil || strings.Contains(inspection.Output.Content, "old success") || !strings.Contains(inspection.Output.Content, "boom failure") {
		t.Fatalf("inspect must return the failed turn result, not an older success: %+v", inspection.Output)
	}
	_ = secondTurn
}

func TestCompactRejectsChildSession(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan struct{})
	p.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		close(started)
		<-ctx.Done()
		return llm.ChatResponse{}, ctx.Err()
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "Child", "work")
	awaitSignal(t, started)
	if _, err := h.rt.StartCompact(childID, ""); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("compacting a child session must fail explicitly, got %v", err)
	}
	if _, err := h.rt.CancelSession(parent.ID); err != nil {
		t.Fatal(err)
	}
}

func TestProviderReturnedContextCanceledIsAFailedTurn(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	h.providers["p"].setHandler(func(context.Context, int, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return llm.ChatResponse{}, context.Canceled
	})
	err := chatSession(h, detail.ID, "provider cancellation", nil, nil)
	if err == nil {
		t.Fatal("expected failed turn")
	}
	got, getErr := h.rt.GetSession(detail.ID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if got.Status != "idle" || got.LastTurn == nil || got.LastTurn.State != string(store.TurnFailed) {
		t.Fatalf("provider-returned context.Canceled without runtime cancellation must be failed, got %+v", got.LastTurn)
	}
}
