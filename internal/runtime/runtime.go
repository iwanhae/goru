package runtime

import (
	"context"
	"fmt"
	"strings"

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
	*SessionManager

	registry *tool.Registry
	config   *store.ConfigManager
	catalog  *ModelCatalog
	homeDir  string
	workdir  string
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
	}

	catalog := NewModelCatalog(cfg.ProviderFactory)
	sessions, err := NewSessionManager(SessionManagerConfig{
		Agent:   cfg.Agent,
		Store:   cfg.Store,
		Catalog: catalog,
		Config:  cfg.ConfigManager.CurrentWithGeneration,
		Workdir: cfg.Workdir,
	})
	if err != nil {
		return nil, err
	}
	return &Runtime{
		SessionManager: sessions,
		registry:       cfg.Registry,
		config:         cfg.ConfigManager,
		catalog:        catalog,
		homeDir:        cfg.Store.HomeDir(),
		workdir:        cfg.Workdir,
	}, nil
}

func (r *Runtime) Config(ctx context.Context, forceRefresh bool) (ConfigSnapshot, error) {
	cfg, gen := r.config.CurrentWithGeneration()
	models, err := r.catalog.ListOptions(ctx, cfg, gen, forceRefresh)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	defaultModel := defaultModelKey(cfg, models)
	baseURL := ""
	if defaultModel != "" {
		rm, err := r.catalog.Resolve(ctx, cfg, gen, defaultModel)
		if err != nil {
			return ConfigSnapshot{}, fmt.Errorf("default model: %w", err)
		}
		baseURL = rm.BaseURL
	}
	return ConfigSnapshot{
		Model:        defaultModel,
		DefaultModel: defaultModel,
		BaseURL:      baseURL,
		Workdir:      r.workdir,
		HomeDir:      r.homeDir,
		Tools:        r.registry.Names(),
		MaxSteps:     cfg.Agent.MaxSteps,
		Models:       models,
	}, nil
}

func (r *Runtime) UpdateModelContextWindow(modelKey string, contextWindow int) (ModelContextUpdate, error) {
	if contextWindow < 0 {
		return ModelContextUpdate{}, fmt.Errorf("%w: context_window must be >= 0", ErrInvalidInput)
	}
	key := strings.TrimSpace(modelKey)
	updatedCfg, err := r.config.UpdateModelContextWindow(key, contextWindow)
	if err != nil {
		return ModelContextUpdate{}, fmt.Errorf("%w: %w", ErrInvalidModel, err)
	}
	ctxWindow, isDefault := resolveContextWindow(updatedCfg, key)
	return ModelContextUpdate{
		Model:                key,
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
	}, nil
}
