package runtime

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
)

const (
	modelDiscoverTimeout = 3 * time.Second
	modelDiscoverTTL     = 30 * time.Second
)

type ProviderFactory func(name string, cfg store.ProviderConfig) (llm.Provider, error)

func openAIProviderFactory(_ string, cfg store.ProviderConfig) (llm.Provider, error) {
	if cfg.Type != "openai" {
		return nil, fmt.Errorf("unsupported provider type %q (only \"openai\" is supported)", cfg.Type)
	}
	return llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:          cfg.BaseURL,
		APIKey:           store.ResolveAPIKey(cfg.APIKey),
		HeaderTimeout:    time.Duration(cfg.HeaderTimeoutSec) * time.Second,
		ChunkIdleTimeout: time.Duration(cfg.ChunkIdleTimeoutSec) * time.Second,
	}), nil
}

type ResolvedModel struct {
	Key      string
	Provider llm.Provider
	ModelID  string
	BaseURL  string
}

type discoveredCacheEntry struct {
	models    []string
	fetchedAt time.Time
}

type ModelCatalog struct {
	factory ProviderFactory
	now     func() time.Time

	mu         sync.Mutex
	gen        uint64
	providers  map[string]llm.Provider
	discovered map[string]discoveredCacheEntry
}

func NewModelCatalog(factory ProviderFactory) *ModelCatalog {
	if factory == nil {
		factory = openAIProviderFactory
	}
	return &ModelCatalog{
		factory: factory,
		now:     time.Now,
	}
}

func (c *ModelCatalog) snapshot(cfg store.Config, gen uint64) (map[string]llm.Provider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.providers != nil && c.gen == gen {
		return c.providers, nil
	}
	providers := make(map[string]llm.Provider, len(cfg.Providers))
	for name, pcfg := range cfg.Providers {
		provider, err := c.factory(name, pcfg)
		if err != nil {
			return nil, fmt.Errorf("build provider %q: %w", name, err)
		}
		providers[name] = provider
	}
	c.providers = providers
	c.discovered = make(map[string]discoveredCacheEntry)
	c.gen = gen
	return providers, nil
}

func (c *ModelCatalog) cachedModels(provName string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.discovered[provName]
	if !ok || c.now().Sub(entry.fetchedAt) >= modelDiscoverTTL {
		return nil, false
	}
	return entry.models, true
}

func (c *ModelCatalog) storeModels(gen uint64, provName string, models []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	c.discovered[provName] = discoveredCacheEntry{models: models, fetchedAt: c.now()}
}

func (c *ModelCatalog) discover(ctx context.Context, cfg store.Config, gen uint64, providers map[string]llm.Provider, provName string, forceRefresh bool) []string {
	if !forceRefresh {
		if models, ok := c.cachedModels(provName); ok {
			return models
		}
	}
	lister, ok := providers[provName].(llm.ModelLister)
	if !ok {
		return nil
	}
	dctx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
	fetched, err := lister.ListModels(dctx)
	cancel()
	if err != nil {
		log.Printf("warning: model auto-discovery failed for provider %q (%s): %v", provName, cfg.Providers[provName].BaseURL, err)
		return nil
	}
	c.storeModels(gen, provName, fetched)
	return fetched
}

func (c *ModelCatalog) ListOptions(ctx context.Context, cfg store.Config, gen uint64, forceRefresh bool) ([]ModelOption, error) {
	providers, err := c.snapshot(cfg, gen)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidModel, err)
	}

	options := make([]ModelOption, 0, len(cfg.Models))
	seen := make(map[string]struct{}, len(cfg.Models))
	for _, alias := range sortedKeys(cfg.Models) {
		mc := cfg.Models[alias]
		display := strings.TrimSpace(mc.Name)
		if display == "" {
			display = alias
		}
		ctxWindow, isDefault := resolveContextWindow(cfg, alias)
		options = append(options, ModelOption{
			ID:                   alias,
			Name:                 display,
			Provider:             mc.Provider,
			Model:                mc.Model,
			ContextWindow:        ctxWindow,
			ContextWindowDefault: isDefault,
		})
		seen[alias] = struct{}{}
	}

	for _, provName := range sortedKeys(cfg.Providers) {
		if !cfg.Providers[provName].AutoDiscover {
			continue
		}
		for _, modelID := range c.discover(ctx, cfg, gen, providers, provName, forceRefresh) {
			key := provName + "/" + modelID
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			options = append(options, ModelOption{
				ID:                   key,
				Name:                 modelID + " (" + provName + ")",
				Provider:             provName,
				Model:                modelID,
				ContextWindow:        store.DefaultContextWindow,
				ContextWindowDefault: true,
				Discovered:           true,
			})
		}
	}
	return options, nil
}

func (c *ModelCatalog) Resolve(ctx context.Context, cfg store.Config, gen uint64, requestedKey string) (ResolvedModel, error) {
	providers, err := c.snapshot(cfg, gen)
	if err != nil {
		return ResolvedModel{}, fmt.Errorf("%w: %w", ErrInvalidModel, err)
	}

	key := strings.TrimSpace(requestedKey)
	if key == "" {
		options, err := c.ListOptions(ctx, cfg, gen, false)
		if err != nil {
			return ResolvedModel{}, err
		}
		key = defaultModelKey(cfg, options)
	}
	if key == "" {
		return ResolvedModel{}, fmt.Errorf("%w: no model configured or discovered; define models in config.json or start a provider with auto_discover enabled", ErrInvalidModel)
	}

	if mc, ok := cfg.Models[key]; ok {
		prov, exists := providers[mc.Provider]
		if !exists {
			return ResolvedModel{}, fmt.Errorf("%w: model %q references unknown provider %q", ErrInvalidModel, key, mc.Provider)
		}
		return ResolvedModel{Key: key, Provider: prov, ModelID: mc.Model, BaseURL: cfg.Providers[mc.Provider].BaseURL}, nil
	}

	provName, modelID, hasSlash := strings.Cut(key, "/")
	if hasSlash && modelID != "" {
		prov, exists := providers[provName]
		if !exists {
			return ResolvedModel{}, fmt.Errorf("%w: unknown provider %q in model %q", ErrInvalidModel, provName, key)
		}
		return ResolvedModel{Key: key, Provider: prov, ModelID: modelID, BaseURL: cfg.Providers[provName].BaseURL}, nil
	}

	return ResolvedModel{}, fmt.Errorf("%w: unknown model %q", ErrInvalidModel, key)
}

func resolveContextWindow(cfg store.Config, key string) (int, bool) {
	if mc, ok := cfg.Models[key]; ok && mc.ContextWindow > 0 {
		return mc.ContextWindow, false
	}
	return store.DefaultContextWindow, true
}

func defaultModelKey(cfg store.Config, options []ModelOption) string {
	if dm := strings.TrimSpace(cfg.Agent.DefaultModel); dm != "" {
		return dm
	}
	if len(options) > 0 {
		return options[0].ID
	}
	return ""
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
