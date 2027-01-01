package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/record"
	"goru/internal/store"
	"goru/internal/tool"
)

func isChildRequest(req llm.ChatRequest) bool {
	for _, m := range req.Messages {
		if m.Role == llm.RoleSystem && strings.Contains(m.Content, `<subagent name="general">`) {
			return true
		}
	}
	return false
}

func hasSubagentResultMessage(req llm.ChatRequest) bool {
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser && strings.Contains(m.Content, "<subagent-result") {
			return true
		}
	}
	return false
}

func modelTexts(records []record.Record) []string {
	var out []string
	for _, rec := range records {
		if rec.Kind == record.KindModel && rec.Model != nil {
			out = append(out, rec.Model.Text)
		}
	}
	return out
}

func userTexts(records []record.Record) []string {
	var out []string
	for _, rec := range records {
		if rec.Kind == record.KindUser && rec.User != nil {
			out = append(out, rec.User.Text)
		}
	}
	return out
}

func subagentResults(records []record.Record) []*record.SubagentResult {
	var out []*record.SubagentResult
	for _, rec := range records {
		if rec.Kind == record.KindSystem && rec.System != nil && rec.System.Variant == record.SystemSubagentResult && rec.System.Result != nil {
			out = append(out, rec.System.Result)
		}
	}
	return out
}

func hasSystemVariant(records []record.Record, variant record.SystemVariant) bool {
	for _, rec := range records {
		if rec.Kind == record.KindSystem && rec.System != nil && rec.System.Variant == variant {
			return true
		}
	}
	return false
}

func TestChatToolLoopStreamsAndPersistsRecords(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setQueue(
		toolReply("tc1", "write", `{"path":"hi.txt","content":"hello runtime"}`, llm.Usage{TotalTokens: 10}),
		textReply("all done", llm.Usage{PromptTokens: 15, CompletionTokens: 5, TotalTokens: 20}),
	)
	detail := h.createSession(t, "")

	started := 0
	var events []Event
	err := chatSession(h, detail.ID, "write hi.txt", func() { started++ }, func(ev Event) { events = append(events, ev) })
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if started != 1 {
		t.Fatalf("onStart called %d times, want 1", started)
	}
	for _, typ := range []string{agent.EventStepStart, agent.EventToolCall, agent.EventToolResult, agent.EventDone} {
		if !hasEventType(events, typ) {
			t.Fatalf("missing %s event in %v", typ, eventTypes(events))
		}
	}
	content, err := os.ReadFile(filepath.Join(h.workdir, "hi.txt"))
	if err != nil || string(content) != "hello runtime" {
		t.Fatalf("tool side effect = %q err=%v", content, err)
	}
	got, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "write hi.txt" || recordRoles(got.Records) != "user,assistant,tool,assistant" {
		t.Fatalf("unexpected session after chat: title=%q roles=%s", got.Title, recordRoles(got.Records))
	}
	if got.Records[0].Kind != record.KindMeta || got.Records[0].Meta == nil || got.Records[0].Meta.Title != "" {
		t.Fatalf("first chat must not write an explicit meta title: %+v", got.Records[0])
	}
	persisted, err := loadStoredSession(h.st, detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted.Records) != 5 || persisted.Meta.Title != "" {
		t.Fatalf("unexpected persisted records: %+v", persisted)
	}
	if persisted.Records[2].Kind != record.KindModel || len(persisted.Records[2].Model.ToolCalls) != 1 {
		t.Fatalf("model tool call record missing: %+v", persisted.Records[2])
	}
	if persisted.Records[3].Kind != record.KindTool || persisted.Records[3].Tool.CallID != "tc1" || persisted.Records[3].Tool.IsError {
		t.Fatalf("unexpected tool record: %+v", persisted.Records[3])
	}
	if !strings.Contains(got.Records[0].Meta.Shell, "auto") {
		t.Fatalf("meta record must retain shell: %+v", got.Records[0].Meta)
	}
}

type blockingTool struct {
	started chan struct{}
	once    sync.Once
}

func (*blockingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "block", Description: "waits until the run is cancelled", Parameters: map[string]any{"type": "object"}}
}

func (b *blockingTool) Execute(ctx context.Context, _ json.RawMessage) tool.Result {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return tool.Result{Output: "[Command cancelled]", IsError: true}
}

func unansweredCallIDs(records []record.Record) []string {
	var unresolved []string
	for i := 0; i < len(records); {
		rec := records[i]
		i++
		if rec.Kind != record.KindModel || rec.Model == nil || len(rec.Model.ToolCalls) == 0 {
			continue
		}
		answered := map[string]bool{}
		for i < len(records) && records[i].Kind == record.KindTool && records[i].Tool != nil {
			answered[records[i].Tool.CallID] = true
			i++
		}
		for _, call := range rec.Model.ToolCalls {
			if !answered[call.ID] {
				unresolved = append(unresolved, call.ID)
			}
		}
	}
	return unresolved
}

func TestChatCancelMidStepClosesUnansweredTools(t *testing.T) {
	providers := map[string]*scriptedProvider{"p": {}}
	deps := buildDependencies(t, "", "", providers)
	deps.writeConfig(t, testConfig())
	block := &blockingTool{started: make(chan struct{})}
	deps.registry.Register(block)
	h := startHarness(t, deps, providers)
	t.Cleanup(h.rt.Close)

	chatCalls := 0
	h.providers["p"].setQueueHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if dangling := unansweredCallIDsFromMessages(req.Messages); len(dangling) > 0 {
			return llm.ChatResponse{}, fmt.Errorf("upstream rejected unanswered tool_calls %v", dangling)
		}
		chatCalls++
		if chatCalls == 1 {
			return respond(ctx, toolStepReply(llm.Usage{},
				llm.ToolCall{ID: "tc_block", Name: "block", Arguments: "{}"},
				llm.ToolCall{ID: "tc_write", Name: "write", Arguments: `{"path":"never.txt","content":"must not be written"}`},
			), onDelta)
		}
		return respond(ctx, textReply("recovered", llm.Usage{TotalTokens: 5}), onDelta)
	})
	detail := h.createSession(t, "local")

	held := startChat(h, detail.ID, "run two tools")
	t.Cleanup(func() { _, _ = h.rt.CancelSession(detail.ID) })
	awaitSignal(t, block.started)
	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || !cancelled {
		t.Fatalf("CancelSession = %v err=%v", cancelled, err)
	}
	first := await(t, "cancelled chat", held)
	if !errors.Is(first.err, context.Canceled) {
		t.Fatalf("expected cancellation error, got %v", first.err)
	}
	if _, err := os.Stat(filepath.Join(h.workdir, "never.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second tool must not run, stat err=%v", err)
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := recordRoles(stored.Records); got != "user,assistant,tool,tool,system" {
		t.Fatalf("unexpected record roles after cancel: %s", got)
	}
	lastTool := stored.Records[len(stored.Records)-2].Tool
	if lastTool == nil || lastTool.CallID != "tc_write" || !lastTool.IsError || lastTool.Content != record.CancelledToolResult {
		t.Fatalf("unanswered tool record = %+v", lastTool)
	}
	terminal := stored.Records[len(stored.Records)-1].System
	if terminal == nil || terminal.Variant != record.SystemCanceled || terminal.Message != "canceled" {
		t.Fatalf("terminal record = %+v", terminal)
	}
	if ids := unansweredCallIDs(stored.Records); len(ids) != 0 {
		t.Fatalf("unanswered tool calls remain: %v", ids)
	}
	events := h.chat(t, detail.ID, "after cancel")
	if !hasEventType(events, agent.EventDone) {
		t.Fatalf("expected next chat to complete, got %v", eventTypes(events))
	}
	if got := requestRoles(h.providers["p"].lastRequest()); got != "system,user,assistant,tool,tool,user" {
		t.Fatalf("unexpected request roles after cancel: %s", got)
	}
}

