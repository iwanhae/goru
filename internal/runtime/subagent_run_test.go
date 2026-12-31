package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

func TestSubagentChildFreshContextFilteredToolsPromptAndUsage(t *testing.T) {
	cfg := subagentTestConfig(2)
	cfg.Agent.SystemPrompt = "PARENT_SYSTEM_PROMPT"
	maxSteps := 7
	cfg.Agent.Subagents.Agents = map[string]store.SubagentConfig{
		"worker": {
			Description: "worker agent",
			Prompt:      "WORKER_INSTRUCTIONS",
			Tools:       []string{"read", "write", "edit"},
			Model:       "alt",
			MaxSteps:    &maxSteps,
		},
	}
	var extra []tool.Tool
	for _, name := range store.SubagentManagementToolNames() {
		extra = append(extra, &testStubTool{name: name})
	}
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}}, extra...)
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		switch {
		case last == "parent secret":
			return respond(ctx, textReply("parent reply secret", llm.Usage{TotalTokens: 11}), onDelta)
		case last == "child task prompt":
			tail := req.Messages[len(req.Messages)-1]
			if tail.Role == llm.RoleTool {
				return respond(ctx, textReply("child final answer", llm.Usage{TotalTokens: 42}), onDelta)
			}
			return respond(ctx, toolReply("tc-write", "write", `{"path":"child.txt","content":"child wrote"}`, llm.Usage{TotalTokens: 20}), onDelta)
		case strings.HasPrefix(last, "<subagent-result"):
			return respond(ctx, textReply("parent acknowledged", llm.Usage{TotalTokens: 3}), onDelta)
		default:
			return llm.ChatResponse{}, errors.New("unexpected prompt " + last)
		}
	})
	parent := h.createSession(t, "local")
	shellChoice := "sh"
	if _, err := h.rt.PatchSession(context.Background(), parent.ID, PatchSessionInput{Shell: &shellChoice}); err != nil {
		t.Fatalf("patch parent shell: %v", err)
	}
	h.chat(t, parent.ID, "parent secret")

	scheduled, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{
		Description:  "worker task",
		Prompt:       "child task prompt",
		SubagentType: "worker",
	})
	if err != nil {
		t.Fatalf("schedule worker: %v", err)
	}
	childID := scheduled.ID
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	waitForCondition(t, "parent resume acknowledgement", func() bool {
		detail, err := h.rt.GetSession(parent.ID)
		if err != nil {
			return false
		}
		for i := range detail.Messages {
			if detail.Messages[i].Content == "parent acknowledged" {
				return true
			}
		}
		return false
	})

	p.mu.Lock()
	requests := append([]llm.ChatRequest(nil), p.requests...)
	p.mu.Unlock()
	var childRequests []llm.ChatRequest
	var parentChatRequest llm.ChatRequest
	var parentResumeRequest llm.ChatRequest
	for _, req := range requests {
		switch req.SessionID {
		case childID:
			childRequests = append(childRequests, req)
		case parent.ID:
			if strings.HasPrefix(lastUserContent(req), "<subagent-result") {
				parentResumeRequest = req
			} else if lastUserContent(req) == "parent secret" {
				parentChatRequest = req
			}
		}
	}
	if len(childRequests) != 2 {
		t.Fatalf("expected two child requests, got %d", len(childRequests))
	}
	first := childRequests[0]
	if first.Model != "m2" {
		t.Fatalf("child must use the configured subagent model alt/m2, got %q", first.Model)
	}
	if got := strings.Join(requestToolNames(first), ","); got != "read,write,edit" {
		t.Fatalf("child registry must contain only configured base tools, got %s", got)
	}
	systemPrompt := chatRequestSystemPrompt(first)
	for _, want := range []string{
		`<subagent name="worker">`,
		"You are a focused subagent working for a parent agent.",
		"WORKER_INSTRUCTIONS",
		"Shell: sh (sh -c)",
	} {
		if !strings.Contains(systemPrompt, want) {
			t.Fatalf("child system prompt missing %q:\n%s", want, systemPrompt)
		}
	}
	if strings.Contains(systemPrompt, "PARENT_SYSTEM_PROMPT") {
		t.Fatalf("child system prompt must use subagent framing, not parent system prompt:\n%s", systemPrompt)
	}
	if got := requestRoles(first); got != "system,user" {
		t.Fatalf("first child request must contain only system and task prompt, got %s", got)
	}
	if strings.Contains(messageContents(first), "parent secret") || strings.Contains(messageContents(first), "parent reply secret") {
		t.Fatalf("child must never receive parent history: %s", messageContents(first))
	}
	for _, req := range childRequests {
		names := requestToolNames(req)
		for _, management := range store.SubagentManagementToolNames() {
			for _, name := range names {
				if name == management {
					t.Fatalf("child request exposes management tool %q: %v", management, names)
				}
			}
		}
	}
	parentNames := requestToolNames(parentChatRequest)
	parentHasTask := false
	for _, name := range parentNames {
		if name == "task_create" {
			parentHasTask = true
		}
	}
	if !parentHasTask {
		t.Fatalf("parent registry should include management tools, got %v", parentNames)
	}
	if parentResumeRequest.SessionID != parent.ID || !strings.Contains(lastUserContent(parentResumeRequest), "child final answer") {
		t.Fatalf("parent resume request missing child result: %+v", parentResumeRequest)
	}

	child, err := h.rt.GetSession(childID)
	if err != nil {
		t.Fatalf("get child session: %v", err)
	}
	if child.ParentID != parent.ID || child.Agent != "worker" || child.Model != "alt" || child.Shell != "sh" || child.Status != string(tool.SubagentIdle) {
		t.Fatalf("unexpected child session metadata: %+v", child)
	}
	if child.Title != "worker task" || storedRoles(child.Messages) != "user,assistant,tool,assistant" {
		t.Fatalf("unexpected child transcript: title=%q roles=%s", child.Title, storedRoles(child.Messages))
	}
	finalChild := child.Messages[len(child.Messages)-1]
	if finalChild.Content != "child final answer" || finalChild.Usage == nil || finalChild.Usage.TotalTokens != 42 {
		t.Fatalf("child final assistant entry must carry child usage: %+v", finalChild)
	}
	content, err := os.ReadFile(filepath.Join(h.workdir, "child.txt"))
	if err != nil || string(content) != "child wrote" {
		t.Fatalf("child tool side effect missing: %q err=%v", content, err)
	}

	parentDetail, err := h.rt.GetSession(parent.ID)
	if err != nil {
		t.Fatalf("get parent: %v", err)
	}
	if storedRoles(parentDetail.Messages) != "user,assistant,,assistant" {
		t.Fatalf("unexpected parent roles after resume: %s", storedRoles(parentDetail.Messages))
	}
	notification := parentDetail.Messages[2]
	if notification.Kind != store.MessageKindSubagentResult || notification.Role != "" || notification.SubagentResult == nil || notification.SubagentResult.IsError || notification.SubagentResult.Status != store.SubagentStatusCompleted {
		t.Fatalf("parent resume must persist a structured non-error subagent_result entry: %+v", notification)
	}
	for _, entry := range parentDetail.Messages {
		if entry.Usage != nil && entry.Usage.TotalTokens == 42 {
			t.Fatalf("child usage leaked into parent session: %+v", entry)
		}
	}
}

