package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/runner"
	"goru/internal/store"
	"goru/internal/tool"
)

type fakeShellRunner struct {
	mu       sync.Mutex
	info     runner.Info
	runs     int
	commands []string
}

func newFakeShellRunner(id, hint string) *fakeShellRunner {
	return &fakeShellRunner{info: runner.Info{ID: id, CommandHint: hint}}
}

func (f *fakeShellRunner) Info() runner.Info {
	return f.info
}

func (f *fakeShellRunner) Run(_ context.Context, req runner.Request) runner.Outcome {
	f.mu.Lock()
	f.runs++
	f.commands = append(f.commands, req.Command)
	f.mu.Unlock()
	if req.Stdout != nil {
		if _, err := io.WriteString(req.Stdout, f.info.ID+" output\n"); err != nil {
			return runner.Outcome{WaitErr: err}
		}
	}
	return runner.Outcome{}
}

func (f *fakeShellRunner) snapshot() (int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs, slices.Clone(f.commands)
}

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
	models    []llm.ModelInfo
	listErr   error
	listHook  func(ctx context.Context) ([]llm.ModelInfo, error)
	listCalls int
}

func infos(ids ...string) []llm.ModelInfo {
	models := make([]llm.ModelInfo, len(ids))
	for i, id := range ids {
		models[i] = llm.ModelInfo{ID: id}
	}
	return models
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

func (p *scriptedProvider) ListModels(ctx context.Context) ([]llm.ModelInfo, error) {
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

func (p *scriptedProvider) setListHook(hook func(ctx context.Context) ([]llm.ModelInfo, error)) {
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
	shells   *runner.Catalog
	factory  ProviderFactory
	auth     *llm.OpenCodeAuthClient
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
	ag, err := agent.New(agent.Config{Workdir: workdir, HomeDir: st.HomeDir()})
	if err != nil {
		t.Fatalf("agent: %v", err)
	}
	factory := func(name string, _ store.ProviderConfig) (provider, error) {
		p := providers[name]
		if p == nil {
			return nil, fmt.Errorf("unknown test provider %q", name)
		}
		return p, nil
	}
	shells := runner.NewCatalog(
		newFakeShellRunner("bash", "bash -c"),
		newFakeShellRunner("sh", "sh -c"),
	)
	return dependencies{store: st, agent: ag, registry: reg, shells: shells, workdir: workdir, factory: factory}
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
		Shells:          d.shells,
		Workdir:         d.workdir,
		ProviderFactory: d.factory,
		OpenCodeAuth:    d.auth,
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
		{name: "shells", mutate: func(cfg *Config) { cfg.Shells = nil }},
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

const requireCoverageEnv = "GORU_REQUIRE_PERMISSION_COVERAGE"

func requireCoverage() (bool, error) {
	switch mode := os.Getenv(requireCoverageEnv); mode {
	case "":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be 1 or unset, got %q", requireCoverageEnv, mode)
	}
}

func skipUnlessCoverageIsRequired(t *testing.T, reason string) {
	t.Helper()
	required, err := requireCoverage()
	if err != nil {
		t.Fatal(err)
	}
	if required {
		t.Fatalf("%s=1 forbids skipping this test: %s", requireCoverageEnv, reason)
	}
	t.Skip(reason)
}

func requireUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		return
	}
	skipUnlessCoverageIsRequired(t, "needs an unprivileged user: root bypasses the file permissions this test uses to make a write fail, so run the test suite as a non-root user")
}

func TestNewFailsFastWhenPersistedSessionsAreUnreadable(t *testing.T) {
	deps := buildDependencies(t, "", "", nil)
	deps.writeConfig(t, testConfig())
	makeSessionsDirUnreadable(t, deps.store.SessionsDir())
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
	hexID := regexp.MustCompile(`^[0-9a-f]{16}$`)
	if !hexID.MatchString(implicit.ID) || !hexID.MatchString(explicit.ID) || implicit.ID == explicit.ID {
		t.Fatalf("expected distinct 16-char lowercase hex session ids, got %q and %q", implicit.ID, explicit.ID)
	}
	if implicit.Model != "local" || explicit.Model != "alt" {
		t.Fatalf("unexpected models: implicit=%q explicit=%q", implicit.Model, explicit.Model)
	}
	if implicit.Shell != runner.AutoChoice || explicit.Shell != runner.AutoChoice {
		t.Fatalf("new sessions must expose auto shell, got implicit=%q explicit=%q", implicit.Shell, explicit.Shell)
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
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("expected JSONL mode 0600, got %o", info.Mode().Perm())
		}
	}

	if _, err := h.rt.CreateSession(context.Background(), "ghost"); !errors.Is(err, ErrInvalidModel) {
		t.Fatalf("expected ErrInvalidModel for unknown model, got %v", err)
	}
	list := h.rt.ListSessions()
	if got := len(list); got != 2 {
		t.Fatalf("expected 2 sessions after failed create, got %d", got)
	}
	for _, summary := range list {
		if summary.Shell != runner.AutoChoice {
			t.Fatalf("listed sessions must expose auto shell, got %+v", summary)
		}
	}
	got, err := h.rt.GetSession(implicit.ID)
	if err != nil || got.Shell != runner.AutoChoice {
		t.Fatalf("loaded session must expose auto shell, got %+v err=%v", got, err)
	}
	persisted, err := h.st.LoadSession(implicit.ID)
	if err != nil || persisted.Meta.Shell != runner.AutoChoice {
		t.Fatalf("persisted session must store auto shell, got %+v err=%v", persisted, err)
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

func newShellHarness(t *testing.T, shells ...runner.Runner) (*harness, *scriptedProvider) {
	t.Helper()
	p := &scriptedProvider{}
	deps := buildDependencies(t, "", "", map[string]*scriptedProvider{"p": p})
	deps.writeConfig(t, testConfig())
	deps.shells = runner.NewCatalog(shells...)
	shellTool, err := tool.NewShellToolWithOptions(tool.ShellOptions{
		Workdir:           deps.workdir,
		SpillDir:          deps.store.ShellSpillDir(),
		DefaultTimeoutSec: func() int { return 120 },
		MaxTimeoutSec:     func() int { return 600 },
	})
	if err != nil {
		t.Fatalf("new shell tool: %v", err)
	}
	deps.registry.Register(shellTool)
	return startHarness(t, deps, map[string]*scriptedProvider{"p": p}), p
}

func TestLegacySessionsNormalizeEmptyShell(t *testing.T) {
	providers := map[string]*scriptedProvider{"p": {}}
	deps := buildDependencies(t, "", "", providers)
	deps.writeConfig(t, testConfig())
	seeded := map[string]string{"aaaa0001": "", "bbbb0002": " \t "}
	for id, shell := range seeded {
		if err := deps.store.CreateSession(store.SessionMeta{ID: id, Shell: shell}); err != nil {
			t.Fatalf("seed session %s: %v", id, err)
		}
	}
	h := startHarness(t, deps, providers)
	list := h.rt.ListSessions()
	if len(list) != len(seeded) {
		t.Fatalf("expected %d sessions, got %+v", len(seeded), list)
	}
	for _, summary := range list {
		if summary.Shell != runner.AutoChoice {
			t.Fatalf("listed legacy session %s must expose auto shell, got %q", summary.ID, summary.Shell)
		}
		detail, err := h.rt.GetSession(summary.ID)
		if err != nil {
			t.Fatalf("get session %s: %v", summary.ID, err)
		}
		if detail.Shell != runner.AutoChoice {
			t.Fatalf("loaded legacy session %s must expose auto shell, got %q", summary.ID, detail.Shell)
		}
	}
}

func TestPatchSessionShellSelectionPersistsAndAppliesToNextRun(t *testing.T) {
	bash := newFakeShellRunner("bash", "bash -c")
	sh := newFakeShellRunner("sh", "sh -c")
	h, p := newShellHarness(t, bash, sh)
	detail := h.createSession(t, "")
	if detail.Shell != runner.AutoChoice {
		t.Fatalf("expected new session shell auto, got %q", detail.Shell)
	}

	p.setQueue(
		toolReply("tc1", "shell", `{"command":"auto-command"}`, llm.Usage{}),
		textReply("auto done", llm.Usage{}),
	)
	h.chat(t, detail.ID, "run auto")
	if got := chatRequestSystemPrompt(p.requests[0]); !strings.Contains(got, "Shell: bash (bash -c)") {
		t.Fatalf("auto shell run must advertise the default shell, got:\n%s", got)
	}
	if runs, commands := bash.snapshot(); runs != 1 || len(commands) != 1 || commands[0] != "auto-command" {
		t.Fatalf("expected auto run through default bash runner, got runs=%d commands=%v", runs, commands)
	}
	if runs, _ := sh.snapshot(); runs != 0 {
		t.Fatalf("expected sh runner untouched by auto run, got %d runs", runs)
	}

	choice := " SH "
	summary, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Shell: &choice})
	if err != nil {
		t.Fatalf("patch shell: %v", err)
	}
	if summary.Shell != "sh" {
		t.Fatalf("expected canonical shell sh in summary, got %q", summary.Shell)
	}
	persisted, err := h.st.LoadSession(detail.ID)
	if err != nil || persisted.Meta.Shell != "sh" {
		t.Fatalf("expected persisted shell sh, got %+v err=%v", persisted, err)
	}
	loaded, err := h.rt.GetSession(detail.ID)
	if err != nil || loaded.Shell != "sh" {
		t.Fatalf("expected loaded session shell sh, got %+v err=%v", loaded, err)
	}

	p.clearRequests()
	p.setQueue(
		toolReply("tc2", "shell", `{"command":"sh-command"}`, llm.Usage{}),
		textReply("sh done", llm.Usage{}),
	)
	h.chat(t, detail.ID, "run sh")
	if got := chatRequestSystemPrompt(p.requests[0]); !strings.Contains(got, "Shell: sh (sh -c)") || !strings.Contains(got, "The shell tool runs commands via sh (sh -c); write commands using that shell's syntax.") {
		t.Fatalf("patched shell run must advertise sh with its syntax guideline, got:\n%s", got)
	}
	if runs, commands := sh.snapshot(); runs != 1 || len(commands) != 1 || commands[0] != "sh-command" {
		t.Fatalf("expected patched run through sh runner, got runs=%d commands=%v", runs, commands)
	}
	if runs, _ := bash.snapshot(); runs != 1 {
		t.Fatalf("expected bash runner not reused after shell patch, got %d runs", runs)
	}
}

