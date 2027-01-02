package session

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/core/llm"
	"goru/core/record"
	"goru/core/tool"
)

type scriptProvider struct {
	mu    sync.Mutex
	steps []func(ctx context.Context, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error)
	calls int
}

func (p *scriptProvider) Chat(ctx context.Context, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
	p.mu.Lock()
	idx := p.calls
	p.calls++
	var fn func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error)
	if idx < len(p.steps) {
		fn = p.steps[idx]
	}
	p.mu.Unlock()
	if fn == nil {
		return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
	}
	return fn(ctx, req, onDelta)
}

type echoTool struct{}

func (echoTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "echo", Description: "echo text", Parameters: map[string]any{"type": "object"}}
}

func (echoTool) Execute(_ context.Context, raw json.RawMessage) tool.Result {
	return tool.Result{Output: "echo:" + string(raw)}
}

func TestSessionLifecycleToolLoopAndMailbox(t *testing.T) {
	ctx := context.Background()
	st := MemoryStore()
	sess, err := Open(ctx, "sess-1", st)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	completed := make(chan RunSummary, 4)

	prov := &scriptProvider{
		steps: []func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error){
			func(ctx context.Context, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				close(started)
				<-release
				return llm.ChatResponse{
					Message: llm.Message{
						Role:      llm.RoleAssistant,
						ToolCalls: []llm.ToolCall{{ID: "c1", Name: "echo", Arguments: `{"x":1}`}},
					},
				}, nil
			},
			func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "first reply"}}, nil
			},
			func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "second reply"}}, nil
			},
		},
	}

	cfg := RunConfig{
		Provider:      prov,
		Model:         "test-model",
		Registry:      tool.NewRegistry(echoTool{}),
		OnRunComplete: func(sum RunSummary) { completed <- sum },
	}

	acc1, err := sess.Submit(ctx, Input{Kind: InputUser, Text: "first"}, cfg)
	if err != nil || acc1.State != InputStateRunning {
		t.Fatalf("Submit 1 = (%+v, %v), want running", acc1, err)
	}
	<-started

	acc2, err := sess.Submit(ctx, Input{Kind: InputSystemNote, Text: "task finished"}, cfg)
	if err != nil || acc2.State != InputStateQueued {
		t.Fatalf("Submit 2 = (%+v, %v), want queued", acc2, err)
	}
	close(release)

	for i := 0; i < 2; i++ {
		select {
		case sum := <-completed:
			if sum.Outcome != OutcomeCompleted {
				t.Fatalf("run %d outcome = %s (%s), want completed", i, sum.Outcome, sum.Error)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for run %d", i)
		}
	}

	recs := sess.Records()
	if len(recs) != 6 {
		t.Fatalf("record count = %d, want 6", len(recs))
	}
	if recs[4].Kind != record.KindSystem || recs[4].System.Variant != record.SystemNote {
		t.Fatalf("record[4] = %+v, want system note", recs[4])
	}
}

func TestSessionOpenRecoversUnansweredToolCalls(t *testing.T) {
	ctx := context.Background()
	st := MemoryStore()
	now := time.Now().UTC()
	_ = st.Commit(ctx, record.Record{Kind: record.KindUser, TS: now, User: &record.User{Text: "run tool"}})
	_ = st.Commit(ctx, record.Record{
		Kind: record.KindModel,
		TS:   now,
		Model: &record.Model{
			ToolCalls: []record.ToolCall{{ID: "c1", Name: "echo", Arguments: "{}"}},
		},
	})

	sess, err := Open(ctx, "sess-2", st)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	recs := sess.Records()
	if len(recs) != 4 {
		t.Fatalf("record count = %d, want 4 (user, model, tool-not-run, system-interrupted)", len(recs))
	}
	if recs[2].Kind != record.KindTool || !recs[2].Tool.IsError || !strings.Contains(recs[2].Tool.Content, "interrupted by restart") {
		t.Fatalf("unexpected recovery tool record: %+v", recs[2])
	}
	if recs[3].Kind != record.KindSystem || recs[3].System.Variant != record.SystemInterrupted {
		t.Fatalf("unexpected recovery system record: %+v", recs[3])
	}
}