func unansweredCallIDsFromMessages(messages []llm.Message) []string {
	var unresolved []string
	for i := 0; i < len(messages); {
		calls := messages[i].ToolCalls
		i++
		if len(calls) == 0 {
			continue
		}
		answered := map[string]bool{}
		for i < len(messages) && messages[i].Role == llm.RoleTool {
			answered[messages[i].ToolCallID] = true
			i++
		}
		for _, call := range calls {
			if !answered[call.ID] {
				unresolved = append(unresolved, call.ID)
			}
		}
	}
	return unresolved
}

func TestBusyChatQueuesInArrivalOrderAndEmitsMailboxSnapshots(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan struct{})
	gate := newReleaseGate(t)
	var once sync.Once
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		msg := lastUserContent(req)
		if msg == "first" {
			once.Do(func() { close(started) })
			gate.wait()
		}
		return respond(ctx, textReply("reply-"+msg, llm.Usage{TotalTokens: 5}), onDelta)
	})
	detail := h.createSession(t, "local")

	first, err := h.rt.StartChat(detail.ID, "first")
	if err != nil {
		t.Fatal(err)
	}
	if first.State != InputStateRunning {
		t.Fatalf("first input state = %q", first.State)
	}
	awaitSignal(t, started)

	sub, err := h.rt.SubscribeSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.rt.StartChat(detail.ID, "second")
	if err != nil {
		t.Fatal(err)
	}
	third, err := h.rt.StartChat(detail.ID, "third")
	if err != nil {
		t.Fatal(err)
	}
	if second.State != InputStateQueued || third.State != InputStateQueued {
		t.Fatalf("busy input states = %q,%q", second.State, third.State)
	}
	if first.Seq >= second.Seq || second.Seq >= third.Seq {
		t.Fatalf("arrival seqs not increasing: %d %d %d", first.Seq, second.Seq, third.Seq)
	}
	snap := mustSession(t, h, detail.ID)
	if snap.Status != SessionStatusRunning || snap.ActiveRun == nil || snap.ActiveRun.Kind != RunKindChat {
		t.Fatalf("unexpected active session view: %+v", snap)
	}
	if len(snap.QueuedInputs) != 2 || snap.QueuedInputs[0].ID != second.ID || snap.QueuedInputs[1].ID != third.ID ||
		snap.QueuedInputs[0].Text != "second" || snap.QueuedInputs[1].Text != "third" ||
		snap.QueuedInputs[0].Seq != second.Seq || snap.QueuedInputs[1].Seq != third.Seq {
		t.Fatalf("unexpected queued inputs snapshot: %+v", snap.QueuedInputs)
	}
	reconnected, err := h.rt.SubscribeSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reconnected.Snapshot.Status != SessionStatusRunning || len(reconnected.Snapshot.QueuedInputs) != 2 ||
		reconnected.Snapshot.QueuedInputs[0].ID != second.ID || reconnected.Snapshot.QueuedInputs[1].ID != third.ID {
		t.Fatalf("same-process reconnect snapshot lost queued inputs: %+v", reconnected.Snapshot)
	}
	reconnected.Close()
	gate.release()
	waitForCondition(t, "three runs to complete", func() bool {
		d, err := h.rt.GetSession(detail.ID)
		if err != nil || d.Status != SessionStatusIdle || len(d.QueuedInputs) != 0 {
			return false
		}
		texts := modelTexts(d.Records)
		return len(texts) == 3 && texts[0] == "reply-first" && texts[1] == "reply-second" && texts[2] == "reply-third"
	})
	sub.Close()
	var mailboxEvents []SessionEvent
	for ev := range sub.Events() {
		if ev.Type == "mailbox" {
			mailboxEvents = append(mailboxEvents, ev)
		}
	}
	if len(mailboxEvents) < 3 {
		t.Fatalf("expected mailbox events, got %d", len(mailboxEvents))
	}
	last := mailboxEvents[len(mailboxEvents)-1]
	if last.QueuedInputs == nil || len(*last.QueuedInputs) != 0 {
		t.Fatalf("final mailbox event must carry empty queued_inputs, got %+v", last)
	}
	raw, err := json.Marshal(last)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"queued_inputs":[]`) {
		t.Fatalf("empty mailbox event must serialize queued_inputs: %s", raw)
	}
	detailAfter := mustSession(t, h, detail.ID)
	if got := userTexts(detailAfter.Records); len(got) != 3 || got[0] != "first" || got[1] != "second" || got[2] != "third" {
		t.Fatalf("user records out of order: %v", got)
	}
}

func TestCancelClearsQueuedInputsAndNewInputRunsAfterBarrier(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan struct{})
	var once sync.Once
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if lastUserContent(req) == "first" {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		return respond(ctx, textReply("new-ok", llm.Usage{}), onDelta)
	})
	detail := h.createSession(t, "local")
	if _, err := h.rt.StartChat(detail.ID, "first"); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, started)
	queued, err := h.rt.StartChat(detail.ID, "must not run")
	if err != nil || queued.State != InputStateQueued {
		t.Fatalf("queued input = %+v err=%v", queued, err)
	}
	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || !cancelled {
		t.Fatalf("cancel = %v err=%v", cancelled, err)
	}
	waitForCondition(t, "canceled terminal", func() bool {
		d, err := h.rt.GetSession(detail.ID)
		if err != nil || d.Status != SessionStatusIdle || len(d.QueuedInputs) != 0 {
			return false
		}
		return hasSystemVariant(d.Records, record.SystemCanceled)
	})
	if _, err := h.rt.StartChat(detail.ID, "new"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, "new input after cancel", func() bool {
		d, err := h.rt.GetSession(detail.ID)
		if err != nil || d.Status != SessionStatusIdle {
			return false
		}
		texts := modelTexts(d.Records)
		return len(texts) == 1 && texts[0] == "new-ok"
	})
	detailAfter := mustSession(t, h, detail.ID)
	users := userTexts(detailAfter.Records)
	if len(users) != 2 || users[0] != "first" || users[1] != "new" {
		t.Fatalf("queued input must be dropped and new input kept, users=%v", users)
	}
	barrierIdx, newUserIdx := -1, -1
	for i, rec := range detailAfter.Records {
		if rec.Kind == record.KindSystem && rec.System != nil && rec.System.Variant == record.SystemCanceled && barrierIdx < 0 {
			barrierIdx = i
		}
		if rec.Kind == record.KindUser && rec.User != nil && rec.User.Text == "new" {
			newUserIdx = i
		}
	}
	if barrierIdx < 0 || newUserIdx <= barrierIdx {
		t.Fatalf("new user must run after cancel barrier: barrier=%d new=%d", barrierIdx, newUserIdx)
	}
}

func TestCancelIdleParentWithActiveChildRecordsFactWithoutWake(t *testing.T) {
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	childStarted := make(chan struct{})
	var once sync.Once
	parentCalls := 0
	var mu sync.Mutex
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isChildRequest(req) {
			once.Do(func() { close(childStarted) })
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		mu.Lock()
		parentCalls++
		mu.Unlock()
		return respond(ctx, textReply("parent replied", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "cancel child", "work")
	awaitSignal(t, childStarted)

	cancelled, err := h.rt.CancelSession(parent.ID)
	if err != nil || !cancelled {
		t.Fatalf("cancel parent = %v err=%v", cancelled, err)
	}
	waitForCondition(t, "child result fact recorded without wake", func() bool {
		child, err := h.rt.GetSession(childID)
		if err != nil || child.Status != SessionStatusIdle {
			return false
		}
		parentDetail, err := h.rt.GetSession(parent.ID)
		if err != nil || parentDetail.Status != SessionStatusIdle || parentDetail.ActiveRun != nil {
			return false
		}
		results := subagentResults(parentDetail.Records)
		return len(results) == 1 && results[0].Status == record.SubagentStatusCanceled
	})
	parentDetail := mustSession(t, h, parent.ID)
	if !hasSystemVariant(parentDetail.Records, record.SystemCanceled) {
		t.Fatalf("idle parent must record cancel barrier: %+v", parentDetail.Records)
	}
	if len(modelTexts(parentDetail.Records)) != 0 {
		t.Fatalf("canceled idle parent must not auto-wake: %+v", modelTexts(parentDetail.Records))
	}
	mu.Lock()
	if parentCalls != 0 {
		t.Fatalf("parent must not call provider while idle/canceled, calls=%d", parentCalls)
	}
	mu.Unlock()
	recordsBefore := len(parentDetail.Records)

	restarted := restartSubagentHarness(t, h)
	afterRestart := mustSession(t, restarted, parent.ID)
	if len(afterRestart.Records) != recordsBefore || hasSystemVariant(afterRestart.Records, record.SystemInterrupted) {
		t.Fatalf("restart must not append interrupted or wake canceled parent: %+v", afterRestart.Records)
	}
	if afterRestart.Status != SessionStatusIdle {
		t.Fatalf("parent must stay idle after restart, status=%s", afterRestart.Status)
	}
	restarted.providers["p"].setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return respond(ctx, textReply("parent resumed", llm.Usage{}), onDelta)
	})
	restarted.chat(t, parent.ID, "next")
	req := restarted.providers["p"].lastRequest()
	if !hasSubagentResultMessage(req) {
		t.Fatalf("next user run must include recorded child result in context: %+v", req.Messages)
	}
	foundCanceled := false
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser && strings.Contains(m.Content, "<subagent-result") && strings.Contains(m.Content, `status="canceled"`) {
			foundCanceled = true
		}
	}
	if !foundCanceled {
		t.Fatalf("child canceled result must be in context: %+v", req.Messages)
	}
}

func TestCancelRaceWithFinalModelRecordsExactlyOneCompletedResult(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	t.Cleanup(h.rt.Close)
	detail := h.createSession(t, "local")
	now := time.Now().UTC()
	h.rt.mu.Lock()
	sess := h.rt.sessions[detail.ID]
	if _, _, err := h.rt.appendRecordLocked(sess, userRecord("race", now)); err != nil {
		h.rt.mu.Unlock()
		t.Fatal(err)
	}
	modelRec := record.Record{Kind: record.KindModel, TS: now.Add(time.Millisecond), Model: &record.Model{Text: "completed"}}
	_, modelSeq, err := h.rt.appendRecordLocked(sess, modelRec)
	if err != nil {
		h.rt.mu.Unlock()
		t.Fatal(err)
	}
	run := &run{id: "run_race", kind: RunKindChat, cancelRequested: true, terminalSeq: modelSeq, startedAt: now}
	sess.active = run
	finishErr := h.rt.finishRunLocked(sess, run, outcomeCanceled, "canceled")
	h.rt.mu.Unlock()
	if finishErr != nil {
		t.Fatalf("finish: %v", finishErr)
	}
	stored := mustSession(t, h, detail.ID)
	if got := recordRoles(stored.Records); got != "user,assistant,system" {
		t.Fatalf("terminal race roles = %s", got)
	}
	if stored.Records[len(stored.Records)-1].System.Variant != record.SystemCanceled {
		t.Fatalf("expected orphan cancel barrier after completed terminal: %+v", stored.Records)
	}
	open, results := analyzeRuns(stored.Records)
	if open != "" || len(results) != 1 || results[0].Status != record.SubagentStatusCompleted || results[0].Content != "completed" {
		t.Fatalf("terminal race must derive exactly one completed result: open=%q results=%+v", open, results)
	}
	if autoWakeAllowed(stored.Records) {
		t.Fatal("orphan cancel barrier must block auto-wake")
	}
}

func TestChildResultFullBodyCopiedToParent(t *testing.T) {
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	longBody := strings.Repeat("0123456789", 500)
	var parentWakeReq llm.ChatRequest
	var mu sync.Mutex
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isChildRequest(req) {
			return respond(ctx, textReply(longBody, llm.Usage{TotalTokens: 10}), onDelta)
		}
		if hasSubagentResultMessage(req) {
			mu.Lock()
			parentWakeReq = req
			mu.Unlock()
			return respond(ctx, textReply("ack", llm.Usage{TotalTokens: 5}), onDelta)
		}
		return llm.ChatResponse{}, errors.New("unexpected parent call")
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "long result", "produce long output")
	waitForCondition(t, "full child result delivered", func() bool {
		detail, err := h.rt.GetSession(parent.ID)
		if err != nil || detail.Status != SessionStatusIdle {
			return false
		}
		results := subagentResults(detail.Records)
		return len(results) == 1 && results[0].Child == childID && results[0].Content == longBody && len(modelTexts(detail.Records)) == 1
	})
	detail := mustSession(t, h, parent.ID)
	res := subagentResults(detail.Records)[0]
	if res.Bytes != len(longBody) || res.Status != record.SubagentStatusCompleted || res.Title != "long result" {
		t.Fatalf("unexpected full result metadata: %+v", res)
	}
	persisted, err := loadStoredSession(h.st, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rec := range persisted.Records {
		if rec.Kind == record.KindSystem && rec.System != nil && rec.System.Variant == record.SystemSubagentResult && rec.System.Result != nil {
			found = rec.System.Result.Content == longBody && rec.System.Result.Bytes == len(longBody)
		}
	}
	if !found {
		t.Fatal("full child body must be persisted in parent log")
	}
	mu.Lock()
	req := parentWakeReq
	mu.Unlock()
	matched := false
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser && strings.Contains(m.Content, "<subagent-result") && strings.Contains(m.Content, longBody) {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("wake request must include full child body")
	}
}

func TestTaskSendMultipleResultsDeliveredOnce(t *testing.T) {
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	secondStarted := make(chan struct{})
	secondRelease := newReleaseGate(t)
	var once sync.Once
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isChildRequest(req) {
			switch lastUserContent(req) {
			case "first":
				return respond(ctx, textReply("result-one", llm.Usage{}), onDelta)
			case "second":
				once.Do(func() { close(secondStarted) })
				secondRelease.wait()
				return respond(ctx, textReply("result-two", llm.Usage{}), onDelta)
			case "third":
				return respond(ctx, textReply("result-three", llm.Usage{}), onDelta)
			default:
				return llm.ChatResponse{}, errors.New("unexpected child prompt")
			}
		}
		if hasSubagentResultMessage(req) {
			return respond(ctx, textReply("ack", llm.Usage{}), onDelta)
		}
		return llm.ChatResponse{}, errors.New("unexpected parent call")
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "multi result child", "first")
	waitForCondition(t, "first result", func() bool {
		parentDetail, err := h.rt.GetSession(parent.ID)
		if err != nil || parentDetail.Status != SessionStatusIdle {
			return false
		}
		childDetail, err := h.rt.GetSession(childID)
		if err != nil || childDetail.Status != SessionStatusIdle {
			return false
		}
		return len(subagentResults(parentDetail.Records)) == 1
	})
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "second"); err != nil {
		t.Fatalf("send second: %v", err)
	}
	awaitSignal(t, secondStarted)
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "third"); err != nil {
		t.Fatalf("send third: %v", err)
	}
	queued := mustSession(t, h, childID)
	if len(queued.QueuedInputs) != 1 || queued.QueuedInputs[0].Text != "third" {
		t.Fatalf("running child must queue task_send in mailbox: %+v", queued.QueuedInputs)
	}
	secondRelease.release()
	waitForCondition(t, "three results delivered", func() bool {
		parentDetail, err := h.rt.GetSession(parent.ID)
		if err != nil || parentDetail.Status != SessionStatusIdle {
			return false
		}
		childDetail, err := h.rt.GetSession(childID)
		if err != nil || childDetail.Status != SessionStatusIdle || len(childDetail.QueuedInputs) != 0 {
			return false
		}
		return len(subagentResults(parentDetail.Records)) == 3 && len(modelTexts(parentDetail.Records)) == 3
	})
	detail := mustSession(t, h, parent.ID)
	results := subagentResults(detail.Records)
	seenContents := map[string]int{}
	seenKeys := map[resultKey]int{}
	for _, res := range results {
		seenContents[res.Content]++
		seenKeys[resultKey{childID: res.Child, resultSeq: res.ResultSeq}]++
		if res.Child != childID || res.Status != record.SubagentStatusCompleted {
			t.Fatalf("unexpected result: %+v", res)
		}
	}
	for _, want := range []string{"result-one", "result-two", "result-three"} {
		if seenContents[want] != 1 {
			t.Fatalf("result %q seen %d times; all=%+v", want, seenContents[want], results)
		}
	}
	if len(seenKeys) != 3 {
		t.Fatalf("results must have distinct terminal seq identities: %+v", seenKeys)
	}
}

func TestMultipleChildrenStartImmediatelyWithoutConcurrencyCap(t *testing.T) {
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	prompts := []string{"p-one", "p-two", "p-three", "p-four"}
	var mu sync.Mutex
	started := map[string]bool{}
	for _, prompt := range prompts {
		started[prompt] = false
	}
	gate := newReleaseGate(t)
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isChildRequest(req) {
			msg := lastUserContent(req)
			mu.Lock()
			if _, ok := started[msg]; ok {
				started[msg] = true
			}
			mu.Unlock()
			gate.wait()
			return respond(ctx, textReply("done-"+msg, llm.Usage{}), onDelta)
		}
		if hasSubagentResultMessage(req) {
			return respond(ctx, textReply("ack", llm.Usage{}), onDelta)
		}
		return llm.ChatResponse{}, errors.New("unexpected call")
	})
	parent := h.createSession(t, "local")
	children := make([]string, 0, len(prompts))
	for _, prompt := range prompts {
		children = append(children, scheduleSubagent(t, h, parent.ID, "child "+prompt, prompt))
	}
	waitForCondition(t, "all children running without cap", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, prompt := range prompts {
			if !started[prompt] {
				return false
			}
		}
		return true
	})
	list, err := h.rt.ListSubagents(context.Background(), parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Subagents) != len(prompts) {
		t.Fatalf("subagent count = %d", len(list.Subagents))
	}
	for _, summary := range list.Subagents {
		if summary.Status != tool.SubagentRunning {
			t.Fatalf("child %s status = %s, want running", summary.ID, summary.Status)
		}
	}
	gate.release()
	waitForCondition(t, "all children settle and deliver", func() bool {
		detail, err := h.rt.GetSession(parent.ID)
		if err != nil || detail.Status != SessionStatusIdle {
			return false
		}
		if len(subagentResults(detail.Records)) != len(prompts) {
			return false
		}
		for _, childID := range children {
			child, err := h.rt.GetSession(childID)
			if err != nil || child.Status != SessionStatusIdle {
				return false
			}
		}
		return true
	})
}

func TestTaskInspectIsReadOnly(t *testing.T) {
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	holdStarted := make(chan struct{})
	holdRelease := newReleaseGate(t)
	var holdOnce sync.Once
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isChildRequest(req) {
			switch lastUserContent(req) {
			case "fast":
				return respond(ctx, textReply("fast done", llm.Usage{}), onDelta)
			case "hold":
				holdOnce.Do(func() { close(holdStarted) })
				holdRelease.wait()
				return respond(ctx, textReply("held done", llm.Usage{}), onDelta)
			case "queued-message":
				return respond(ctx, textReply("queued done", llm.Usage{}), onDelta)
			default:
				return llm.ChatResponse{}, errors.New("unexpected child prompt")
			}
		}
		if hasSubagentResultMessage(req) {
			return respond(ctx, textReply("ack", llm.Usage{}), onDelta)
		}
		return llm.ChatResponse{}, errors.New("unexpected parent call")
	})
	parent := h.createSession(t, "local")
	fastID := scheduleSubagent(t, h, parent.ID, "fast child", "fast")
	waitForCondition(t, "fast child settles", func() bool {
		detail, err := h.rt.GetSession(parent.ID)
		if err != nil || detail.Status != SessionStatusIdle {
			return false
		}
		child, err := h.rt.GetSession(fastID)
		if err != nil || child.Status != SessionStatusIdle {
			return false
		}
		return len(subagentResults(detail.Records)) == 1 && len(modelTexts(detail.Records)) == 1
	})
	beforeDetail := mustSession(t, h, fastID)
	beforeParent := mustSession(t, h, parent.ID)
	beforeBytes, err := os.ReadFile(h.sessionPath(fastID))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		inspection, err := h.rt.InspectSubagent(context.Background(), parent.ID, fastID)
		if err != nil {
			t.Fatal(err)
		}
		if inspection.Status != tool.SubagentIdle || inspection.Idle == nil || inspection.Running != nil {
			t.Fatalf("unexpected idle inspection: %+v", inspection)
		}
		if inspection.Idle.LastStatus != record.SubagentStatusCompleted || inspection.Idle.OutputBytes != len("fast done") || inspection.Idle.LastError != "" {
			t.Fatalf("unexpected idle state: %+v", inspection.Idle)
		}
		inspectCtx := tool.WithSubagentService(context.Background(), h.rt)
		inspectCtx = tool.WithCallerSessionID(inspectCtx, parent.ID)
		inspectRes := tool.NewInspectTool().Execute(inspectCtx, json.RawMessage(fmt.Sprintf(`{"task_id":%q}`, fastID)))
		if inspectRes.IsError || strings.Contains(inspectRes.Output, "fast done") || strings.Contains(inspectRes.Output, "last:") {
			t.Fatalf("task_inspect must not preview result content: %+v", inspectRes)
		}
	}
	afterDetail := mustSession(t, h, fastID)
	afterParent := mustSession(t, h, parent.ID)
	afterBytes, err := os.ReadFile(h.sessionPath(fastID))
	if err != nil {
		t.Fatal(err)
	}
	if len(afterDetail.Records) != len(beforeDetail.Records) || len(afterParent.Records) != len(beforeParent.Records) || string(afterBytes) != string(beforeBytes) {
		t.Fatalf("task_inspect must not mutate state: child records %d->%d parent %d->%d", len(beforeDetail.Records), len(afterDetail.Records), len(beforeParent.Records), len(afterParent.Records))
	}

	holdID := scheduleSubagent(t, h, parent.ID, "hold child", "hold")
	awaitSignal(t, holdStarted)
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, holdID, "queued-message"); err != nil {
		t.Fatal(err)
	}
	holdBefore := mustSession(t, h, holdID)
	holdBytesBefore, err := os.ReadFile(h.sessionPath(holdID))
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := h.rt.InspectSubagent(context.Background(), parent.ID, holdID)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Status != tool.SubagentRunning || inspection.Running == nil || inspection.Idle != nil {
		t.Fatalf("unexpected running inspection: %+v", inspection)
	}
	if inspection.Running.PendingMessages != 1 {
		t.Fatalf("pending messages = %d, want 1", inspection.Running.PendingMessages)
	}
	_, _ = h.rt.InspectSubagent(context.Background(), parent.ID, holdID)
	holdAfter := mustSession(t, h, holdID)
	holdBytesAfter, err := os.ReadFile(h.sessionPath(holdID))
	if err != nil {
		t.Fatal(err)
	}
	if len(holdAfter.Records) != len(holdBefore.Records) || len(holdAfter.QueuedInputs) != 1 || string(holdBytesAfter) != string(holdBytesBefore) {
		t.Fatalf("running task_inspect mutated child state")
	}
	holdRelease.release()
	waitForCondition(t, "held child and queued run settle", func() bool {
		child, err := h.rt.GetSession(holdID)
		if err != nil || child.Status != SessionStatusIdle || len(child.QueuedInputs) != 0 {
			return false
		}
		parentDetail, err := h.rt.GetSession(parent.ID)
		if err != nil || parentDetail.Status != SessionStatusIdle {
			return false
		}
		return len(subagentResults(parentDetail.Records)) == 3
	})
}

func TestManualCompactSuccessRestartDoesNotAppendInterrupted(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "SUMMARY"}}, nil
		}
		return respond(ctx, textReply("reply-"+lastUserContent(req), llm.Usage{}), onDelta)
	})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn one")
	h.chat(t, detail.ID, "turn two")
	entry, err := compactSession(h, detail.ID, "")
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if entry.ID == "" || entry.Trigger != agent.TriggerManual || entry.Summary != "SUMMARY" {
		t.Fatalf("unexpected compaction entry: %+v", entry)
	}
	before := mustSession(t, h, detail.ID)
	if before.Records[len(before.Records)-1].Kind != record.KindCompaction {
		t.Fatalf("compaction record must be terminal: %+v", before.Records[len(before.Records)-1])
	}
	requestsBeforeRestart := 0
	if r, ok := any(h.providers["p"]).(*scriptedProvider); ok {
		requestsBeforeRestart = r.requestCount()
	}
	restarted := h.restart(t)
	after := mustSession(t, restarted, detail.ID)
	if len(after.Records) != len(before.Records) || hasSystemVariant(after.Records, record.SystemInterrupted) {
		t.Fatalf("successful manual compaction must not be interrupted on restart: %+v", after.Records)
	}
	if open, _ := analyzeRuns(after.Records); open != "" {
		t.Fatalf("manual compaction run must be closed, open=%q", open)
	}
	if after.Status != SessionStatusIdle || restarted.providers["p"].requestCount() != requestsBeforeRestart {
		t.Fatalf("restart must not auto-start work: status=%s requests=%d->%d", after.Status, requestsBeforeRestart, restarted.providers["p"].requestCount())
	}
}

func TestFirstKeptMappingSkipsMetaAndSystemRecords(t *testing.T) {
	cfg := testConfig()
	cfg.Agent.Compaction.KeepRecentTokens = 1
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "SUMMARY"}}, nil
		}
		return respond(ctx, textReply("reply-"+lastUserContent(req), llm.Usage{}), onDelta)
	})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn one")
	patched := "Patched"
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &patched}); err != nil {
		t.Fatal(err)
	}
	h.chat(t, detail.ID, "turn two")
	before := mustSession(t, h, detail.ID)
	foundUserSeq := -1
	for i, rec := range before.Records {
		if rec.Kind == record.KindUser && rec.User != nil && rec.User.Text == "turn two" {
			foundUserSeq = i
		}
	}
	if foundUserSeq < 0 || before.Records[3].Kind != record.KindMeta {
		t.Fatalf("expected skipped meta record before kept user: %+v", before.Records)
	}
	entry, err := compactSession(h, detail.ID, "")
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if entry.FirstKept != foundUserSeq {
		t.Fatalf("first_kept = %d, want real record seq %d (skipping meta/system records)", entry.FirstKept, foundUserSeq)
	}
	after := mustSession(t, h, detail.ID)
	compactionRecord := after.Records[len(after.Records)-1]
	if compactionRecord.Kind != record.KindCompaction || compactionRecord.Compaction.FirstKept != foundUserSeq {
		t.Fatalf("persisted compaction first_kept mismatch: %+v", compactionRecord)
	}
	if _, err := loadStoredSession(h.st, detail.ID); err != nil {
		t.Fatalf("persisted compaction must load strictly: %v", err)
	}
	h.chat(t, detail.ID, "turn three")
	req := p.lastRequest()
	sawCheckpoint := false
	for _, m := range req.Messages {
		if strings.Contains(m.Content, "SUMMARY") {
			sawCheckpoint = true
		}
		if strings.Contains(m.Content, "turn one") || strings.Contains(m.Content, "reply-turn one") {
			t.Fatalf("compacted history must be removed from active window: %+v", req.Messages)
		}
	}
	if !sawCheckpoint {
		t.Fatalf("next request must include compaction checkpoint: %+v", req.Messages)
	}
}

func TestUsageBaselineRespectsCompactionSeq(t *testing.T) {
	now := time.Now().UTC()
	meta := newMetaRecord(store.SessionMeta{ID: "s", Model: "m", Shell: "auto", CreatedAt: now}, true)
	records := []record.Record{
		meta,
		userRecord("one", now),
		{Kind: record.KindModel, TS: now, Model: &record.Model{Text: "r1", Usage: record.Usage{TotalTokens: 850}}},
		{Kind: record.KindCompaction, TS: now, Compaction: &record.CompactionEntry{ID: "c1", Trigger: agent.TriggerManual, Summary: "s", FirstKept: 1}},
		{Kind: record.KindModel, TS: now, Model: &record.Model{Text: "r2", Usage: record.Usage{TotalTokens: 10}}},
	}
	history, previous, base, latest, err := activeWindow(records)
	if err != nil {
		t.Fatal(err)
	}
	if base != 1 || latest != 3 || len(history) != 4 || previous == nil || previous.FirstKept != 1 {
		t.Fatalf("unexpected active window: base=%d latest=%d len=%d previous=%+v", base, latest, len(history), previous)
	}
	baseline := usageBaseline(records, base, latest)
	if baseline == nil || baseline.Usage.TotalTokens != 10 || baseline.Seq != 4 {
		t.Fatalf("baseline after compaction = %+v, want usage 10 at seq 4", baseline)
	}
	pre := records[:4]
	historyPre, _, basePre, latestPre, err := activeWindow(pre)
	if err != nil {
		t.Fatal(err)
	}
	if len(historyPre) == 0 || basePre != 1 {
		t.Fatalf("unexpected pre window: base=%d len=%d", basePre, len(historyPre))
	}
	if got := usageBaseline(pre, basePre, latestPre); got != nil {
		t.Fatalf("usage measured before the compaction must be ignored, got %+v", got)
	}
}

func TestTitleDerivedFromFirstUserAndClearedPatchReverts(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(textReply("ok", llm.Usage{}))
	detail := h.createSession(t, "local")
	if detail.Title != "" {
		t.Fatalf("new session title = %q, want empty", detail.Title)
	}
	h.chat(t, detail.ID, "  first   user\n message ")
	derived := "first user message"
	got := mustSession(t, h, detail.ID)
	if got.Title != derived || got.Records[0].Meta.Title != "" {
		t.Fatalf("title must derive from first user record: title=%q meta=%q", got.Title, got.Records[0].Meta.Title)
	}
	explicit := "Explicit Name"
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &explicit}); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, h, detail.ID); got.Title != explicit {
		t.Fatalf("explicit title = %q", got.Title)
	}
	empty := ""
	summary, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &empty})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Title != derived {
		t.Fatalf("clearing title must revert to derived %q, got %q", derived, summary.Title)
	}
	bodyAfterClear := mustSession(t, h, detail.ID)
	if bodyAfterClear.Title != derived {
		t.Fatalf("detail title after clear = %q", bodyAfterClear.Title)
	}
	persisted, err := loadStoredSession(h.st, detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Meta.Title != "" {
		t.Fatalf("cleared title must store empty override, got %q", persisted.Meta.Title)
	}
	restarted := h.restart(t)
	if got := mustSession(t, restarted, detail.ID); got.Title != derived {
		t.Fatalf("title after restart = %q, want %q", got.Title, derived)
	}
	if list := restarted.rt.ListSessions(); len(list) != 1 || list[0].Title != derived {
		t.Fatalf("list title after restart = %+v", list)
	}

	noUser := h.createSession(t, "local")
	title := "Temp"
	if _, err := h.rt.PatchSession(context.Background(), noUser.ID, PatchSessionInput{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.rt.PatchSession(context.Background(), noUser.ID, PatchSessionInput{Title: &empty}); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, h, noUser.ID); got.Title != "" {
		t.Fatalf("session with no user records must revert to empty title, got %q", got.Title)
	}
}

func TestRestartClosesUnansweredToolCallsAndInterruptsOpenRun(t *testing.T) {
	const id = "0123456789abcd01"
	h := newSeededSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}}, func(st *store.Store, workdir string) {
		now := time.Now().UTC()
		if err := st.CreateSession(store.SessionMeta{ID: id, Workdir: workdir, Model: "local", Shell: "auto", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AppendRecord(id, userRecord("go", now)); err != nil {
			t.Fatal(err)
		}
		modelRec := record.Record{Kind: record.KindModel, TS: now, Model: &record.Model{
			ToolCalls: []record.ToolCall{{ID: "call_1", Name: "read", Arguments: `{"path":"missing.txt"}`}},
		}}
		if _, _, err := st.AppendRecord(id, modelRec); err != nil {
			t.Fatal(err)
		}
	})
	detail, err := h.rt.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if got := recordRoles(detail.Records); got != "user,assistant,tool,system" {
		t.Fatalf("unexpected recovered roles: %s", got)
	}
	wantTool := record.NotRunToolContent("interrupted by restart")
	toolRec := detail.Records[3]
	if toolRec.Kind != record.KindTool || toolRec.Tool == nil || toolRec.Tool.CallID != "call_1" || toolRec.Tool.Name != "read" || !toolRec.Tool.IsError || toolRec.Tool.Content != wantTool {
		t.Fatalf("recovered tool record = %+v, want %q", toolRec, wantTool)
	}
	sys := detail.Records[4].System
	if sys == nil || sys.Variant != record.SystemInterrupted || sys.Message != "run interrupted by restart" {
		t.Fatalf("recovered terminal = %+v", sys)
	}
	if detail.Status != SessionStatusIdle {
		t.Fatalf("status = %s", detail.Status)
	}
	h.providers["p"].setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if dangling := unansweredCallIDsFromMessages(req.Messages); len(dangling) > 0 {
			return llm.ChatResponse{}, fmt.Errorf("dangling tool calls %v", dangling)
		}
		return respond(ctx, textReply("after", llm.Usage{}), onDelta)
	})
	h.chat(t, id, "next")
}

func TestTrailingWakeSubagentResultCrashRecoversInterrupted(t *testing.T) {
	const id = "0123456789abcd02"
	h := newSeededSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}}, func(st *store.Store, workdir string) {
		now := time.Now().UTC()
		if err := st.CreateSession(store.SessionMeta{ID: id, Workdir: workdir, Model: "local", Shell: "auto", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		records := []record.Record{
			userRecord("start", now),
			{Kind: record.KindModel, TS: now.Add(time.Second), Model: &record.Model{Text: "done"}},
			{Kind: record.KindSystem, TS: now.Add(2 * time.Second), System: &record.System{
				Variant: record.SystemSubagentResult,
				Result: &record.SubagentResult{
					Child: "abcdef0123456789", ResultSeq: 2, Agent: "general", Title: "child", Status: record.SubagentStatusCompleted, Content: "child done", Bytes: 10,
				},
			}},
		}
		for _, rec := range records {
			if _, _, err := st.AppendRecord(id, rec); err != nil {
				t.Fatal(err)
			}
		}
	})
	detail, err := h.rt.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	last := detail.Records[len(detail.Records)-1]
	if last.Kind != record.KindSystem || last.System == nil || last.System.Variant != record.SystemInterrupted || last.System.Message != "run interrupted by restart" {
		t.Fatalf("trailing wake subagent_result must recover as interrupted, got %+v", last)
	}
	if open, _ := analyzeRuns(detail.Records); open != "" {
		t.Fatalf("recovered run must be closed, open=%q", open)
	}
	if detail.Status != SessionStatusIdle || h.providers["p"].requestCount() != 0 {
		t.Fatalf("recovered session must stay idle without provider call")
	}
}

func TestTaskToolCreateAndWakeIntegration(t *testing.T) {
	provider := &scriptedProvider{}
	taskTool, err := tool.NewTaskTool(func() []tool.SubagentAgent {
		return []tool.SubagentAgent{{Name: "general", Description: "General-purpose agent."}}
	}, func() int { return 1 })
	if err != nil {
		t.Fatal(err)
	}
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": provider},
		taskTool, tool.NewSendTool(), tool.NewStopTool(), tool.NewListTool(), tool.NewInspectTool(),
	)
	parent := h.createSession(t, "local")
	var mu sync.Mutex
	parentCalls := 0
	var childReq llm.ChatRequest
	provider.setHandler(func(_ context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isChildRequest(req) {
			mu.Lock()
			childReq = req
			mu.Unlock()
			return respond(context.Background(), textReply("child finished", llm.Usage{}), onDelta)
		}
		if hasSubagentResultMessage(req) {
			return respond(context.Background(), textReply("resumed done", llm.Usage{}), onDelta)
		}
		mu.Lock()
		parentCalls++
		call := parentCalls
		mu.Unlock()
		if call == 1 {
			return respond(context.Background(), reply{tools: []llm.ToolCall{{
				ID:        "call_task_1",
				Name:      "task_create",
				Arguments: `{"description":"Check task","prompt":"Report the answer"}`,
			}}}, onDelta)
		}
		return respond(context.Background(), textReply("waiting", llm.Usage{}), onDelta)
	})
	events := h.chat(t, parent.ID, "delegate this")
	childID := ""
	for _, ev := range events {
		if ev.Type == agent.EventToolResult && ev.ToolName == "task_create" && !ev.IsError {
			for _, line := range strings.Split(ev.Output, "\n") {
				if id, ok := strings.CutPrefix(line, "task_id: "); ok {
					childID = strings.TrimSpace(id)
				}
			}
		}
	}
	if childID == "" {
		t.Fatalf("expected task_create result with task_id, got %+v", events)
	}
	waitForCondition(t, "child result and parent wake", func() bool {
		detail, err := h.rt.GetSession(parent.ID)
		if err != nil || detail.Status != SessionStatusIdle {
			return false
		}
		results := subagentResults(detail.Records)
		if len(results) != 1 || results[0].Child != childID || results[0].Content != "child finished" {
			return false
		}
		texts := modelTexts(detail.Records)
		sawWaiting, sawResumed := false, false
		for _, text := range texts {
			if text == "waiting" {
				sawWaiting = true
			}
			if text == "resumed done" {
				sawResumed = true
			}
		}
		return sawWaiting && sawResumed
	})
	child, err := h.rt.GetSession(childID)
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentID != parent.ID || child.Agent != "general" || child.Title != "Check task" {
		t.Fatalf("child metadata mismatch: %+v", child)
	}
	if !strings.Contains(recordRoles(child.Records), "assistant") {
		t.Fatalf("child run must complete: %s", recordRoles(child.Records))
	}
	mu.Lock()
	req := childReq
	mu.Unlock()
	if len(req.Messages) != 2 || req.Messages[1].Role != llm.RoleUser || req.Messages[1].Content != "Report the answer" {
		t.Fatalf("child request must be fresh system+prompt, got %+v", req.Messages)
	}
	if !strings.Contains(req.Messages[0].Content, "You are a general-purpose subagent") {
		t.Fatalf("child prompt missing configured instructions")
	}
	tools := requestToolNames(req)
	for _, forbidden := range []string{"task_create", "task_send", "task_stop", "task_list", "task_inspect", "task_wait"} {
		for _, name := range tools {
			if name == forbidden {
				t.Fatalf("child at max depth must not get %s; tools=%v", forbidden, tools)
			}
		}
	}
}

func TestAutoCompactionInsideAgentRunKeepsRunOpenWithTerminalModel(t *testing.T) {
	cfg := testConfig()
	cfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1", ContextWindow: 1000}
	cfg.Agent.Compaction.ReserveTokens = 500
	cfg.Agent.Compaction.KeepRecentTokens = 1
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "SUMMARY"}}, nil
		}
		if lastUserContent(req) == "first" {
			return respond(ctx, textReply(strings.Repeat("a", 300), llm.Usage{TotalTokens: 950}), onDelta)
		}
		return respond(ctx, textReply("after compact", llm.Usage{TotalTokens: 20}), onDelta)
	})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "first")
	h.chat(t, detail.ID, "second")
	after := mustSession(t, h, detail.ID)
	foundCompaction := false
	for _, rec := range after.Records {
		if rec.Kind == record.KindCompaction && rec.Compaction != nil && rec.Compaction.Trigger == agent.TriggerAuto {
			foundCompaction = true
		}
	}
	if !foundCompaction {
		t.Fatalf("expected auto compaction record: %s", recordRoles(after.Records))
	}
	last := after.Records[len(after.Records)-1]
	if last.Kind != record.KindModel || last.Model == nil || last.Model.Text != "after compact" || len(last.Model.ToolCalls) != 0 {
		t.Fatalf("auto compaction must not terminate the run; last=%+v", last)
	}
	open, _ := analyzeRuns(after.Records)
	if open != "" {
		t.Fatalf("completed run after auto compaction must be closed, open=%q", open)
	}
	restarted := h.restart(t)
	reloaded := mustSession(t, restarted, detail.ID)
	if hasSystemVariant(reloaded.Records, record.SystemInterrupted) || len(reloaded.Records) != len(after.Records) {
		t.Fatalf("restart after internal auto compaction must not append interrupted: %+v", reloaded.Records)
	}
}

func TestCanceledActiveRunRejectsTaskCreateAndSend(t *testing.T) {
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	parent := h.createSession(t, "local")
	h.rt.mu.Lock()
	sess := h.rt.sessions[parent.ID]
	sess.active = &run{id: "run_canceled", kind: RunKindChat, cancelRequested: true, startedAt: time.Now().UTC()}
	h.rt.mu.Unlock()
	t.Cleanup(func() {
		h.rt.mu.Lock()
		sess.active = nil
		h.rt.mu.Unlock()
	})
	if _, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{Description: "d", Prompt: "p"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("task_create from canceled active run: got %v, want context.Canceled", err)
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, "missing", "hello"); !errors.Is(err, context.Canceled) {
		t.Fatalf("task_send from canceled active run: got %v, want context.Canceled", err)
	}
}

func TestBusyCompactQueuesInMailbox(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan struct{})
	var once sync.Once
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{}, errors.New("compaction must not run while canceled")
		}
		once.Do(func() { close(started) })
		<-ctx.Done()
		return llm.ChatResponse{}, ctx.Err()
	})
	detail := h.createSession(t, "local")
	if _, err := h.rt.StartChat(detail.ID, "hold"); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, started)
	accepted, err := h.rt.StartCompact(detail.ID, "focus")
	if err != nil {
		t.Fatal(err)
	}
	if accepted.State != InputStateQueued || accepted.Kind != InputKindCompact || accepted.Text != "focus" || accepted.Seq == 0 {
		t.Fatalf("busy compact accepted = %+v", accepted)
	}
	snap := mustSession(t, h, detail.ID)
	if len(snap.QueuedInputs) != 1 || snap.QueuedInputs[0].Kind != InputKindCompact || snap.QueuedInputs[0].Text != "focus" || snap.QueuedInputs[0].Seq != accepted.Seq {
		t.Fatalf("queued compact snapshot = %+v", snap.QueuedInputs)
	}
	if _, err := h.rt.CancelSession(detail.ID); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, "canceled session clears queued compact", func() bool {
		d, err := h.rt.GetSession(detail.ID)
		return err == nil && d.Status == SessionStatusIdle && len(d.QueuedInputs) == 0 && hasSystemVariant(d.Records, record.SystemCanceled)
	})
}