func TestSubagentNotificationTruncationAndSanitization(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	longResult := "HEAD-MARKER-" + strings.Repeat("가", 1500) + "-TAIL-MARKER"
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "<subagent-result") {
			return respond(ctx, textReply("ok", llm.Usage{}), onDelta)
		}
		return respond(ctx, textReply(longResult, llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "bad \"quote\"\nline", "long task")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	waitForCondition(t, "parent notification entry", func() bool {
		return len(sessionNotificationEntries(t, h, parent.ID)) == 1
	})
	entries := sessionNotificationEntries(t, h, parent.ID)
	if entries[0].Role != "" || entries[0].Content != "" || entries[0].SubagentResult == nil {
		t.Fatalf("notification must be stored as a structured subagent_result, got %+v", entries[0])
	}
	res := entries[0].SubagentResult
	if res.TaskID != childID || res.Agent != store.GeneralSubagentName || res.Title != "bad \"quote\"\nline" || res.Status != store.SubagentStatusCompleted {
		t.Fatalf("unexpected structured notification metadata: %+v", res)
	}
	if !res.Truncated || res.OutputBytes != len(longResult) || res.IsError {
		t.Fatalf("expected truncated=true and full output_bytes=%d, got %+v", len(longResult), res)
	}
	if !utf8.ValidString(res.Content) {
		t.Fatal("notification content must remain valid UTF-8")
	}
	if len(res.Content) > notificationMaxBytes || !strings.Contains(res.Content, "HEAD-MARKER-") || !strings.Contains(res.Content, "-TAIL-MARKER") || !strings.Contains(res.Content, "Call task_inspect with task_id=") || !strings.Contains(res.Content, childID) {
		t.Fatalf("truncated body must keep head, tail, and task_inspect note within bound: len=%d %s", len(res.Content), res.Content)
	}
	p.mu.Lock()
	requests := append([]llm.ChatRequest(nil), p.requests...)
	p.mu.Unlock()
	var wireContent string
	for _, req := range requests {
		if req.SessionID == parent.ID && strings.HasPrefix(lastUserContent(req), "<subagent-result") {
			wireContent = lastUserContent(req)
		}
	}
	if wireContent == "" {
		t.Fatal("expected parent resume LLM request with projected <subagent-result>")
	}
	header := strings.SplitN(wireContent, "\n", 2)[0]
	if !strings.Contains(header, `task_id="`+childID+`"`) || !strings.Contains(header, `agent="general"`) || !strings.Contains(header, `title="bad &quot;quote&quot; line"`) || !strings.Contains(header, `status="completed"`) || !strings.Contains(header, `truncated="true"`) {
		t.Fatalf("unexpected projected wire header: %s", header)
	}
}

func TestSubagentScheduleCapsTitle(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	parent := h.createSession(t, "local")
	longDescription := strings.Repeat("d", 500)
	childID := scheduleSubagent(t, h, parent.ID, longDescription, "child work")
	child, err := h.rt.GetSession(childID)
	if err != nil {
		t.Fatal(err)
	}
	if got := utf8.RuneCountInString(child.Title); got > userTitleMaxRunes || !strings.HasSuffix(child.Title, "...") {
		t.Fatalf("child title must be capped to %d runes, got %d %q", userTitleMaxRunes, got, child.Title)
	}
}

func TestSubagentFailureNotificationAndIdleError(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	failureText := "boom " + strings.Repeat("오류", 800)
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "<subagent-result") {
			return respond(ctx, textReply("ok", llm.Usage{}), onDelta)
		}
		return llm.ChatResponse{}, errors.New(failureText)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "failing task", "fail task")
	idle := awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	if idle.Idle == nil || idle.Idle.LastError == "" || len(idle.Idle.LastError) > idleErrorMaxBytes || !utf8.ValidString(idle.Idle.LastError) {
		t.Fatalf("unexpected failure idle error: %+v", idle.Idle)
	}
	waitForCondition(t, "failure notification", func() bool {
		return len(sessionNotificationEntries(t, h, parent.ID)) == 1
	})
	entry := sessionNotificationEntries(t, h, parent.ID)[0]
	if entry.SubagentResult == nil || !entry.SubagentResult.IsError || entry.SubagentResult.Status != store.SubagentStatusFailed || !utf8.ValidString(entry.SubagentResult.Content) {
		t.Fatalf("failure notification must be marked error and stay valid UTF-8: %+v", entry)
	}
	if !entry.SubagentResult.Truncated || !strings.Contains(entry.SubagentResult.Content, "Call task_inspect with task_id=") || !strings.Contains(entry.SubagentResult.Content, childID) || !strings.Contains(entry.SubagentResult.Content, "boom") {
		t.Fatalf("unexpected failure notification content: %+v", entry.SubagentResult)
	}
}

func TestSubagentFailureWithMailboxDefersNotificationUntilSettled(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	firstStarted := make(chan struct{})
	releaseFirst := newReleaseGate(t)
	var mu sync.Mutex
	childCalls := 0
	parentResumes := 0
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "<subagent-result") {
			mu.Lock()
			parentResumes++
			mu.Unlock()
			return respond(ctx, textReply("parent ack", llm.Usage{}), onDelta)
		}
		mu.Lock()
		childCalls++
		mu.Unlock()
		switch last {
		case "first":
			close(firstStarted)
			releaseFirst.wait()
			return llm.ChatResponse{}, errors.New("first failed")
		case "second":
			return respond(ctx, textReply("second done", llm.Usage{}), onDelta)
		default:
			return llm.ChatResponse{}, errors.New("unexpected prompt " + last)
		}
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "failure with mailbox", "first")
	select {
	case <-firstStarted:
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for first child turn")
	}
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "second"); err != nil {
		t.Fatalf("send follow-up: %v", err)
	}
	releaseFirst.release()
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	waitForCondition(t, "batched notifications and resume", func() bool {
		return len(sessionNotificationEntries(t, h, parent.ID)) == 2
	})
	entries := sessionNotificationEntries(t, h, parent.ID)
	if entries[0].SubagentResult == nil || !entries[0].SubagentResult.IsError || !strings.Contains(entries[0].SubagentResult.Content, "first failed") {
		t.Fatalf("first notification must be the deferred failure: %+v", entries[0])
	}
	if entries[1].SubagentResult == nil || entries[1].SubagentResult.IsError || !strings.Contains(entries[1].SubagentResult.Content, "second done") {
		t.Fatalf("second notification must be the settled result: %+v", entries[1])
	}
	waitForCondition(t, "parent resume after settle", func() bool {
		mu.Lock()
		resumes := parentResumes
		mu.Unlock()
		if resumes != 1 {
			return false
		}
		detail, err := h.rt.GetSession(parent.ID)
		return err == nil && sessionHasAssistantContent(detail, "parent ack")
	})
	mu.Lock()
	resumes := parentResumes
	calls := childCalls
	mu.Unlock()
	if calls != 2 || resumes != 1 {
		t.Fatalf("child calls=%d resumes=%d, want 2 and 1", calls, resumes)
	}
}

