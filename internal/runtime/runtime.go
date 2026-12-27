package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"goru/internal/agent"
	"goru/internal/store"
	"goru/internal/tool"
)

type Config struct {
	Store           *store.Store
	ConfigManager   *store.ConfigManager
	Agent           *agent.Agent
	Registry        *tool.Registry
	Workdir         string
	ProviderFactory ProviderFactory
}

type Runtime struct {
	agent    *agent.Agent
	store    *store.Store
	config   *store.ConfigManager
	catalog  *modelCatalog
	registry *tool.Registry
	homeDir  string
	workdir  string

	mu       sync.RWMutex
	sessions map[string]*session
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
	case strings.TrimSpace(cfg.Workdir) == "":
		return nil, fmt.Errorf("runtime: workdir is required")
	case cfg.ProviderFactory == nil:
		return nil, fmt.Errorf("runtime: provider factory is required")
	}

	metas, err := cfg.Store.ListSessions()
	if err != nil {
		return nil, fmt.Errorf("runtime: list persisted sessions: %w", err)
	}
	rt := &Runtime{
		agent:    cfg.Agent,
		store:    cfg.Store,
		config:   cfg.ConfigManager,
		catalog:  newModelCatalog(cfg.ProviderFactory),
		registry: cfg.Registry,
		homeDir:  cfg.Store.HomeDir(),
		workdir:  cfg.Workdir,
		sessions: make(map[string]*session, len(metas)),
	}
	for _, meta := range metas {
		rt.sessions[meta.ID] = &session{meta: meta}
	}
	return rt, nil
}

func (r *Runtime) Config(ctx context.Context, forceRefresh bool) (ConfigSnapshot, error) {
	cfg, gen := r.config.CurrentWithGeneration()
	models, discoveryErrors := r.catalog.listOptions(ctx, cfg, gen, forceRefresh)
	defaultModel := defaultModelKey(cfg, models)
	baseURL := ""
	if defaultModel != "" {
		rm, err := r.catalog.resolve(ctx, cfg, gen, defaultModel)
		if err != nil {
			return ConfigSnapshot{}, fmt.Errorf("default model: %w", err)
		}
		baseURL = rm.BaseURL
	}
	return ConfigSnapshot{
		DefaultModel:    defaultModel,
		BaseURL:         baseURL,
		Workdir:         r.workdir,
		HomeDir:         r.homeDir,
		Tools:           r.registry.Names(),
		MaxSteps:        cfg.Agent.MaxSteps,
		Models:          models,
		DiscoveryErrors: discoveryErrors,
	}, nil
}

func (r *Runtime) UpdateModelContextWindow(modelKey string, contextWindow int) (ModelContextUpdate, error) {
	key := strings.TrimSpace(modelKey)
	if key == "" {
		return ModelContextUpdate{}, fmt.Errorf("%w: model is required", ErrInvalidModel)
	}
	if contextWindow < 0 {
		return ModelContextUpdate{}, fmt.Errorf("%w: context_window must be >= 0", ErrInvalidInput)
	}
	updatedCfg, err := r.config.UpdateModelContextWindow(key, contextWindow)
	if err != nil {
		if errors.Is(err, store.ErrUnknownModel) || errors.Is(err, store.ErrUnknownProvider) {
			return ModelContextUpdate{}, fmt.Errorf("%w: %w", ErrInvalidModel, err)
		}
		return ModelContextUpdate{}, fmt.Errorf("update model context window: %w", err)
	}
	ctxWindow, isDefault := resolveContextWindow(updatedCfg, key)
	return ModelContextUpdate{
		Model:                key,
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
	}, nil
}