func TestPatchSessionRejectsUnknownOrUnavailableShell(t *testing.T) {
	h, _ := newShellHarness(t, newFakeShellRunner("bash", "bash -c"), newFakeShellRunner("sh", "sh -c"))
	detail := h.createSession(t, "")
	for _, tc := range []struct {
		name   string
		choice string
		want   string
	}{
		{name: "unknown", choice: "zsh", want: "unknown shell"},
		{name: "unavailable", choice: "cmd", want: "not available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			choice := tc.choice
			_, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Shell: &choice})
			if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected ErrInvalidInput mentioning %q, got %v", tc.want, err)
			}
		})
	}
	got, err := h.rt.GetSession(detail.ID)
	if err != nil || got.Shell != runner.AutoChoice {
		t.Fatalf("rejected patch must leave shell auto, got %+v err=%v", got, err)
	}
}

func TestShellChangeDoesNotAlterInFlightRun(t *testing.T) {
	bash := newFakeShellRunner("bash", "bash -c")
	sh := newFakeShellRunner("sh", "sh -c")
	h, p := newShellHarness(t, bash, sh)
	detail := h.createSession(t, "")
	started := make(chan struct{})
	release := newReleaseGate(t)
	var once sync.Once
	p.setHandler(func(ctx context.Context, call int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if call == 1 {
			once.Do(func() { close(started) })
			release.wait()
			return respond(ctx, toolReply("tc1", "shell", `{"command":"in-flight"}`, llm.Usage{}), onDelta)
		}
		return respond(ctx, textReply("done", llm.Usage{}), onDelta)
	})
	held := startChat(h, detail.ID, "hold")
	awaitSignal(t, started)
	choice := "sh"
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Shell: &choice}); err != nil {
		t.Fatalf("patch shell while running: %v", err)
	}
	release.release()
	first := await(t, "the in-flight chat to finish", held)
	if first.err != nil || !hasEventType(first.events, agent.EventDone) {
		t.Fatalf("in-flight chat failed after shell patch: err=%v events=%v", first.err, eventTypes(first.events))
	}
	if got := chatRequestSystemPrompt(p.lastRequest()); !strings.Contains(got, "Shell: bash (bash -c)") {
		t.Fatalf("in-flight run must keep its starting shell prompt, got:\n%s", got)
	}
	if runs, commands := bash.snapshot(); runs != 1 || len(commands) != 1 || commands[0] != "in-flight" {
		t.Fatalf("in-flight run must execute through its starting bash runner, got runs=%d commands=%v", runs, commands)
	}
	if runs, _ := sh.snapshot(); runs != 0 {
		t.Fatalf("in-flight run must not switch to the patched sh runner, got %d runs", runs)
	}

	p.setQueue(
		toolReply("tc2", "shell", `{"command":"after-patch"}`, llm.Usage{}),
		textReply("done", llm.Usage{}),
	)
	h.chat(t, detail.ID, "after")
	if runs, commands := sh.snapshot(); runs != 1 || len(commands) != 1 || commands[0] != "after-patch" {
		t.Fatalf("next run must use the patched sh runner, got runs=%d commands=%v", runs, commands)
	}
	if runs, _ := bash.snapshot(); runs != 1 {
		t.Fatalf("patched run must not reuse bash, got %d runs", runs)
	}
}