func TestSubagentParentBusyRequeuesNotificationWithoutSpin(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	parentStarted := make(chan struct{})
	parentGate := newReleaseGate(t)
	var mu sync.Mutex
	resumeCalls := 0
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		switch {
		case last == "hold-parent":
			close(parentStarted)
			parentGate.wait()
			return respond(ctx, textReply("parent chat reply", llm.Usage{}), onDelta)
		case last == "child work":
			return respond(ctx, textReply("child result", llm.Usage{}), onDelta)
		case strings.HasPrefix(last, "<subagent-result"):
			mu.Lock()
			resumeCalls++
			mu.Unlock()
			return respond(ctx, textReply("parent resume reply", llm.Usage{}), onDelta)
		default:
			return llm.ChatResponse{}, errors.New("unexpected prompt " + last)
		}
	})
	parent := h.createSession(t, "local")
	held := startChat(h, parent.ID, "hold-parent")
	awaitSignal(t, parentStarted)
	childID := scheduleSubagent(t, h, parent.ID, "busy task", "child work")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	waitForCondition(t, "parent resume job to wait for busy parent", func() bool {
		s := h.rt.scheduler
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, job := range s.queue {
			if job.kind == jobParentResume && job.target == parent.ID && job.waiting {
				return true
			}
		}
		return false
	})
	time.Sleep(150 * time.Millisecond)
	if got := p.requestCount(); got != 2 {
		t.Fatalf("waiting resume job must not spin provider calls, got %d", got)
	}
	parentGate.release()
	outcome := await(t, "held parent chat", held)
	if outcome.err != nil {
		t.Fatalf("held parent chat failed: %v", outcome.err)
	}
	waitForCondition(t, "resumed parent turn", func() bool {
		mu.Lock()
		calls := resumeCalls
		mu.Unlock()
		if calls != 1 {
			return false
		}
		detail, err := h.rt.GetSession(parent.ID)
		if err != nil {
			return false
		}
		for i := range detail.Messages {
			if detail.Messages[i].Kind == store.MessageKindSubagentResult && detail.Messages[i].SubagentResult != nil && detail.Messages[i].SubagentResult.Content != "" && i+1 < len(detail.Messages) && detail.Messages[i+1].Content == "parent resume reply" {
				return true
			}
		}
		return false
	})
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	calls := resumeCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected exactly one resumed parent turn, got %d", calls)
	}
	detail, err := h.rt.GetSession(parent.ID)
	if err != nil {
		t.Fatalf("get parent: %v", err)
	}
	if storedRoles(detail.Messages) != "user,assistant,,assistant" {
		t.Fatalf("unexpected parent transcript after resume: %s", storedRoles(detail.Messages))
	}
	notification := detail.Messages[2]
	if notification.Kind != store.MessageKindSubagentResult || notification.SubagentResult == nil || notification.SubagentResult.IsError || !strings.Contains(notification.SubagentResult.Content, "child result") {
		t.Fatalf("unexpected persisted resume notification: %+v", notification)
	}
	var resumeRequest llm.ChatRequest
	p.mu.Lock()
	requests := append([]llm.ChatRequest(nil), p.requests...)
	p.mu.Unlock()
	for _, req := range requests {
		if req.SessionID == parent.ID && strings.HasPrefix(lastUserContent(req), "<subagent-result") {
			resumeRequest = req
		}
	}
	if got := requestRoles(resumeRequest); got != "system,user,assistant,user" {
		t.Fatalf("resume request must include parent history then notification, got roles %s", got)
	}
	if !strings.Contains(lastUserContent(resumeRequest), "child result") {
		t.Fatalf("resume request last message must be the notification: %+v", resumeRequest)
	}
}

func TestSubagentUserTurnConsumesPendingNotificationsAtomically(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan string, 10)
	gateB := make(chan struct{})
	gateC := make(chan struct{})
	var mu sync.Mutex
	resumeCalls := 0
	parentCalls := 0
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "<subagent-result") {
			mu.Lock()
			resumeCalls++
			mu.Unlock()
			return respond(ctx, textReply("unexpected resume", llm.Usage{}), onDelta)
		}
		if last == "user prompt" {
			mu.Lock()
			parentCalls++
			mu.Unlock()
			return respond(ctx, textReply("parent reply", llm.Usage{}), onDelta)
		}
		started <- last
		switch last {
		case "first":
			select {
			case <-gateB:
				return respond(ctx, textReply("first result", llm.Usage{}), onDelta)
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
		case "queued-hold":
			select {
			case <-gateC:
				return respond(ctx, textReply("queued result", llm.Usage{}), onDelta)
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
		default:
			return llm.ChatResponse{}, errors.New("unexpected prompt " + last)
		}
	})
	parent := h.createSession(t, "local")
	scheduleSubagent(t, h, parent.ID, "first task", "first")
	select {
	case got := <-started:
		if got != "first" {
			t.Fatalf("expected first child prompt, got %q", got)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for first child")
	}
	holdChild := scheduleSubagent(t, h, parent.ID, "hold task", "queued-hold")
	close(gateB)
	select {
	case got := <-started:
		if got != "queued-hold" {
			t.Fatalf("expected queued-hold child to start ahead of resume, got %q", got)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("timed out waiting for queued-hold child")
	}
	waitForCondition(t, "pending parent resume job", func() bool {
		s := h.rt.scheduler
		s.mu.Lock()
		defer s.mu.Unlock()
		job := s.resumeJobs[parent.ID]
		return job != nil && !job.running
	})
	linesBefore := countLines(t, h.sessionPath(parent.ID))
	h.chat(t, parent.ID, "user prompt")
	linesAfter := countLines(t, h.sessionPath(parent.ID))
	if linesAfter != linesBefore+2 {
		t.Fatalf("notification and user message must persist in one atomic turn record, lines %d -> %d", linesBefore, linesAfter)
	}
	detail, err := h.rt.GetSession(parent.ID)
	if err != nil {
		t.Fatalf("get parent: %v", err)
	}
	if detail.Title != "user prompt" {
		t.Fatalf("title must derive from user message, not notification: %q", detail.Title)
	}
	if len(detail.Messages) != 3 {
		t.Fatalf("expected notification, user message, and assistant reply, got %+v", detail.Messages)
	}
	if detail.Messages[0].Kind != store.MessageKindSubagentResult || detail.Messages[0].SubagentResult == nil || !strings.Contains(detail.Messages[0].SubagentResult.Content, "first result") {
		t.Fatalf("expected leading subagent_result entry, got %+v", detail.Messages[0])
	}
	if detail.Messages[1].Kind != "" || detail.Messages[1].Content != "user prompt" {
		t.Fatalf("expected user message after notification, got %+v", detail.Messages[1])
	}
	p.mu.Lock()
	requests := append([]llm.ChatRequest(nil), p.requests...)
	p.mu.Unlock()
	var userRequest llm.ChatRequest
	for _, req := range requests {
		if req.SessionID == parent.ID && lastUserContent(req) == "user prompt" {
			userRequest = req
		}
	}
	if got, want := requestRoles(userRequest), "system,user,user"; got != want {
		t.Fatalf("chat request must include notification then user message, got roles %s want %s", got, want)
	}
	if !strings.Contains(messageContents(userRequest), "first result") || !strings.HasSuffix(messageContents(userRequest), "user:user prompt") {
		t.Fatalf("unexpected chat history order: %s", messageContents(userRequest))
	}
	if stopped, err := h.rt.StopSubagent(context.Background(), parent.ID, holdChild); err != nil || !stopped {
		t.Fatalf("stop held child: stopped=%v err=%v", stopped, err)
	}
	awaitChildStatus(t, h, parent.ID, holdChild, tool.SubagentIdle)
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	gotResumes := resumeCalls
	gotParentCalls := parentCalls
	mu.Unlock()
	if gotResumes != 0 || gotParentCalls != 1 {
		t.Fatalf("retired resume must not run and parent chat must run once: resumes=%d parentCalls=%d", gotResumes, gotParentCalls)
	}
	entries := sessionNotificationEntries(t, h, parent.ID)
	if len(entries) != 1 {
		t.Fatalf("expected exactly one persisted notification, got %d", len(entries))
	}
}

func TestSubagentCancelSessionAndDeleteCascade(t *testing.T) {
	t.Run("cancel session stops child jobs and drops inbox", func(t *testing.T) {
		cfg := subagentTestConfig(1)
		h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		p := h.providers["p"]
		started := make(chan string, 4)
		cancelObserved := make(chan struct{}, 1)
		var mu sync.Mutex
		resumeCalls := 0
		p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			last := lastUserContent(req)
			if strings.HasPrefix(last, "<subagent-result") {
				mu.Lock()
				resumeCalls++
				mu.Unlock()
				return respond(ctx, textReply("unexpected", llm.Usage{}), onDelta)
			}
			started <- last
			<-ctx.Done()
			select {
			case cancelObserved <- struct{}{}:
			default:
			}
			return llm.ChatResponse{}, ctx.Err()
		})
		parent := h.createSession(t, "local")
		first := scheduleSubagent(t, h, parent.ID, "first", "child-a")
		second := scheduleSubagent(t, h, parent.ID, "second", "child-b")
		select {
		case got := <-started:
			if got != "child-a" {
				t.Fatalf("expected child-a to start, got %q", got)
			}
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for child-a")
		}
		awaitChildStatus(t, h, parent.ID, second, tool.SubagentQueued)
		cancelled, err := h.rt.CancelSession(parent.ID)
		if err != nil || cancelled {
			t.Fatalf("parent itself was idle, expected cancelled=false got %v err=%v", cancelled, err)
		}
		select {
		case <-cancelObserved:
		case <-time.After(awaitTimeout):
			t.Fatal("cancelling parent session must cancel running child job")
		}
		awaitChildStatus(t, h, parent.ID, first, tool.SubagentIdle)
		awaitChildStatus(t, h, parent.ID, second, tool.SubagentIdle)
		time.Sleep(150 * time.Millisecond)
		if got := p.requestCount(); got != 1 {
			t.Fatalf("queued child must not run after parent cancel, provider calls=%d", got)
		}
		mu.Lock()
		resumes := resumeCalls
		mu.Unlock()
		if resumes != 0 {
			t.Fatalf("cancelled child jobs must not notify or resume parent, resumes=%d", resumes)
		}
	})

	t.Run("delete session cascades descendants", func(t *testing.T) {
		cfg := subagentTestConfig(2)
		cfg.Agent.Subagents.MaxDepth = 2
		h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		p := h.providers["p"]
		started := make(chan string, 4)
		observed := make(chan error, 4)
		p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			last := lastUserContent(req)
			started <- last
			<-ctx.Done()
			_, err := os.Stat(filepath.Join(h.st.SessionsDir(), req.SessionID+".jsonl"))
			observed <- err
			return llm.ChatResponse{}, ctx.Err()
		})
		parent := h.createSession(t, "local")
		childID := scheduleSubagent(t, h, parent.ID, "child", "child-run")
		select {
		case got := <-started:
			if got != "child-run" {
				t.Fatalf("expected child-run to start, got %q", got)
			}
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for child-run")
		}
		grand, err := h.rt.ScheduleSubagent(context.Background(), childID, tool.ScheduleSubagentRequest{Description: "grandchild", Prompt: "grand-run"})
		if err != nil {
			t.Fatalf("schedule grandchild: %v", err)
		}
		grandID := grand.ID
		select {
		case got := <-started:
			if got != "grand-run" {
				t.Fatalf("expected grand-run to start, got %q", got)
			}
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for grand-run")
		}
		if err := h.rt.DeleteSession(parent.ID); err != nil {
			t.Fatalf("delete parent session: %v", err)
		}
		for range 2 {
			select {
			case err := <-observed:
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("child transcript must be removed before cancellation propagates, stat err=%v", err)
				}
			case <-time.After(awaitTimeout):
				t.Fatal("timed out waiting for running descendants to observe cancellation")
			}
		}
		for _, id := range []string{parent.ID, childID, grandID} {
			if _, err := os.Stat(h.sessionPath(id)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected transcript of %s removed, stat err=%v", id, err)
			}
			if _, err := h.rt.GetSession(id); !errors.Is(err, ErrSessionNotFound) {
				t.Fatalf("expected session %s not found after cascade delete, got %v", id, err)
			}
		}
		if list := h.rt.ListSessions(); len(list) != 0 {
			t.Fatalf("expected no sessions left after cascade delete, got %+v", list)
		}
	})
}

