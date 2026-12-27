package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

type reply struct {
	text    string
	tools   []llm.ToolCall
	usage   llm.Usage
	err     error
	started chan struct{}
	hold    bool
}

type scriptedProvider struct {
	mu        sync.Mutex
	handle    func(ctx context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error)
	calls     int
	requests  []llm.ChatRequest
	models    []string
	listErr   error
	listHook  func(ctx context.Context) ([]string, error)
	listCalls int
}

func (p *scriptedProvider) Chat(ctx context.Context, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.requests = append(p.requests, req)
	handle := p.handle
	p.mu.Unlock()
	if handle == nil {
		return llm.ChatResponse{}, errors.New("unexpected chat call")
	}
	return handle(ctx, call, req, onDelta)
}

func (p *scriptedProvider) ListModels(ctx context.Context) ([]string, error) {
	p.mu.Lock()
	p.listCalls++
	hook := p.listHook
	models, listErr := p.models, p.listErr
	p.mu.Unlock()
	if hook != nil {
		return hook(ctx)
	}
	return models, listErr
}

func (p *scriptedProvider) setHandler(handle func(ctx context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.handle = handle
}

func (p *scriptedProvider) setQueue(replies ...reply) {
	q := &queue{replies: replies}
	p.setQueueHandler(q.handler)
}

func (p *scriptedProvider) setQueueHandler(next func(ctx context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error)) {
	p.setHandler(func(ctx context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "SUMMARY"}}, nil
		}
		return next(ctx, call, req, onDelta)
	})
}

func (p *scriptedProvider) setListHook(hook func(ctx context.Context) ([]string, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listHook = hook
}

func (p *scriptedProvider) requestCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

func (p *scriptedProvider) lastRequest() llm.ChatRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.requests) == 0 {
		return llm.ChatRequest{}
	}
	return p.requests[len(p.requests)-1]
}

func (p *scriptedProvider) clearRequests() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = nil
}

type queue struct {
	mu      sync.Mutex
	replies []reply
}

func (q *queue) handler(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
	q.mu.Lock()
	if len(q.replies) == 0 {
		q.mu.Unlock()
		return llm.ChatResponse{}, errors.New("unexpected extra chat call")
	}
	r := q.replies[0]
	q.replies = q.replies[1:]
	q.mu.Unlock()
	return respond(ctx, r, onDelta)
}

func respond(ctx context.Context, r reply, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
	if r.started != nil {
		select {
		case <-r.started:
		default:
			close(r.started)
		}
	}
	if r.hold {
		<-ctx.Done()
		return llm.ChatResponse{}, ctx.Err()
	}
	if r.err != nil {
		return llm.ChatResponse{}, r.err
	}
	msg := llm.Message{Role: llm.RoleAssistant, Content: r.text}
	msg.ToolCalls = append(msg.ToolCalls, r.tools...)
	if onDelta != nil && r.text != "" {
		onDelta(llm.StreamDelta{Content: r.text})
	}
	return llm.ChatResponse{Message: msg, Usage: r.usage}, nil
}

func isCompactionRequest(req llm.ChatRequest) bool {
	for _, m := range req.Messages {
		if m.Role == llm.RoleSystem && strings.Contains(m.Content, compactionSystemPromptMarker) {
			return true
		}
	}
	return false
}

func textReply(text string, usage llm.Usage) reply {
	return reply{text: text, usage: usage}
}

func toolReply(id, name, args string, usage llm.Usage) reply {
	return toolStepReply(usage, llm.ToolCall{ID: id, Name: name, Arguments: args})
}

func toolStepReply(usage llm.Usage, calls ...llm.ToolCall) reply {
	return reply{tools: calls, usage: usage}
}

const compactionSystemPromptMarker = "context compaction assistant"

type dependencies struct {
	store    *store.Store
	manager  *store.ConfigManager
	agent    *agent.Agent
	registry *tool.Registry
	factory  ProviderFactory
	workdir  string
}