type failOnceStore struct {
	inner      Store
	mu         sync.Mutex
	failOnText string
	failed     bool
}

func (f *failOnceStore) Load(ctx context.Context) ([]record.Record, error) {
	return f.inner.Load(ctx)
}

func (f *failOnceStore) Commit(ctx context.Context, rec record.Record) error {
	f.mu.Lock()
	shouldFail := !f.failed && rec.Kind == record.KindUser && rec.User != nil && rec.User.Text == f.failOnText
	if shouldFail {
		f.failed = true
	}
	f.mu.Unlock()
	if shouldFail {
		return context.DeadlineExceeded
	}
	return f.inner.Commit(ctx, rec)
}

func TestSessionMailboxDoesNotStrandOnCommitFailure(t *testing.T) {
	ctx := context.Background()
	st := &failOnceStore{inner: MemoryStore(), failOnText: "bad-queued"}
	sess, err := Open(ctx, "sess-3", st)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	completed := make(chan RunSummary, 4)

	prov := &scriptProvider{
		steps: []func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error){
			func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
				close(started)
				<-release
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "first"}}, nil
			},
			func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "third"}}, nil
			},
		},
	}

	cfg := RunConfig{
		Provider:      prov,
		Model:         "test-model",
		OnRunComplete: func(sum RunSummary) { completed <- sum },
	}

	if _, err := sess.Submit(ctx, Input{Kind: InputUser, Text: "first"}, cfg); err != nil {
		t.Fatalf("Submit 1: %v", err)
	}
	<-started
	if _, err := sess.Submit(ctx, Input{Kind: InputUser, Text: "bad-queued"}, cfg); err != nil {
		t.Fatalf("Submit 2: %v", err)
	}
	if _, err := sess.Submit(ctx, Input{Kind: InputUser, Text: "third-queued"}, cfg); err != nil {
		t.Fatalf("Submit 3: %v", err)
	}
	close(release)

	for i := 0; i < 2; i++ {
		select {
		case sum := <-completed:
			if sum.Outcome != OutcomeCompleted {
				t.Fatalf("run %d outcome = %s, want completed", i, sum.Outcome)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for queued item after commit failure (queue stranded)")
		}
	}
	if len(sess.QueuedInputs()) != 0 {
		t.Fatalf("expected empty mailbox, got %+v", sess.QueuedInputs())
	}
}

func TestSessionSubmitWithoutRegistry(t *testing.T) {
	ctx := context.Background()
	sess, err := Open(ctx, "toolless-sess", MemoryStore())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	completed := make(chan RunSummary, 1)
	var seenSessionID string
	prov := &scriptProvider{
		steps: []func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error){
			func(_ context.Context, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				seenSessionID = req.SessionID
				if len(req.Tools) != 0 {
					t.Errorf("expected no tools when Registry is nil, got %d", len(req.Tools))
				}
				return llm.ChatResponse{
					Message: llm.Message{
						Role:      llm.RoleAssistant,
						ToolCalls: []llm.ToolCall{{ID: "c1", Name: "missing_tool", Arguments: `{}`}},
					},
				}, nil
			},
			func(context.Context, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "recovered"}}, nil
			},
		},
	}

	_, err = sess.Submit(ctx, Input{Kind: InputUser, Text: "hi"}, RunConfig{
		Provider:      prov,
		Model:         "test-model",
		OnRunComplete: func(sum RunSummary) { completed <- sum },
	})
	if err != nil {
		t.Fatalf("Submit with nil Registry: %v", err)
	}

	select {
	case sum := <-completed:
		if sum.Outcome != OutcomeCompleted || sum.Text != "recovered" {
			t.Fatalf("summary = %+v, want completed/recovered", sum)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for tool-less run")
	}
	if seenSessionID != "toolless-sess" {
		t.Fatalf("SessionID = %q, want %q", seenSessionID, "toolless-sess")
	}
	recs := sess.Records()
	if len(recs) != 4 || recs[2].Kind != record.KindTool || !recs[2].Tool.IsError || !strings.Contains(recs[2].Tool.Content, "unknown tool: missing_tool") {
		t.Fatalf("unexpected records: %+v", recs)
	}
}