func TestSubagentChatOnChildIsRejected(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return respond(ctx, textReply("child done", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "child title", "child work")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	before, err := h.rt.GetSession(childID)
	if err != nil {
		t.Fatal(err)
	}
	err = h.rt.Chat(context.Background(), childID, "override child", func() {}, nil)
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("chat on child must be rejected as read-only input, got %v", err)
	}
	after, err := h.rt.GetSession(childID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Messages) != len(before.Messages) || strings.HasSuffix(after.Messages[len(after.Messages)-1].Content, "override child") {
		t.Fatalf("rejected chat must not persist a turn: before=%d after=%d", len(before.Messages), len(after.Messages))
	}
}

func TestSubagentGeneralUsesAvailableTools(t *testing.T) {
	cfg := subagentTestConfig(1)
	cfg.Agent.Subagents.Agents = map[string]store.SubagentConfig{
		"reviewer": {Description: "reviewer", Prompt: "review code", Tools: []string{"read", "rg"}},
	}
	providers := map[string]*scriptedProvider{"p": {}}
	deps := buildDependencies(t, "", "", providers)
	deps.writeConfig(t, cfg)
	h := startHarness(t, deps, providers)
	t.Cleanup(func() { h.rt.Close() })
	parent := h.createSession(t, "local")
	child, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{
		Description: "general without rg", Prompt: "work",
	})
	if err != nil || child.ID == "" {
		t.Fatalf("general subagent must use the available subset of base tools, got %+v err=%v", child, err)
	}
	if _, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{
		Description: "reviewer needs rg", Prompt: "review", SubagentType: "reviewer",
	}); err == nil || !strings.Contains(err.Error(), "rg") {
		t.Fatalf("custom subagent with an unavailable tool must fail explicitly, got %v", err)
	}
}

func TestSubagentServiceRejectsBlockedSessions(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return respond(ctx, textReply("done", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "blocked child", "work")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	h.rt.mu.Lock()
	h.rt.blocked[childID] = true
	h.rt.mu.Unlock()
	defer h.rt.unblockSessions([]string{childID})
	if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "more"); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("send to blocked child must be rejected, got %v", err)
	}
	if _, err := h.rt.StopSubagent(context.Background(), parent.ID, childID); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("stop on blocked child must be rejected, got %v", err)
	}
	if _, err := h.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{}); !errors.Is(err, tool.ErrSubagentNotFound) {
		t.Fatalf("inspect on blocked child must be rejected, got %v", err)
	}
}

