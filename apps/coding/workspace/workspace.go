package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goru/apps/coding/config"
	"goru/apps/coding/prompt"
	"goru/apps/coding/tasks"
	"goru/core/llm"
	"goru/core/session"
	"goru/core/tool"
	"goru/providers/opencode"
	"goru/store/jsonl"
	"goru/tools/fs"
	"goru/tools/shell"
)

type StoreFactory func(id string) (session.Store, error)

type Config struct {
	Paths               config.Paths
	ConfigManager       *config.ConfigManager
	Registry            *tool.Registry
	Shells              *shell.Catalog
	Workdir             string
	ProviderFactory     ProviderFactory
	OpenCodeAuth        OAuthClient
	SessionStoreFactory StoreFactory
	TaskStoreFactory    StoreFactory
}

type sessionEntry struct {
	meta SessionMeta
	sess *session.Session
}

type Workspace struct {
	paths               config.Paths
	config              *config.ConfigManager
	catalog             *modelCatalog
	quotas              *quotaManager
	registry            *tool.Registry
	shells              *shell.Catalog
	tasks               *tasks.Manager
	homeDir             string
	workdir             string
	auth                OAuthClient
	baseFactory         ProviderFactory
	sessionStoreFactory StoreFactory

	refreshMu  sync.Mutex
	oauthMu    sync.Mutex
	logins     map[string]*oauthLogin
	oauthEpoch map[string]uint64
	now        func() time.Time

	mu        sync.Mutex
	sessions  map[string]*sessionEntry
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	closeOnce sync.Once
	closed    bool
}

func New(cfg Config) (*Workspace, error) {
	switch {
	case strings.TrimSpace(cfg.Paths.HomeDir) == "":
		return nil, fmt.Errorf("workspace: paths are required")
	case cfg.ConfigManager == nil:
		return nil, fmt.Errorf("workspace: config manager is required")
	case cfg.Registry == nil:
		return nil, fmt.Errorf("workspace: tool registry is required")
	case cfg.Shells == nil:
		return nil, fmt.Errorf("workspace: shell catalog is required")
	case strings.TrimSpace(cfg.Workdir) == "":
		return nil, fmt.Errorf("workspace: workdir is required")
	case cfg.ProviderFactory == nil:
		return nil, fmt.Errorf("workspace: provider factory is required")
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())
	auth := cfg.OpenCodeAuth
	if auth == nil {
		auth = opencode.NewOpenCodeAuthClient()
	}
	sessFactory := cfg.SessionStoreFactory
	if sessFactory == nil {
		sessDir := cfg.Paths.SessionsDir()
		sessFactory = func(id string) (session.Store, error) {
			return jsonl.New(filepath.Join(sessDir, id+".jsonl"))
		}
	}
	taskFactory := cfg.TaskStoreFactory
	if taskFactory == nil {
		tasksDir := cfg.Paths.TasksDir()
		taskFactory = func(id string) (session.Store, error) {
			return jsonl.New(filepath.Join(tasksDir, id+".jsonl"))
		}
	}

	ws := &Workspace{
		paths:               cfg.Paths,
		config:              cfg.ConfigManager,
		quotas:              newQuotaManager(),
		registry:            cfg.Registry,
		shells:              cfg.Shells,
		homeDir:             cfg.Paths.HomeDir,
		workdir:             cfg.Workdir,
		auth:                auth,
		baseFactory:         cfg.ProviderFactory,
		sessionStoreFactory: sessFactory,
		logins:              make(map[string]*oauthLogin),
		oauthEpoch:          make(map[string]uint64),
		now:                 time.Now,
		sessions:            make(map[string]*sessionEntry),
		bgCtx:               bgCtx,
		bgCancel:            bgCancel,
	}
	ws.catalog = newModelCatalog(ws.wrapProviderFactory(cfg.ProviderFactory))

	metaStore, err := tasks.NewDirMetaStore(cfg.Paths.TasksDir())
	if err != nil {
		bgCancel()
		return nil, fmt.Errorf("workspace: init task meta store: %w", err)
	}
	taskMgr, err := tasks.NewManager(tasks.ManagerConfig{
		StoreFactory: taskFactory,
		MetaStore:    metaStore,
		Config:       cfg.ConfigManager.Current,
		ValidateShell: func(name string) error {
			_, err := cfg.Shells.Resolve(name)
			return err
		},
		Resolve: ws.resolveTaskRunConfig,
		Deliver: ws.deliverTaskResult,
	})
	if err != nil {
		bgCancel()
		return nil, fmt.Errorf("workspace: init task manager: %w", err)
	}
	ws.tasks = taskMgr
	for _, t := range tasks.Tools(taskMgr) {
		ws.registry.Register(t)
	}

	if err := ws.loadSessionMetas(); err != nil {
		taskMgr.Close()
		bgCancel()
		return nil, fmt.Errorf("workspace: load sessions: %w", err)
	}
	return ws, nil
}

