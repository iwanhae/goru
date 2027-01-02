package tasks

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/apps/coding/config"
	"goru/core/llm"
	"goru/core/session"
	"goru/core/tool"
	"goru/store/jsonl"
)

type staticProvider struct {
	reply string
}

func (p staticProvider) Chat(_ context.Context, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
	return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: p.reply}}, nil
}

type blockingProvider struct {
	started chan struct{}
	release chan struct{}
	reply   string
}

func (p *blockingProvider) Chat(ctx context.Context, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
	select {
	case <-p.started:
	default:
		close(p.started)
	}
	select {
	case <-p.release:
		return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: p.reply}}, nil
	case <-ctx.Done():
		return llm.ChatResponse{}, ctx.Err()
	}
}

func TestTaskManagerPersistenceAndDeliveryAcrossRestart(t *testing.T) {
	home := t.TempDir()
	tasksDir := filepath.Join(home, "tasks")
	cfg := config.DefaultConfig()
	metaStore, err := NewDirMetaStore(tasksDir)
	if err != nil {
		t.Fatalf("NewDirMetaStore: %v", err)
	}

	var mu sync.Mutex
	delivered := make(chan string, 4)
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
	storeFactory := func(id string) (session.Store, error) {
		return jsonl.New(filepath.Join(tasksDir, id+".jsonl"))
	}

	mgr, err := NewManager(ManagerConfig{
		StoreFactory: storeFactory,
		MetaStore:    metaStore,
		Config:       func() config.Config { return cfg },
		Resolve:      resolve,
		Deliver:      deliver,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	reg := tool.NewRegistry(Tools(mgr)...)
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

	mgr2, err := NewManager(ManagerConfig{
		StoreFactory: storeFactory,
		MetaStore:    metaStore,
		Config:       func() config.Config { return cfg },
		Resolve:      resolve,
		Deliver:      deliver,
	})
	if err != nil {
		t.Fatalf("NewManager after restart: %v", err)
	}
	defer mgr2.Close()

	reg2 := tool.NewRegistry(Tools(mgr2)...)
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

func TestCancelByOwnerEpochSuppressesStaleDelivery(t *testing.T) {
	cfg := config.DefaultConfig()
	bp := &blockingProvider{started: make(chan struct{}), release: make(chan struct{}), reply: "stale"}
	delivered := make(chan string, 4)

	var callNum int
	var mu sync.Mutex
	mgr, err := NewManager(ManagerConfig{
		StoreFactory: func(string) (session.Store, error) { return session.MemoryStore(), nil },
		Config:       func() config.Config { return cfg },
		Resolve: func(_ context.Context, _ Meta, _ config.EffectiveSubagent) (session.RunConfig, error) {
			mu.Lock()
			callNum++
			n := callNum
			mu.Unlock()
			var prov llm.Provider = bp
			if n > 1 {
				prov = staticProvider{reply: "fresh"}
			}
			return session.RunConfig{Provider: prov, Model: "m", Registry: tool.NewRegistry()}, nil
		},
		Deliver: func(_ string, msg string) { delivered <- msg },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	caller := Caller{ID: "owner-1", Workdir: t.TempDir(), Shell: "auto", Model: "m"}
	created, err := mgr.Create(context.Background(), caller, CreateRequest{Description: "job", Prompt: "run"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	<-bp.started
	mgr.CancelByOwner("owner-1")

	if err := mgr.Send(context.Background(), caller, created.ID, "new run"); err != nil {
		t.Fatalf("Send after cancel: %v", err)
	}
	select {
	case msg := <-delivered:
		if !strings.Contains(msg, "fresh") || strings.Contains(msg, "canceled") {
			t.Fatalf("expected only fresh delivery, got: %s", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for fresh delivery")
	}
}
