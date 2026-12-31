package runtime

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

func TestSubagentTaskToolIntegration(t *testing.T) {
	provider := &scriptedProvider{}
	taskTool, err := tool.NewTaskTool(func() []tool.SubagentAgent {
		return []tool.SubagentAgent{{Name: "general", Description: "General-purpose agent."}}
	}, func() int { return 1 })
	if err != nil {
		t.Fatal(err)
	}
	h := newSubagentHarness(t, testConfig(), map[string]*scriptedProvider{"p": provider},
		taskTool, tool.NewSendTool(), tool.NewStopTool(), tool.NewListTool(), tool.NewInspectTool(), tool.NewWaitTool(),
	)
	parent := h.createSession(t, "local")

	var mu sync.Mutex
	parentCalls := 0
	childRequests := make(chan llm.ChatRequest, 1)
	resumedRequests := make(chan llm.ChatRequest, 1)
	provider.setHandler(func(_ context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if len(req.Messages) > 0 && req.Messages[0].Role == llm.RoleSystem && strings.Contains(req.Messages[0].Content, `<subagent name="general">`) {
			select {
			case childRequests <- req:
			default:
			}
			return respond(context.Background(), textReply("child finished", llm.Usage{}), onDelta)
		}
		for _, message := range req.Messages {
			if message.Role == llm.RoleUser && strings.Contains(message.Content, "<subagent-result") {
				select {
				case resumedRequests <- req:
				default:
				}
				return respond(context.Background(), textReply("resumed done", llm.Usage{}), onDelta)
			}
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
		t.Fatalf("expected a successful task_create tool result, got events %+v", events)
	}

	var childReq llm.ChatRequest
	select {
	case childReq = <-childRequests:
	case <-time.After(awaitTimeout):
		t.Fatal("child request was not sent")
	}
	gotTools := requestToolNames(childReq)
	if !slices.Contains(gotTools, "read") || slices.Contains(gotTools, "task_create") || slices.Contains(gotTools, "task_send") || slices.Contains(gotTools, "task_stop") || slices.Contains(gotTools, "task_list") || slices.Contains(gotTools, "task_inspect") || slices.Contains(gotTools, "task_wait") {
		t.Fatalf("child tool set = %v, want base tools without management tools", gotTools)
	}
	if len(childReq.Messages) != 2 || childReq.Messages[1].Role != llm.RoleUser || childReq.Messages[1].Content != "Report the answer" {
		t.Fatalf("child request must contain only the system prompt and task prompt, got %+v", childReq.Messages)
	}
	if !strings.Contains(childReq.Messages[0].Content, "You are a general-purpose subagent") {
		t.Fatalf("child system prompt missing configured instructions:\n%s", childReq.Messages[0].Content)
	}

	waitForCondition(t, "parent resume request", func() bool {
		select {
		case <-resumedRequests:
			return true
		default:
			return false
		}
	})

	child, err := h.rt.GetSession(childID)
	if err != nil {
		t.Fatalf("get child session: %v", err)
	}
	if child.ParentID != parent.ID || child.Agent != "general" || child.Title != "Check task" {
		t.Fatalf("child session metadata mismatch: %+v", child)
	}
	if !sessionHasAssistantContent(child, "child finished") {
		t.Fatalf("child session missing child result: %+v", child.Messages)
	}
	waitForCondition(t, "parent notification and resume result", func() bool {
		detail, err := h.rt.GetSession(parent.ID)
		if err != nil {
			return false
		}
		return len(notificationEntriesOf(detail.Messages)) == 1 && sessionHasAssistantContent(detail, "resumed done") && sessionHasAssistantContent(detail, "waiting")
	})
	detail, err := h.rt.GetSession(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	notifs := notificationEntriesOf(detail.Messages)
	if len(notifs) != 1 || notifs[0].SubagentResult == nil || !strings.Contains(notifs[0].SubagentResult.Content, "child finished") {
		t.Fatalf("parent notification mismatch: %+v", detail.Messages)
	}
}

func sessionHasAssistantContent(detail SessionDetail, content string) bool {
	for _, entry := range detail.Messages {
		if entry.Role == llm.RoleAssistant && entry.Content == content {
			return true
		}
	}
	return false
}

func notificationEntriesOf(messages []Message) []Message {
	var out []Message
	for _, entry := range messages {
		if entry.Kind == store.MessageKindSubagentResult {
			out = append(out, entry)
		}
	}
	return out
}