func (r *Workspace) Close() {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		openSessions := make([]*session.Session, 0, len(r.sessions))
		for _, e := range r.sessions {
			if e.sess != nil {
				openSessions = append(openSessions, e.sess)
			}
		}
		r.mu.Unlock()

		if r.tasks != nil {
			r.tasks.Close()
		}
		for _, sess := range openSessions {
			sess.Close()
		}
		r.bgCancel()
	})
}

func (r *Workspace) Config(ctx context.Context, forceRefresh bool) (ConfigSnapshot, error) {
	cfg, gen := r.config.CurrentWithGeneration()
	models, discoveryErrors, err := r.catalog.listOptions(ctx, cfg, gen, forceRefresh)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	defaultShell := ""
	if def, ok := r.shells.Default(); ok {
		defaultShell = def.Info().ID
	}
	return ConfigSnapshot{
		DefaultModel:    defaultModelKey(cfg, models),
		Workdir:         r.workdir,
		HomeDir:         r.homeDir,
		Tools:           r.registry.Names(),
		Shells:          r.shells.Names(),
		DefaultShell:    defaultShell,
		MaxSteps:        cfg.Agent.MaxSteps,
		Models:          models,
		DiscoveryErrors: discoveryErrors,
	}, nil
}

func (r *Workspace) loadSessionMetas() error {
	dir := r.paths.SessionsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".meta.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return err
		}
		var meta SessionMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			return fmt.Errorf("parse %s: %w", entry.Name(), err)
		}
		if meta.ID == "" {
			continue
		}
		r.sessions[meta.ID] = &sessionEntry{meta: meta}
	}
	return nil
}

func (r *Workspace) saveSessionMeta(meta SessionMeta) error {
	return config.WriteJSONAtomic(filepath.Join(r.paths.SessionsDir(), meta.ID+".meta.json"), meta)
}

type runConfigParams struct {
	id                 string
	workdir            string
	shell              string
	model              string
	depth              int
	maxSteps           int
	registry           session.ToolExecutor
	toolSpecs          []llm.ToolSpec
	customSystemPrompt string
	subagent           *prompt.SubagentRole
}

func (r *Workspace) buildRunConfig(ctx context.Context, cfg config.Config, gen uint64, params runConfigParams) (session.RunConfig, error) {
	modelKey := strings.TrimSpace(params.model)
	if modelKey == "" {
		modelKey = strings.TrimSpace(cfg.Agent.DefaultModel)
	}
	resolved, err := r.catalog.resolve(ctx, cfg, gen, modelKey)
	if err != nil {
		return session.RunConfig{}, err
	}
	ctxWindow, _ := r.catalog.contextWindow(cfg, resolved.Key)
	sh, shellHint := r.resolveShell(params.shell)
	sysPrompt := prompt.Build(prompt.Options{
		Workdir:            params.workdir,
		HomeDir:            r.homeDir,
		Model:              resolved.ModelID,
		Shell:              shellHint,
		Depth:              params.depth,
		MaxDepth:           cfg.Agent.Subagents.MaxDepth,
		Tools:              params.toolSpecs,
		CustomSystemPrompt: params.customSystemPrompt,
		AppendSystemPrompt: cfg.Agent.AppendSystemPrompt,
		Subagent:           params.subagent,
	})
	return session.RunConfig{
		Provider:      resolved.Provider,
		Model:         resolved.ModelID,
		Registry:      params.registry,
		MaxSteps:      params.maxSteps,
		SystemPrompt:  sysPrompt,
		ContextWindow: ctxWindow,
		Compaction:    r.buildCompactionConfig(ctx, cfg, gen, resolved.Provider, resolved.ModelID),
		Redact:        func(s string) string { return r.redactRunText(cfg, s) },
		ToolContext: func(tctx context.Context) context.Context {
			tctx = fs.WithWorkdir(tctx, params.workdir)
			tctx = shell.WithRunner(tctx, sh)
			tctx = tasks.WithCaller(tctx, tasks.Caller{
				ID:      params.id,
				Workdir: params.workdir,
				Shell:   params.shell,
				Model:   modelKey,
				Depth:   params.depth,
			})
			return tctx
		},
	}, nil
}