func TestChatFailsClearlyWhenShellCannotBeResolved(t *testing.T) {
	t.Run("no shells available", func(t *testing.T) {
		h, p := newShellHarness(t)
		detail := h.createSession(t, "")
		snapshot := h.mustConfig(t, false)
		if len(snapshot.Shells) != 0 || snapshot.DefaultShell != "" {
			t.Fatalf("expected empty shell catalog in snapshot, got %+v", snapshot)
		}
		started := false
		err := h.rt.Chat(context.Background(), detail.ID, "hello", func() { started = true }, nil)
		if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "no shell available") {
			t.Fatalf("expected clear ErrInvalidInput for missing shells, got %v", err)
		}
		if started || p.requestCount() != 0 {
			t.Fatalf("chat with no shell must fail before starting, started=%v requests=%d", started, p.requestCount())
		}
		if got, err := h.rt.GetSession(detail.ID); err != nil || got.Shell != runner.AutoChoice {
			t.Fatalf("failed chat must keep session shell auto, got %+v err=%v", got, err)
		}
	})

	t.Run("stored explicit shell unavailable", func(t *testing.T) {
		p := &scriptedProvider{}
		deps := buildDependencies(t, "", "", map[string]*scriptedProvider{"p": p})
		deps.writeConfig(t, testConfig())
		deps.shells = runner.NewCatalog(newFakeShellRunner("bash", "bash -c"))
		const id = "0123456789abcdef"
		if err := deps.store.CreateSession(store.SessionMeta{ID: id, Shell: "sh"}); err != nil {
			t.Fatalf("seed session: %v", err)
		}
		h := startHarness(t, deps, map[string]*scriptedProvider{"p": p})
		if list := h.rt.ListSessions(); len(list) != 1 || list[0].Shell != "sh" {
			t.Fatalf("expected explicit shell exposed in listing, got %+v", list)
		}
		detail, err := h.rt.GetSession(id)
		if err != nil || detail.Shell != "sh" {
			t.Fatalf("expected explicit shell exposed in detail, got %+v err=%v", detail, err)
		}
		started := false
		err = h.rt.Chat(context.Background(), id, "hello", func() { started = true }, nil)
		if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), `"sh"`) || !strings.Contains(err.Error(), "not available") {
			t.Fatalf("expected clear ErrInvalidInput for unavailable stored shell, got %v", err)
		}
		if started || p.requestCount() != 0 {
			t.Fatalf("chat with unavailable shell must fail before starting, started=%v requests=%d", started, p.requestCount())
		}
	})
}
