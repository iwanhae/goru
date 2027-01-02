package tasks

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/apps/coding/config"
	"goru/core/llm"
	"goru/core/session"
	"goru/core/tool"
	"goru/tools/shell"
)

type staticProvider struct {
	reply string
}

func (p staticProvider) Chat(_ context.Context, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
	return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: p.reply}}, nil
}

func TestTaskManagerPersistenceAndDeliveryAcrossRestart(t *testing.T) {
	home := t.TempDir()
	paths, err := config.OpenPaths(home)
	if err != nil {
		t.Fatalf("OpenPaths: %v", err)
	}
	cfg, _, err := paths.EnsureConfig()
	if err != nil {
		t.Fatalf("EnsureConfig: %v", err)
	}
	cfgMgr, err := config.NewConfigManager(paths.ConfigPath(), cfg)
	if err != nil {
		t.Fatalf("NewConfigManager: %v", err)
	}
	shells := shell.Detect()

	var mu sync.Mutex
	delivered := make(chan string, 2)
	resolve := func(_ context.Context, meta Meta, _ config.EffectiveSubagent) (session.RunConfig, error) {
		return session.RunConfig{
			Provider: staticProvider{reply: "worker done: " + meta.Title},
			Model:    "test-model",
			Registry: tool.NewRegistry(),
		}, nil
	}
	deliver := func(_ string, msg string) {
		mu.Lock()
		defer mu.Unlock()
		delivered <- msg
	}

	mgr, err := NewManager(paths.TasksDir(), cfgMgr, shells, resolve, deliver)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	reg := tool.NewRegistry(Tools(mgr, cfgMgr)...)
	ctx := WithCaller(context.Background(), Caller{ID: "sess-1", Workdir: home, Shell: "auto", Model: "test-model", Depth: 0})

	createArgs, _ := json.Marshal(map[string]any{"description": "audit", "prompt": "check files"})
	res := reg.Execute(ctx, "task_create", createArgs)
	if res.IsError || !strings.Contains(res.Output, "task_id: ") {
		t.Fatalf("task_create = %+v", res)
	}
	taskID := strings.TrimPrefix(strings.Split(res.Output, "\n")[0], "task_id: ")

	select {
	case msg := <-delivered:
		if !strings.Contains(msg, "worker done: audit") {
			t.Fatalf("unexpected delivered message: %s", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for task delivery")
	}
	mgr.Close()

	mgr2, err := NewManager(paths.TasksDir(), cfgMgr, shells, resolve, deliver)
	if err != nil {
		t.Fatalf("NewManager after restart: %v", err)
	}
	defer mgr2.Close()

	reg2 := tool.NewRegistry(Tools(mgr2, cfgMgr)...)
	listRes := reg2.Execute(ctx, "task_list", json.RawMessage(`{}`))
	if listRes.IsError || !strings.Contains(listRes.Output, taskID) {
		t.Fatalf("task_list after restart = %+v, want taskID %s", listRes, taskID)
	}

	inspectArgs, _ := json.Marshal(map[string]any{"task_id": taskID})
	inspRes := reg2.Execute(ctx, "task_inspect", inspectArgs)
	if inspRes.IsError || !strings.Contains(inspRes.Output, "last_status: completed") {
		t.Fatalf("task_inspect after restart = %+v", inspRes)
	}

	sendArgs, _ := json.Marshal(map[string]any{"task_id": taskID, "message": "follow up"})
	sendRes := reg2.Execute(ctx, "task_send", sendArgs)
	if sendRes.IsError {
		t.Fatalf("task_send after restart = %+v", sendRes)
	}
	select {
	case msg := <-delivered:
		if !strings.Contains(msg, "worker done: audit") {
			t.Fatalf("unexpected follow-up delivery: %s", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for follow-up delivery")
	}
}
