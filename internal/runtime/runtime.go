package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/runner"
	"goru/internal/store"
	"goru/internal/tool"
)

type Config struct {
	Store           *store.Store
	ConfigManager   *store.ConfigManager
	Agent           *agent.Agent
	Registry        *tool.Registry
	Shells          *runner.Catalog
	Workdir         string
	ProviderFactory ProviderFactory
	OpenCodeAuth    *llm.OpenCodeAuthClient
}

type Runtime struct {
	agent       *agent.Agent
	store       *store.Store
	config      *store.ConfigManager
	catalog     *modelCatalog
	quotas      *quotaManager
	registry    *tool.Registry
	shells      *runner.Catalog
	homeDir     string
	workdir     string
	auth        *llm.OpenCodeAuthClient
	baseFactory ProviderFactory

	refreshMu  sync.Mutex
	oauthMu    sync.Mutex
	logins     map[string]*oauthLogin
	oauthEpoch map[string]uint64
	now        func() time.Time

	mu          sync.Mutex
	sessions    map[string]*session
	subs        map[string]map[*subscription]struct{}
	changed     chan struct{}
	wake        chan struct{}
	bgCtx       context.Context
	bgCancel    context.CancelFunc
	closeOnce   sync.Once
	closed      bool
	childActive int
	wg          sync.WaitGroup
}

func New(cfg Config) (*Runtime, error) {
	switch {
	case cfg.Store == nil:
		return nil, fmt.Errorf("runtime: store is required")
	case cfg.ConfigManager == nil:
		return nil, fmt.Errorf("runtime: config manager is required")
	case cfg.Agent == nil:
		return nil, fmt.Errorf("runtime: agent is required")
	case cfg.Registry == nil:
		return nil, fmt.Errorf("runtime: tool registry is required")
	case cfg.Shells == nil:
		return nil, fmt.Errorf("runtime: shell catalog is required")
	case strings.TrimSpace(cfg.Workdir) == "":
		return nil, fmt.Errorf("runtime: workdir is required")
	case cfg.ProviderFactory == nil:
		return nil, fmt.Errorf("runtime: provider factory is required")
	}

	metas, err := cfg.Store.ListSessions()
	if err != nil {
		return nil, fmt.Errorf("runtime: list persisted sessions: %w", err)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	auth := cfg.OpenCodeAuth
	if auth == nil {
		auth = llm.NewOpenCodeAuthClient()
	}
	rt := &Runtime{
		agent:       cfg.Agent,
		store:       cfg.Store,
		config:      cfg.ConfigManager,
		quotas:      newQuotaManager(),
		registry:    cfg.Registry,
		shells:      cfg.Shells,
		homeDir:     cfg.Store.HomeDir(),
		workdir:     cfg.Workdir,
		auth:        auth,
		baseFactory: cfg.ProviderFactory,
		logins:      make(map[string]*oauthLogin),
		oauthEpoch:  make(map[string]uint64),
		now:         time.Now,
		sessions:    make(map[string]*session, len(metas)),
		subs:        make(map[string]map[*subscription]struct{}),
		changed:     make(chan struct{}),
		wake:        make(chan struct{}, 1),
		bgCtx:       bgCtx,
		bgCancel:    bgCancel,
	}
	rt.catalog = newModelCatalog(rt.wrapProviderFactory(cfg.ProviderFactory))
	for _, meta := range metas {
		meta.Shell = normalizeSessionShell(meta.Shell)
		rt.sessions[meta.ID] = &session{meta: meta}
	}
	if err := rt.recoverTurns(); err != nil {
		rt.Close()
		return nil, fmt.Errorf("runtime: recover turns: %w", err)
	}
	rt.startDispatchLoop()
	return rt, nil
}

func (r *Runtime) Close() {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		var cancels []context.CancelFunc
		for _, sess := range r.sessions {
			if sess.active != nil && sess.active.cancel != nil {
				cancels = append(cancels, sess.active.cancel)
			}
		}
		r.notifyChangedLocked()
		r.mu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		r.bgCancel()
		r.wg.Wait()
	})
}

func (r *Runtime) Config(ctx context.Context, forceRefresh bool) (ConfigSnapshot, error) {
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