func (r *Workspace) resolveTaskRunConfig(ctx context.Context, meta tasks.Meta, role config.EffectiveSubagent) (session.RunConfig, error) {
	cfg, gen := r.config.CurrentWithGeneration()
	toolNames := role.Tools
	if meta.Depth < cfg.Agent.Subagents.MaxDepth {
		toolNames = append(append([]string(nil), toolNames...), config.SubagentManagementToolNames()...)
	}
	var reg session.ToolExecutor
	var specs []llm.ToolSpec
	if len(toolNames) > 0 {
		available := make([]string, 0, len(toolNames))
		allNames := make(map[string]bool)
		for _, n := range r.registry.Names() {
			allNames[n] = true
		}
		for _, n := range toolNames {
			if allNames[n] {
				available = append(available, n)
			}
		}
		subset, err := r.registry.Subset(available)
		if err != nil {
			return session.RunConfig{}, err
		}
		reg = subset
		specs = subset.Specs()
	}

	maxSteps := cfg.Agent.MaxSteps
	if role.MaxSteps != nil {
		maxSteps = *role.MaxSteps
	}
	return r.buildRunConfig(ctx, cfg, gen, runConfigParams{
		id:        meta.ID,
		workdir:   meta.Workdir,
		shell:     meta.Shell,
		model:     meta.Model,
		depth:     meta.Depth,
		maxSteps:  maxSteps,
		registry:  reg,
		toolSpecs: specs,
		subagent: &prompt.SubagentRole{
			Name:         role.Name,
			Instructions: role.Prompt,
		},
	})
}

func (r *Workspace) deliverTaskResult(ownerSessionID, msg string) {
	go func() {
		r.mu.Lock()
		entry, ok := r.sessions[ownerSessionID]
		r.mu.Unlock()
		if !ok {
			return
		}
		sess, err := r.ensureSessionOpen(r.bgCtx, entry)
		if err != nil {
			return
		}
		r.mu.Lock()
		meta := entry.meta
		r.mu.Unlock()
		runCfg, err := r.buildUserRunConfig(r.bgCtx, meta)
		if err != nil {
			return
		}
		_, _ = sess.Submit(r.bgCtx, session.Input{Kind: session.InputSystemNote, Text: msg}, runCfg)
	}()
}

func (r *Workspace) resolveShell(choice string) (shell.Runner, string) {
	var sh shell.Runner
	if choice != "" && choice != "auto" {
		if resolved, err := r.shells.Resolve(choice); err == nil {
			sh = resolved
		}
	}
	if sh == nil {
		if def, ok := r.shells.Default(); ok {
			sh = def
		}
	}
	if sh == nil {
		return nil, ""
	}
	info := sh.Info()
	return sh, fmt.Sprintf("%s (%s)", info.ID, info.CommandHint)
}

func (r *Workspace) buildCompactionConfig(ctx context.Context, cfg config.Config, gen uint64, fallbackProv llm.Provider, fallbackModel string) *session.CompactionConfig {
	if !cfg.Agent.Compaction.IsEnabled() {
		return nil
	}
	prov := fallbackProv
	model := fallbackModel
	if cmpModel := strings.TrimSpace(cfg.Agent.Compaction.Model); cmpModel != "" {
		if resolved, err := r.catalog.resolve(ctx, cfg, gen, cmpModel); err == nil {
			prov = resolved.Provider
			model = resolved.ModelID
		}
	}
	return &session.CompactionConfig{
		ReserveTokens:    cfg.Agent.Compaction.ReserveTokens,
		KeepRecentTokens: cfg.Agent.Compaction.KeepRecentTokens,
		Provider:         prov,
		Model:            model,
	}
}