func buildDependencies(t *testing.T, home, workdir string, providers map[string]*scriptedProvider) dependencies {
	t.Helper()
	if home == "" {
		home = t.TempDir()
	}
	if workdir == "" {
		workdir = t.TempDir()
	}
	st, err := store.Open(home)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	reg := tool.NewRegistry(tool.NewReadTool(workdir), tool.NewWriteTool(workdir), tool.NewEditTool(workdir))
	ag, err := agent.New(agent.Config{Registry: reg, Workdir: workdir, HomeDir: st.HomeDir()})
	if err != nil {
		t.Fatalf("agent: %v", err)
	}
	factory := func(name string, _ store.ProviderConfig) provider {
		return providers[name]
	}
	return dependencies{store: st, agent: ag, registry: reg, workdir: workdir, factory: factory}
}

func (d *dependencies) writeConfig(t *testing.T, cfg store.Config) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(d.store.ConfigPath(), raw, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	d.loadExistingConfig(t)
}

func (d *dependencies) loadExistingConfig(t *testing.T) {
	t.Helper()
	loaded, err := d.store.LoadConfig()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	manager, err := store.NewConfigManager(d.store.ConfigPath(), loaded)
	if err != nil {
		t.Fatalf("config manager: %v", err)
	}
	d.manager = manager
}

func (d dependencies) runtimeConfig() Config {
	return Config{
		Store:           d.store,
		ConfigManager:   d.manager,
		Agent:           d.agent,
		Registry:        d.registry,
		Workdir:         d.workdir,
		ProviderFactory: d.factory,
	}
}

type harness struct {
	rt        *Runtime
	st        *store.Store
	mgr       *store.ConfigManager
	providers map[string]*scriptedProvider
	workdir   string
}

func newHarness(t *testing.T, cfg store.Config, providers map[string]*scriptedProvider) *harness {
	t.Helper()
	deps := buildDependencies(t, "", "", providers)
	deps.writeConfig(t, cfg)
	return startHarness(t, deps, providers)
}

func startHarness(t *testing.T, deps dependencies, providers map[string]*scriptedProvider) *harness {
	t.Helper()
	rt, err := New(deps.runtimeConfig())
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	return &harness{rt: rt, st: deps.store, mgr: deps.manager, providers: providers, workdir: deps.workdir}
}

func (h *harness) restart(t *testing.T) *harness {
	t.Helper()
	deps := buildDependencies(t, h.st.HomeDir(), h.workdir, h.providers)
	deps.loadExistingConfig(t)
	return startHarness(t, deps, h.providers)
}

func testConfig() store.Config {
	cfg := store.DefaultConfig()
	cfg.Providers = map[string]store.ProviderConfig{"p": {Type: "openai", BaseURL: "http://p/v1"}}
	cfg.Models = map[string]store.ModelConfig{
		"local": {Provider: "p", Model: "m1"},
		"alt":   {Provider: "p", Model: "m2"},
	}
	cfg.Agent.DefaultModel = "local"
	cfg.Agent.MaxSteps = 5
	return cfg
}

func (h *harness) createSession(t *testing.T, model string) SessionDetail {
	t.Helper()
	detail, err := h.rt.CreateSession(context.Background(), model)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return detail
}

type chatResult struct {
	events []Event
	err    error
}

func (h *harness) chatRun(t *testing.T, id, message string) chatResult {
	t.Helper()
	var events []Event
	err := h.rt.Chat(context.Background(), id, message, func() {}, func(ev Event) { events = append(events, ev) })
	return chatResult{events: events, err: err}
}

func (h *harness) chat(t *testing.T, id, message string) []Event {
	t.Helper()
	res := h.chatRun(t, id, message)
	if res.err != nil {
		t.Fatalf("chat %q: %v", message, res.err)
	}
	return res.events
}

func (h *harness) mustConfig(t *testing.T, forceRefresh bool) ConfigSnapshot {
	t.Helper()
	snapshot, err := h.rt.Config(context.Background(), forceRefresh)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return snapshot
}

func eventTypes(events []Event) []string {
	types := make([]string, len(events))
	for i, ev := range events {
		types[i] = ev.Type
	}
	return types
}

func requestRoles(req llm.ChatRequest) string {
	roles := make([]string, len(req.Messages))
	for i, m := range req.Messages {
		roles[i] = string(m.Role)
	}
	return strings.Join(roles, ",")
}