func TestSubagentRestartLeavesChildrenIdleAndInspectLoadsLast(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		switch {
		case strings.HasPrefix(last, "<subagent-result"):
			return respond(ctx, textReply("parent ack", llm.Usage{}), onDelta)
		case strings.Contains(last, "follow up"):
			return respond(ctx, textReply("follow up answer", llm.Usage{}), onDelta)
		default:
			return respond(ctx, textReply("persisted child answer", llm.Usage{}), onDelta)
		}
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "restart task", "initial child")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	waitForCondition(t, "first parent resume", func() bool {
		if len(sessionNotificationEntries(t, h, parent.ID)) != 1 {
			return false
		}
		detail, err := h.rt.GetSession(parent.ID)
		if err != nil || len(detail.Messages) < 2 {
			return false
		}
		return detail.Messages[len(detail.Messages)-1].Content == "parent ack"
	})
	detail, err := h.rt.GetSession(parent.ID)
	if err != nil {
		t.Fatalf("get parent before restart: %v", err)
	}
	if detail.Title != "" || storedRoles(detail.Messages) != ",assistant" || detail.Messages[0].Kind != store.MessageKindSubagentResult || detail.Messages[0].SubagentResult == nil {
		t.Fatalf("notification resume must not derive a title and must persist subagent_result: title=%q messages=%+v", detail.Title, detail.Messages)
	}
	h.rt.Close()

	restarted := restartSubagentHarness(t, h)
	p.clearRequests()
	time.Sleep(100 * time.Millisecond)
	if got := p.requestCount(); got != 0 {
		t.Fatalf("restart must not auto-run child or resume jobs, provider calls=%d", got)
	}
	list := restarted.rt.ListSessions()
	if len(list) != 2 {
		t.Fatalf("expected parent and child after restart, got %+v", list)
	}
	for _, summary := range list {
		if summary.Status != string(tool.SubagentIdle) {
			t.Fatalf("all sessions must be idle after restart, got %+v", summary)
		}
		if summary.ID == childID {
			if summary.ParentID != parent.ID || summary.Agent != store.GeneralSubagentName || summary.Title != "restart task" {
				t.Fatalf("child summary lost metadata after restart: %+v", summary)
			}
		}
	}
	childDetail, err := restarted.rt.GetSession(childID)
	if err != nil || childDetail.ParentID != parent.ID || childDetail.Agent != store.GeneralSubagentName || childDetail.Status != string(tool.SubagentIdle) {
		t.Fatalf("child detail lost metadata after restart: %+v err=%v", childDetail, err)
	}
	children, err := restarted.rt.ListSubagents(context.Background(), parent.ID)
	if err != nil || len(children.Subagents) != 1 || children.Subagents[0].ID != childID || children.Subagents[0].Status != tool.SubagentIdle || children.Subagents[0].Agent != store.GeneralSubagentName || children.Subagents[0].Title != "restart task" {
		t.Fatalf("unexpected persisted child listing: %+v err=%v", children, err)
	}
	inspection, err := restarted.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{})
	if err != nil {
		t.Fatalf("inspect persisted child: %v", err)
	}
	if inspection.Status != tool.SubagentIdle || inspection.Idle == nil || inspection.Idle.Last != "persisted child answer" || inspection.Idle.LastError != "" || inspection.Idle.LastActivity.IsZero() {
		t.Fatalf("persisted child inspect must load last assistant message and updated_at fallback: %+v", inspection)
	}
	if err := restarted.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "follow up"); err != nil {
		t.Fatalf("send to persisted child: %v", err)
	}
	waitForCondition(t, "follow up child result", func() bool {
		detail, err := restarted.rt.GetSession(childID)
		if err != nil {
			return false
		}
		return len(detail.Messages) > 0 && detail.Messages[len(detail.Messages)-1].Content == "follow up answer"
	})
	awaitChildStatus(t, restarted, parent.ID, childID, tool.SubagentIdle)
	p.mu.Lock()
	requests := append([]llm.ChatRequest(nil), p.requests...)
	p.mu.Unlock()
	var followRequest llm.ChatRequest
	for _, req := range requests {
		if req.SessionID == childID && lastUserContent(req) == "follow up" {
			followRequest = req
		}
	}
	contents := messageContents(followRequest)
	if !strings.Contains(contents, "initial child") || !strings.Contains(contents, "persisted child answer") || !strings.HasSuffix(contents, "user:follow up") {
		t.Fatalf("follow-up child turn must continue persisted child history: %s", contents)
	}
	waitForCondition(t, "second parent resume", func() bool {
		return len(sessionNotificationEntries(t, restarted, parent.ID)) == 2
	})
}

func TestSubagentRestartRecovery(t *testing.T) {
	t.Run("interrupted in-flight run notifies parent and reflects interrupted status in inspect", func(t *testing.T) {
		cfg := subagentTestConfig(2)
		h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		p := h.providers["p"]
		started := make(chan struct{})
		p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			last := lastUserContent(req)
			if strings.HasPrefix(last, "<subagent-result") {
				return respond(ctx, textReply("ack interrupted", llm.Usage{}), onDelta)
			}
			close(started)
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		})
		parent := h.createSession(t, "local")
		childID := scheduleSubagent(t, h, parent.ID, "inflight task", "long running work")
		select {
		case <-started:
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for child run to start")
		}
		h.rt.Close()

		restarted := restartSubagentHarness(t, h)
		waitForCondition(t, "interrupted notification delivered to parent", func() bool {
			return len(sessionNotificationEntries(t, restarted, parent.ID)) == 1
		})
		notif := sessionNotificationEntries(t, restarted, parent.ID)[0]
		if notif.SubagentResult == nil || notif.SubagentResult.Status != store.SubagentStatusInterrupted || !notif.SubagentResult.IsError || notif.SubagentResult.TaskID != childID {
			t.Fatalf("expected interrupted structured notification, got %+v", notif)
		}
		inspection, err := restarted.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{})
		if err != nil {
			t.Fatalf("inspect interrupted child: %v", err)
		}
		if inspection.Status != tool.SubagentIdle || inspection.Idle == nil || inspection.Idle.LastStatus != string(store.SubagentStatusInterrupted) || inspection.Idle.LastError == "" {
			t.Fatalf("inspect after restart must report interrupted status and error, got %+v", inspection)
		}
	})

	t.Run("undelivered finished run resumes parent on restart and is not duplicated on second restart", func(t *testing.T) {
		cfg := subagentTestConfig(1)
		h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		p := h.providers["p"]
		p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if strings.HasPrefix(lastUserContent(req), "<subagent-result") {
				return respond(ctx, textReply("parent received recovered result", llm.Usage{}), onDelta)
			}
			return respond(ctx, textReply("unexpected child call", llm.Usage{}), onDelta)
		})
		parent := h.createSession(t, "local")
		childID := "deadbeef01020304"
		now := time.Now().UTC()
		if err := h.rt.store.CreateSession(store.SessionMeta{
			ID:        childID,
			Title:     "finished before crash",
			Workdir:   h.workdir,
			Model:     "local",
			Shell:     "auto",
			ParentID:  parent.ID,
			Agent:     store.GeneralSubagentName,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if err := h.rt.store.AppendSubagentEvents(childID,
			store.SubagentEvent{Type: store.SubagentEventQueued, RunID: "run_done", Message: "work", Timestamp: now},
			store.SubagentEvent{Type: store.SubagentEventStarted, RunID: "run_done", Timestamp: now},
			store.SubagentEvent{Type: store.SubagentEventFinished, RunID: "run_done", Status: store.SubagentStatusCompleted, Content: "recovered answer", OutputBytes: len("recovered answer"), Timestamp: now},
		); err != nil {
			t.Fatal(err)
		}
		h.rt.Close()

		restarted := restartSubagentHarness(t, h)
		waitForCondition(t, "recovered notification delivered to parent", func() bool {
			detail, err := restarted.rt.GetSession(parent.ID)
			return err == nil && len(notificationEntriesOf(detail.Messages)) == 1 && sessionHasAssistantContent(detail, "parent received recovered result")
		})
		notif := sessionNotificationEntries(t, restarted, parent.ID)[0]
		if notif.SubagentResult == nil || notif.SubagentResult.Status != store.SubagentStatusCompleted || notif.SubagentResult.Content != "recovered answer" {
			t.Fatalf("unexpected recovered notification: %+v", notif)
		}
		restarted.rt.Close()

		p.clearRequests()
		restartedAgain := restartSubagentHarness(t, restarted)
		time.Sleep(100 * time.Millisecond)
		if got := p.requestCount(); got != 0 {
			t.Fatalf("already-delivered notification must not re-deliver on second restart, provider calls=%d", got)
		}
		if got := len(sessionNotificationEntries(t, restartedAgain, parent.ID)); got != 1 {
			t.Fatalf("expected exactly one notification after second restart, got %d", got)
		}
	})

	t.Run("queued and mailbox runs survive restart and execute in order", func(t *testing.T) {
		cfg := subagentTestConfig(1)
		h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		p := h.providers["p"]
		var mu sync.Mutex
		var childPrompts []string
		p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			last := lastUserContent(req)
			if strings.HasPrefix(last, "<subagent-result") {
				return respond(ctx, textReply("parent ack", llm.Usage{}), onDelta)
			}
			mu.Lock()
			childPrompts = append(childPrompts, last)
			mu.Unlock()
			return respond(ctx, textReply("done:"+last, llm.Usage{}), onDelta)
		})
		parent := h.createSession(t, "local")
		childID := "feedface01020304"
		now := time.Now().UTC()
		if err := h.rt.store.CreateSession(store.SessionMeta{
			ID:        childID,
			Title:     "queued before crash",
			Workdir:   h.workdir,
			Model:     "local",
			Shell:     "auto",
			ParentID:  parent.ID,
			Agent:     store.GeneralSubagentName,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if err := h.rt.store.AppendSubagentEvents(childID,
			store.SubagentEvent{Type: store.SubagentEventQueued, RunID: "run_q1", Message: "first queued", Timestamp: now},
			store.SubagentEvent{Type: store.SubagentEventQueued, RunID: "run_q2", Message: "second queued", Timestamp: now.Add(time.Millisecond)},
		); err != nil {
			t.Fatal(err)
		}
		h.rt.Close()

		restarted := restartSubagentHarness(t, h)
		waitForCondition(t, "queued runs drained and parent notified", func() bool {
			return len(sessionNotificationEntries(t, restarted, parent.ID)) == 1
		})
		awaitChildStatus(t, restarted, parent.ID, childID, tool.SubagentIdle)
		mu.Lock()
		gotPrompts := append([]string(nil), childPrompts...)
		mu.Unlock()
		if len(gotPrompts) != 2 || gotPrompts[0] != "first queued" || gotPrompts[1] != "second queued" {
			t.Fatalf("queued runs must execute in FIFO order after restart, got %+v", gotPrompts)
		}
		notif := sessionNotificationEntries(t, restarted, parent.ID)[0]
		if notif.SubagentResult == nil || notif.SubagentResult.Content != "done:second queued" {
			t.Fatalf("expected final mailbox result notification, got %+v", notif)
		}
	})

	t.Run("stopped runs do not resurrect on restart", func(t *testing.T) {
		cfg := subagentTestConfig(1)
		h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
		p := h.providers["p"]
		started := make(chan struct{})
		p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if lastUserContent(req) == "run1" {
				close(started)
				<-ctx.Done()
				return llm.ChatResponse{}, ctx.Err()
			}
			return respond(ctx, textReply("should not run", llm.Usage{}), onDelta)
		})
		parent := h.createSession(t, "local")
		childID := scheduleSubagent(t, h, parent.ID, "cancel me", "run1")
		select {
		case <-started:
		case <-time.After(awaitTimeout):
			t.Fatal("timed out waiting for child to start")
		}
		if err := h.rt.SendSubagentMessage(context.Background(), parent.ID, childID, "run2"); err != nil {
			t.Fatalf("enqueue mailbox message: %v", err)
		}
		stopped, err := h.rt.StopSubagent(context.Background(), parent.ID, childID)
		if err != nil || !stopped {
			t.Fatalf("stop subagent failed: stopped=%v err=%v", stopped, err)
		}
		h.rt.Close()

		p.clearRequests()
		restarted := restartSubagentHarness(t, h)
		time.Sleep(100 * time.Millisecond)
		if got := p.requestCount(); got != 0 {
			t.Fatalf("canceled runs must not resurrect after restart, provider calls=%d", got)
		}
		inspection, err := restarted.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{})
		if err != nil {
			t.Fatalf("inspect canceled child: %v", err)
		}
		if inspection.Status != tool.SubagentIdle || inspection.Idle == nil || inspection.Idle.LastStatus != string(store.SubagentStatusCanceled) {
			t.Fatalf("inspect after restart must report canceled status, got %+v", inspection)
		}
	})
}