func TestNewRejectsMissingDependencies(t *testing.T) {
	deps := buildDependencies(t, "", "", nil)
	deps.writeConfig(t, testConfig())
	for _, tc := range []struct {
		name   string
		mutate func(cfg *Config)
	}{
		{name: "store", mutate: func(cfg *Config) { cfg.Store = nil }},
		{name: "config manager", mutate: func(cfg *Config) { cfg.ConfigManager = nil }},
		{name: "agent", mutate: func(cfg *Config) { cfg.Agent = nil }},
		{name: "registry", mutate: func(cfg *Config) { cfg.Registry = nil }},
		{name: "workdir", mutate: func(cfg *Config) { cfg.Workdir = " " }},
		{name: "provider factory", mutate: func(cfg *Config) { cfg.ProviderFactory = nil }},
	} {
		cfg := deps.runtimeConfig()
		tc.mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: expected error for missing dependency", tc.name)
		}
	}
	if _, err := New(deps.runtimeConfig()); err != nil {
		t.Fatalf("expected complete dependencies to build, got %v", err)
	}
}

func requireUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("needs an unprivileged user: root bypasses the file permissions this test uses to make a write fail, so run the test suite as a non-root user")
	}
}

func TestNewFailsFastWhenPersistedSessionsAreUnreadable(t *testing.T) {
	requireUnprivileged(t)
	deps := buildDependencies(t, "", "", nil)
	deps.writeConfig(t, testConfig())
	if err := os.Chmod(deps.store.SessionsDir(), 0o000); err != nil {
		t.Fatalf("chmod sessions dir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(deps.store.SessionsDir(), 0o700) })
	if _, err := New(deps.runtimeConfig()); err == nil {
		t.Fatal("expected error when persisted sessions cannot be listed")
	}
}

func TestUnknownSessionReturnsNotFound(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	for name, call := range map[string]func() error{
		"get": func() error { _, err := h.rt.GetSession("missing"); return err },
		"patch": func() error {
			_, err := h.rt.PatchSession(context.Background(), "missing", PatchSessionInput{})
			return err
		},
		"delete":  func() error { return h.rt.DeleteSession("missing") },
		"chat":    func() error { return h.rt.Chat(context.Background(), "missing", "hi", nil, nil) },
		"compact": func() error { _, err := h.rt.CompactSession(context.Background(), "missing", ""); return err },
		"cancel":  func() error { _, err := h.rt.CancelSession("missing"); return err },
	} {
		if err := call(); !errors.Is(err, ErrSessionNotFound) {
			t.Errorf("%s: expected ErrSessionNotFound, got %v", name, err)
		}
	}
}

func TestCreateSessionResolvesDefaultAndExplicitModel(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})

	implicit := h.createSession(t, "")
	explicit := h.createSession(t, "alt")
	if implicit.ID == "" || explicit.ID == "" || implicit.ID == explicit.ID {
		t.Fatalf("expected distinct session ids, got %q and %q", implicit.ID, explicit.ID)
	}
	if implicit.Model != "local" || explicit.Model != "alt" {
		t.Fatalf("unexpected models: implicit=%q explicit=%q", implicit.Model, explicit.Model)
	}
	for _, detail := range []SessionDetail{implicit, explicit} {
		if detail.Workdir != h.workdir || detail.ContextWindow != store.DefaultContextWindow || !detail.ContextWindowDefault {
			t.Fatalf("unexpected session detail: %+v", detail)
		}
		if detail.Messages == nil || len(detail.Messages) != 0 || detail.Compactions == nil || len(detail.Compactions) != 0 {
			t.Fatalf("expected empty non-null collections, got %+v", detail)
		}
		info, err := os.Stat(filepath.Join(h.st.SessionsDir(), detail.ID+".jsonl"))
		if err != nil {
			t.Fatalf("expected JSONL on disk: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected JSONL mode 0600, got %o", info.Mode().Perm())
		}
	}

	if _, err := h.rt.CreateSession(context.Background(), "ghost"); !errors.Is(err, ErrInvalidModel) {
		t.Fatalf("expected ErrInvalidModel for unknown model, got %v", err)
	}
	if got := len(h.rt.ListSessions()); got != 2 {
		t.Fatalf("expected 2 sessions after failed create, got %d", got)
	}
}

func TestCreateSessionWithoutAnyModelLeavesModelEmpty(t *testing.T) {
	cfg := testConfig()
	cfg.Agent.DefaultModel = ""
	cfg.Models = map[string]store.ModelConfig{}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	if detail.Model != "" {
		t.Fatalf("expected empty model, got %q", detail.Model)
	}
	err := h.rt.Chat(context.Background(), detail.ID, "hi", nil, nil)
	if !errors.Is(err, ErrInvalidModel) {
		t.Fatalf("expected ErrInvalidModel when no model is resolvable, got %v", err)
	}
}

func TestPatchSessionUpdatesMetaAndValidatesModel(t *testing.T) {
	cfg := testConfig()
	cfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1", ContextWindow: 32000}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	if detail.ContextWindow != 32000 || detail.ContextWindowDefault {
		t.Fatalf("expected explicit context window, got %+v", detail)
	}

	title, model := "  Custom Title  ", "alt"
	summary, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &title, Model: &model})
	if err != nil {
		t.Fatalf("patch session: %v", err)
	}
	if summary.Title != "Custom Title" || summary.Model != "alt" || summary.ID != detail.ID {
		t.Fatalf("unexpected patch summary: %+v", summary)
	}

	bad := "does-not-exist"
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &bad, Model: &bad}); !errors.Is(err, ErrInvalidModel) {
		t.Fatalf("expected ErrInvalidModel, got %v", err)
	}
	got, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.Title != "Custom Title" || got.Model != "alt" || got.ContextWindow != store.DefaultContextWindow {
		t.Fatalf("failed patch mutated session: %+v", got)
	}

	persisted, err := h.st.LoadSession(detail.ID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if persisted.Meta.Title != "Custom Title" || persisted.Meta.Model != "alt" {
		t.Fatalf("patched meta not persisted: %+v", persisted.Meta)
	}
}

func TestListSessionsSortsByUpdatedAtDescAndDeleteRemovesDiskFile(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	h.providers["p"].setQueue(textReply("ok", llm.Usage{TotalTokens: 5}), textReply("ok", llm.Usage{TotalTokens: 5}))

	older := h.createSession(t, "")
	time.Sleep(10 * time.Millisecond)
	deleted := h.createSession(t, "")
	time.Sleep(10 * time.Millisecond)
	newest := h.createSession(t, "")
	time.Sleep(10 * time.Millisecond)
	h.chat(t, older.ID, "bump oldest session")

	list := h.rt.ListSessions()
	if len(list) != 3 {
		t.Fatalf("expected 3 sessions, got %d", len(list))
	}
	if detail, err := h.rt.GetSession(older.ID); err != nil || len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages on the chatted session, got %+v err=%v", detail.Messages, err)
	}
	if list[0].ID != older.ID || list[0].Title != "bump oldest session" {
		t.Fatalf("expected the chatted session first, got %+v", list[0])
	}
	if list[1].ID != newest.ID || list[2].ID != deleted.ID {
		t.Fatalf("unexpected ordering: [%s, %s, %s]", list[0].ID, list[1].ID, list[2].ID)
	}

	if err := h.rt.DeleteSession(deleted.ID); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.st.SessionsDir(), deleted.ID+".jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected JSONL removed from disk, got %v", err)
	}
	if _, err := h.rt.GetSession(deleted.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound after delete, got %v", err)
	}
	if err := h.rt.DeleteSession(deleted.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound on second delete, got %v", err)
	}
	if got := len(h.rt.ListSessions()); got != 2 {
		t.Fatalf("expected 2 sessions after delete, got %d", got)
	}
}

func TestSessionTitleCollapsesWhitespaceAndTruncatesByRunes(t *testing.T) {
	cases := map[string]string{
		"   Fix   build\n  script  now   ":       "Fix build script now",
		strings.Repeat("short", 2):               "shortshort",
		strings.Repeat("한글🚀", 40):                string([]rune(strings.Repeat("한글🚀", 40))[:60]) + "...",
		"word " + strings.Repeat("boundary", 10): "word " + strings.Repeat("boundary", 6) + "boundar...",
	}
	for input, want := range cases {
		if got := deriveSessionTitle(input); got != want {
			t.Errorf("deriveSessionTitle(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCancelIdleSessionReportsFalse(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "")
	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || cancelled {
		t.Fatalf("expected cancelled=false for idle session, got %v err=%v", cancelled, err)
	}
}