func TestSubagentScheduleRejectsInvalidOverrides(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	parent := h.createSession(t, "local")
	notDir := filepath.Join(h.workdir, "not-a-directory")
	if err := os.WriteFile(notDir, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		req  tool.ScheduleSubagentRequest
		want string
	}{
		{
			name: "empty workdir",
			req:  tool.ScheduleSubagentRequest{Description: "work", Prompt: "do it", Workdir: "   "},
			want: "workdir must not be empty",
		},
		{
			name: "missing workdir",
			req:  tool.ScheduleSubagentRequest{Description: "work", Prompt: "do it", Workdir: "missing-dir"},
			want: "workdir",
		},
		{
			name: "file workdir",
			req:  tool.ScheduleSubagentRequest{Description: "work", Prompt: "do it", Workdir: notDir},
			want: "is not a directory",
		},
		{
			name: "unsupported shell",
			req:  tool.ScheduleSubagentRequest{Description: "work", Prompt: "do it", Shell: "fish"},
			want: "available shells",
		},
		{
			name: "unknown model",
			req:  tool.ScheduleSubagentRequest{Description: "work", Prompt: "do it", Model: "ghost"},
			want: "resolve subagent model",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tc.req)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ScheduleSubagent error = %v, want substring %q", err, tc.want)
			}
		})
	}
	list, err := h.rt.ListSubagents(context.Background(), parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Subagents) != 0 {
		t.Fatalf("invalid overrides must not create child sessions, got %+v", list.Subagents)
	}
}

func TestSubagentContextOverridesDriveChildExecution(t *testing.T) {
	cfg := subagentTestConfig(2)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	childDir := filepath.Join(h.workdir, "child-dir")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var mu sync.Mutex
	var firstChild llm.ChatRequest
	childCalls := 0
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if len(req.Messages) > 0 && req.Messages[0].Role == llm.RoleSystem && strings.Contains(req.Messages[0].Content, `<subagent name="general">`) {
			mu.Lock()
			childCalls++
			call := childCalls
			if call == 1 {
				firstChild = req
			}
			mu.Unlock()
			select {
			case <-release:
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
			if call == 1 {
				return respond(ctx, toolReply("tc-write", "write", `{"path":"child.txt","content":"written in override"}`, llm.Usage{}), onDelta)
			}
			return respond(ctx, textReply("child done", llm.Usage{}), onDelta)
		}
		return respond(ctx, textReply("parent done", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	result, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{
		Description: "override task",
		Prompt:      "write a file",
		Workdir:     "child-dir",
		Shell:       "sh",
		Model:       "alt",
	})
	if err != nil {
		t.Fatalf("schedule with overrides: %v", err)
	}
	if result.Workdir != childDir || result.Shell != "sh" || result.Model != "alt" || result.Depth != 1 || result.MaxDepth != 1 || result.Status != tool.SubagentRunning {
		t.Fatalf("unexpected schedule result: %+v", result)
	}
	close(release)
	awaitChildStatus(t, h, parent.ID, result.ID, tool.SubagentIdle)
	content, err := os.ReadFile(filepath.Join(childDir, "child.txt"))
	if err != nil || string(content) != "written in override" {
		t.Fatalf("child write did not target override workdir: content=%q err=%v", content, err)
	}
	if _, err := os.Stat(filepath.Join(h.workdir, "child.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("child write leaked into parent workdir: stat err=%v", err)
	}
	mu.Lock()
	req := firstChild
	mu.Unlock()
	if req.Model != "m2" {
		t.Fatalf("child request model = %q, want m2 from override alt", req.Model)
	}
	systemPrompt := chatRequestSystemPrompt(req)
	for _, want := range []string{
		"Working directory: " + childDir,
		"Shell: sh (sh -c)",
		"Subagent depth: 1/1",
	} {
		if !strings.Contains(systemPrompt, want) {
			t.Fatalf("child system prompt missing %q:\n%s", want, systemPrompt)
		}
	}
	child, err := h.rt.GetSession(result.ID)
	if err != nil {
		t.Fatal(err)
	}
	if child.Workdir != childDir || child.Shell != "sh" || child.Model != "alt" {
		t.Fatalf("child metadata did not freeze overrides: %+v", child)
	}
	inspection, err := h.rt.InspectSubagent(context.Background(), parent.ID, result.ID, tool.InspectSubagentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Workdir != childDir || inspection.Shell != "sh" || inspection.Model != "alt" || inspection.Depth != 1 || inspection.MaxDepth != 1 {
		t.Fatalf("inspection missing frozen context: %+v", inspection)
	}
}

func TestSubagentQueuedChildKeepsFrozenModel(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	release := make(chan struct{})
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if last == "child-a" {
			select {
			case <-release:
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
			return respond(ctx, textReply("a done", llm.Usage{}), onDelta)
		}
		return respond(ctx, textReply("done "+last, llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	if _, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{Description: "a", Prompt: "child-a"}); err != nil {
		t.Fatal(err)
	}
	queued, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{Description: "b", Prompt: "child-b", Model: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if queued.Status != tool.SubagentQueued || queued.Model != "local" {
		t.Fatalf("queued child result = %+v", queued)
	}
	alt := "alt"
	if _, err := h.rt.PatchSession(context.Background(), parent.ID, PatchSessionInput{Model: &alt}); err != nil {
		t.Fatalf("patch parent model: %v", err)
	}
	close(release)
	awaitChildStatus(t, h, parent.ID, queued.ID, tool.SubagentIdle)
	p.mu.Lock()
	var childReq llm.ChatRequest
	for _, req := range p.requests {
		if req.SessionID == queued.ID {
			childReq = req
			break
		}
	}
	p.mu.Unlock()
	if childReq.Model != "m1" {
		t.Fatalf("queued child model = %q, want frozen local model m1 even after parent changed to alt", childReq.Model)
	}
}

func TestSubagentScheduleReportsCapacity(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	release := make(chan struct{})
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		last := lastUserContent(req)
		if strings.HasPrefix(last, "child-") {
			select {
			case <-release:
			case <-ctx.Done():
				return llm.ChatResponse{}, ctx.Err()
			}
		}
		return respond(ctx, textReply("done "+last, llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	first, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{Description: "first", Prompt: "child-a"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != tool.SubagentRunning || first.Active != 1 || first.Concurrency != 1 || first.Queued != 0 || first.QueuePosition != 0 {
		t.Fatalf("first schedule result = %+v", first)
	}
	second, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{Description: "second", Prompt: "child-b"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Status != tool.SubagentQueued || second.QueuePosition != 1 || second.Ahead != 0 || second.Active != 1 || second.Concurrency != 1 || second.Queued != 1 {
		t.Fatalf("second schedule result = %+v", second)
	}
	third, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{Description: "third", Prompt: "child-c"})
	if err != nil {
		t.Fatal(err)
	}
	if third.Status != tool.SubagentQueued || third.QueuePosition != 2 || third.Ahead != 1 || third.Queued != 2 {
		t.Fatalf("third schedule result = %+v", third)
	}
	list, err := h.rt.ListSubagents(context.Background(), parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if list.Capacity != (tool.SubagentCapacity{Active: 1, Concurrency: 1, Queued: 2}) {
		t.Fatalf("capacity = %+v", list.Capacity)
	}
	inspection, err := h.rt.InspectSubagent(context.Background(), parent.ID, second.ID, tool.InspectSubagentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Queued == nil || inspection.Queued.Position != 1 || inspection.Queued.Ahead != 0 || inspection.Queued.Running != 1 || inspection.Queued.Concurrency != 1 || inspection.Queued.Queued != 2 {
		t.Fatalf("queued inspection = %+v", inspection.Queued)
	}
	close(release)
	for _, id := range []string{first.ID, second.ID, third.ID} {
		awaitChildStatus(t, h, parent.ID, id, tool.SubagentIdle)
	}
}

func TestSubagentDepthPolicyGovernsManagementTools(t *testing.T) {
	cfg := subagentTestConfig(2)
	cfg.Agent.Subagents.MaxDepth = 2
	var extra []tool.Tool
	for _, name := range store.SubagentManagementToolNames() {
		extra = append(extra, &testStubTool{name: name})
	}
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}}, extra...)
	h.providers["p"].setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return respond(ctx, textReply("done "+lastUserContent(req), llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	child := scheduleSubagent(t, h, parent.ID, "child", "child work")
	awaitChildStatus(t, h, parent.ID, child, tool.SubagentIdle)
	p := h.providers["p"]
	findRequest := func(sessionID string) llm.ChatRequest {
		t.Helper()
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, req := range p.requests {
			if req.SessionID == sessionID {
				return req
			}
		}
		t.Fatalf("no request recorded for session %s", sessionID)
		return llm.ChatRequest{}
	}
	childReq := findRequest(child)
	childTools := requestToolNames(childReq)
	for _, name := range store.SubagentManagementToolNames() {
		if !slices.Contains(childTools, name) {
			t.Fatalf("depth 1 child missing management tool %q: %v", name, childTools)
		}
	}
	childPrompt := chatRequestSystemPrompt(childReq)
	for _, want := range []string{
		"You may create and manage child subagents with task_create (current depth 1, maximum depth 2).",
		"Subagent depth: 1/2",
	} {
		if !strings.Contains(childPrompt, want) {
			t.Fatalf("child prompt missing %q:\n%s", want, childPrompt)
		}
	}
	grand, err := h.rt.ScheduleSubagent(context.Background(), child, tool.ScheduleSubagentRequest{Description: "grand", Prompt: "grand work"})
	if err != nil {
		t.Fatalf("depth 1 child must be able to schedule grandchild: %v", err)
	}
	awaitChildStatus(t, h, child, grand.ID, tool.SubagentIdle)
	grandReq := findRequest(grand.ID)
	grandTools := requestToolNames(grandReq)
	for _, name := range store.SubagentManagementToolNames() {
		if slices.Contains(grandTools, name) {
			t.Fatalf("depth 2 grandchild must not have management tool %q: %v", name, grandTools)
		}
	}
	grandPrompt := chatRequestSystemPrompt(grandReq)
	for _, want := range []string{
		"You cannot create or manage subagents because this session reached the maximum depth (2/2).",
		"Subagent depth: 2/2",
	} {
		if !strings.Contains(grandPrompt, want) {
			t.Fatalf("grandchild prompt missing %q:\n%s", want, grandPrompt)
		}
	}
	if _, err := h.rt.ScheduleSubagent(context.Background(), grand.ID, tool.ScheduleSubagentRequest{Description: "great", Prompt: "too deep"}); err == nil || !strings.Contains(err.Error(), "depth limit reached") || !strings.Contains(err.Error(), "max_depth 2") {
		t.Fatalf("depth 2 schedule error = %v, want depth limit failure", err)
	}
	if loaded, err := h.st.LoadSession(child); err != nil || loaded.Meta.Depth != 1 {
		t.Fatalf("child persisted depth = %+v err=%v", loaded, err)
	}
	if loaded, err := h.st.LoadSession(grand.ID); err != nil || loaded.Meta.Depth != 2 {
		t.Fatalf("grandchild persisted depth = %+v err=%v", loaded, err)
	}
}

func TestSubagentLegacyChildDepthNormalized(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	parent := h.createSession(t, "local")
	legacyID := "abcd1234"
	now := time.Now().UTC()
	if err := h.st.CreateSession(store.SessionMeta{
		ID:        legacyID,
		Title:     "legacy child",
		Workdir:   h.workdir,
		Model:     "local",
		Shell:     "auto",
		ParentID:  parent.ID,
		Agent:     store.GeneralSubagentName,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	restarted := restartSubagentHarness(t, h)
	inspection, err := restarted.rt.InspectSubagent(context.Background(), parent.ID, legacyID, tool.InspectSubagentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Depth != 1 || inspection.MaxDepth != 1 {
		t.Fatalf("legacy child depth must normalize to 1/1, got %+v", inspection)
	}
	if _, err := restarted.rt.ScheduleSubagent(context.Background(), legacyID, tool.ScheduleSubagentRequest{Description: "nested", Prompt: "too deep"}); err == nil || !strings.Contains(err.Error(), "depth limit reached") {
		t.Fatalf("legacy child must not bypass max depth, got %v", err)
	}
}

func TestSubagentScheduleFreezesResolvedDefaultModel(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return respond(ctx, textReply("done", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	empty := ""
	if _, err := h.rt.PatchSession(context.Background(), parent.ID, PatchSessionInput{Model: &empty}); err != nil {
		t.Fatalf("clear parent model: %v", err)
	}
	result, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{
		Description: "default model child",
		Prompt:      "use the default model",
	})
	if err != nil {
		t.Fatalf("schedule with cleared parent model: %v", err)
	}
	if result.Model != "local" {
		t.Fatalf("schedule result model = %q, want resolved default %q", result.Model, "local")
	}
	awaitChildStatus(t, h, parent.ID, result.ID, tool.SubagentIdle)
	p.mu.Lock()
	var childReq llm.ChatRequest
	for _, req := range p.requests {
		if req.SessionID == result.ID {
			childReq = req
			break
		}
	}
	p.mu.Unlock()
	if childReq.Model != "m1" {
		t.Fatalf("child request model = %q, want default resolved m1", childReq.Model)
	}
	child, err := h.rt.GetSession(result.ID)
	if err != nil {
		t.Fatal(err)
	}
	if child.Model != "local" {
		t.Fatalf("child session model = %q, want frozen default local", child.Model)
	}
}

func TestSubagentLegacyEmptyModelChildFreezesDefault(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	parent := h.createSession(t, "local")
	legacyID := "abcd4321"
	now := time.Now().UTC()
	if err := h.st.CreateSession(store.SessionMeta{
		ID:        legacyID,
		Title:     "legacy child",
		Workdir:   h.workdir,
		Model:     "",
		Shell:     "auto",
		ParentID:  parent.ID,
		Depth:     1,
		Agent:     store.GeneralSubagentName,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	restarted := restartSubagentHarness(t, h)
	if err := restarted.rt.SendSubagentMessage(context.Background(), parent.ID, legacyID, "continue legacy"); err != nil {
		t.Fatalf("send to legacy child: %v", err)
	}
	awaitChildStatus(t, restarted, parent.ID, legacyID, tool.SubagentIdle)
	child, err := restarted.rt.GetSession(legacyID)
	if err != nil {
		t.Fatal(err)
	}
	if child.Model != "local" {
		t.Fatalf("legacy child model = %q, want resolved default frozen local", child.Model)
	}
	restarted.providers["p"].mu.Lock()
	var childReq llm.ChatRequest
	for _, req := range restarted.providers["p"].requests {
		if req.SessionID == legacyID {
			childReq = req
			break
		}
	}
	restarted.providers["p"].mu.Unlock()
	if childReq.Model != "m1" {
		t.Fatalf("legacy child request model = %q, want m1", childReq.Model)
	}
}

func TestSubagentLegacyDepthChainDerivedFromParents(t *testing.T) {
	cfg := subagentTestConfig(1)
	cfg.Agent.Subagents.MaxDepth = 2
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	parent := h.createSession(t, "local")
	now := time.Now().UTC()
	childID := "abcd5678"
	grandID := "abcd6789"
	for _, meta := range []store.SessionMeta{
		{ID: childID, Title: "legacy child", Workdir: h.workdir, Model: "local", Shell: "auto", ParentID: parent.ID, Agent: store.GeneralSubagentName, CreatedAt: now, UpdatedAt: now},
		{ID: grandID, Title: "legacy grandchild", Workdir: h.workdir, Model: "local", Shell: "auto", ParentID: childID, Agent: store.GeneralSubagentName, CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)},
	} {
		if err := h.st.CreateSession(meta); err != nil {
			t.Fatal(err)
		}
	}
	restarted := restartSubagentHarness(t, h)
	childInspection, err := restarted.rt.InspectSubagent(context.Background(), parent.ID, childID, tool.InspectSubagentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if childInspection.Depth != 1 || childInspection.MaxDepth != 2 {
		t.Fatalf("legacy child depth = %+v, want 1/2", childInspection)
	}
	grandInspection, err := restarted.rt.InspectSubagent(context.Background(), childID, grandID, tool.InspectSubagentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if grandInspection.Depth != 2 || grandInspection.MaxDepth != 2 {
		t.Fatalf("legacy grandchild depth = %+v, want 2/2", grandInspection)
	}
	if _, err := restarted.rt.ScheduleSubagent(context.Background(), grandID, tool.ScheduleSubagentRequest{Description: "too deep", Prompt: "too deep"}); err == nil || !strings.Contains(err.Error(), "depth limit reached") {
		t.Fatalf("legacy grandchild must be blocked at max_depth 2, got %v", err)
	}
}

func TestSubagentScheduleRejectsMissingInheritedWorkdir(t *testing.T) {
	cfg := subagentTestConfig(1)
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	parent := h.createSession(t, "local")
	if err := os.RemoveAll(h.workdir); err != nil {
		t.Fatal(err)
	}
	_, err := h.rt.ScheduleSubagent(context.Background(), parent.ID, tool.ScheduleSubagentRequest{
		Description: "missing workspace",
		Prompt:      "do work",
	})
	if err == nil || !strings.Contains(err.Error(), "workdir") {
		t.Fatalf("missing inherited workdir must fail fast, got %v", err)
	}
	list, listErr := h.rt.ListSubagents(context.Background(), parent.ID)
	if listErr != nil || len(list.Subagents) != 0 {
		t.Fatalf("failed schedule must not create child: %+v err=%v", list, listErr)
	}
}

func TestSubagentQueuePositionSkipsWaitingJobs(t *testing.T) {
	s := newSubagentScheduler()
	waiting := &subagentJob{kind: jobChildTurn, waiting: true}
	target := &subagentJob{kind: jobChildTurn}
	s.queue = []*subagentJob{waiting, target}
	position, ahead, found := s.queuePositionLocked(target)
	if !found || position != 1 || ahead != 0 {
		t.Fatalf("waiting job must not count ahead: position=%d ahead=%d found=%v", position, ahead, found)
	}
}

func TestSubagentChildDelegatesThroughTaskTool(t *testing.T) {
	cfg := subagentTestConfig(2)
	cfg.Agent.Subagents.MaxDepth = 2
	taskTool, err := tool.NewTaskTool(func() []tool.SubagentAgent {
		return []tool.SubagentAgent{{Name: "general", Description: "General-purpose agent."}}
	}, func() int { return 2 })
	if err != nil {
		t.Fatal(err)
	}
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": {}}, taskTool)
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if len(req.Messages) > 0 && req.Messages[0].Role == llm.RoleSystem && strings.Contains(req.Messages[0].Content, `<subagent name="general">`) {
			last := lastUserContent(req)
			if last == "grand work" {
				return respond(ctx, textReply("grand done", llm.Usage{}), onDelta)
			}
			if last == "child work" {
				lastMsg := req.Messages[len(req.Messages)-1]
				if lastMsg.Role == llm.RoleTool {
					return respond(ctx, textReply("child done", llm.Usage{}), onDelta)
				}
				return respond(ctx, toolReply("tc-grand", "task_create", `{"description":"grand task","prompt":"grand work"}`, llm.Usage{}), onDelta)
			}
		}
		return respond(ctx, textReply("parent done", llm.Usage{}), onDelta)
	})
	parent := h.createSession(t, "local")
	childID := scheduleSubagent(t, h, parent.ID, "child", "child work")
	awaitChildStatus(t, h, parent.ID, childID, tool.SubagentIdle)
	var grandID string
	waitForCondition(t, "child to create grandchild via task_create", func() bool {
		list, err := h.rt.ListSubagents(context.Background(), childID)
		if err != nil || len(list.Subagents) == 0 {
			return false
		}
		grandID = list.Subagents[0].ID
		return true
	})
	awaitChildStatus(t, h, childID, grandID, tool.SubagentIdle)
	if loaded, err := h.st.LoadSession(grandID); err != nil || loaded.Meta.Depth != 2 {
		t.Fatalf("grandchild persisted depth = %+v err=%v", loaded, err)
	}
	p.mu.Lock()
	var grandReq llm.ChatRequest
	for _, req := range p.requests {
		if req.SessionID == grandID {
			grandReq = req
			break
		}
	}
	p.mu.Unlock()
	if len(grandReq.Messages) == 0 || !strings.Contains(grandReq.Messages[0].Content, "maximum depth (2/2)") {
		t.Fatalf("grandchild prompt must carry depth policy, got %+v", grandReq)
	}
}
