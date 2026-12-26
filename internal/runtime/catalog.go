package runtime

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/url"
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

type provider interface {
	llm.Provider
	llm.ModelLister
}

type ProviderFactory func(name string, cfg store.ProviderConfig) provider

func openAIProviderFactory(name string, cfg store.ProviderConfig) provider {
	apiKey := store.ResolveAPIKey(cfg.APIKey)
	warnInsecureProvider(name, cfg.BaseURL, apiKey)
	return llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:          cfg.BaseURL,
		APIKey:           apiKey,
		HeaderTimeout:    time.Duration(cfg.HeaderTimeoutSec) * time.Second,
		ChunkIdleTimeout: time.Duration(cfg.ChunkIdleTimeoutSec) * time.Second,
	})
}

func warnInsecureProvider(name, baseURL, apiKey string) {
	if apiKey == "" {
		return
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme != "http" || isLoopbackHost(u.Hostname()) {
		return
	}
	log.Printf("warning: provider %q sends its API key in cleartext to %s; use https or keep the endpoint on loopback", name, u.Host)
}

func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func publicBaseURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

type resolvedModel struct {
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
	providers  map[string]provider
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

func (c *ModelCatalog) snapshot(cfg store.Config, gen uint64) map[string]provider {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.providers != nil && c.gen == gen {
		return c.providers
	}
	providers := make(map[string]provider, len(cfg.Providers))
	for name, pcfg := range cfg.Providers {
		providers[name] = c.factory(name, pcfg)
	}
	c.providers = providers
	c.discovered = make(map[string]discoveredCacheEntry)
	c.gen = gen
	return providers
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

func (c *ModelCatalog) discover(ctx context.Context, cfg store.Config, gen uint64, providers map[string]provider, provName string, forceRefresh bool) ([]string, *DiscoveryError) {
	if !forceRefresh {
		if models, ok := c.cachedModels(provName); ok {
			return models, nil
		}
	}
	dctx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
	fetched, err := providers[provName].ListModels(dctx)
	cancel()
	if err != nil {
		log.Printf("warning: model auto-discovery failed for provider %q (%s): %v", provName, cfg.Providers[provName].BaseURL, err)
		return nil, &DiscoveryError{Provider: provName, Error: err.Error()}
	}
	c.storeModels(gen, provName, fetched)
	return fetched, nil
}

func (c *ModelCatalog) ListOptions(ctx context.Context, cfg store.Config, gen uint64, forceRefresh bool) ([]ModelOption, []DiscoveryError) {
	providers := c.snapshot(cfg, gen)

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

	var discoveryErrors []DiscoveryError
	for _, provName := range sortedKeys(cfg.Providers) {
		if !cfg.Providers[provName].AutoDiscover {
			continue
		}
		ids, discoveryErr := c.discover(ctx, cfg, gen, providers, provName, forceRefresh)
		if discoveryErr != nil {
			discoveryErrors = append(discoveryErrors, *discoveryErr)
			continue
		}
		for _, modelID := range ids {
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
	return options, discoveryErrors
}

func (c *ModelCatalog) Resolve(ctx context.Context, cfg store.Config, gen uint64, requestedKey string) (resolvedModel, error) {
	providers := c.snapshot(cfg, gen)

	key := strings.TrimSpace(requestedKey)
	if key == "" {
		options, _ := c.ListOptions(ctx, cfg, gen, false)
		key = defaultModelKey(cfg, options)
	}
	if key == "" {
		return resolvedModel{}, fmt.Errorf("%w: no model configured or discovered; define models in config.json or start a provider with auto_discover enabled", ErrInvalidModel)
	}

	if mc, ok := cfg.Models[key]; ok {
		prov, exists := providers[mc.Provider]
		if !exists {
			return resolvedModel{}, fmt.Errorf("%w: model %q references unknown provider %q", ErrInvalidModel, key, mc.Provider)
		}
		return resolvedModel{
			Key:      key,
			Provider: prov,
			ModelID:  mc.Model,
			BaseURL:  publicBaseURL(cfg.Providers[mc.Provider].BaseURL),
		}, nil
	}

	provName, modelID, hasSlash := strings.Cut(key, "/")
	if hasSlash && modelID != "" {
		prov, exists := providers[provName]
		if !exists {
			return resolvedModel{}, fmt.Errorf("%w: unknown provider %q in model %q", ErrInvalidModel, provName, key)
		}
		return resolvedModel{
			Key:      key,
			Provider: prov,
			ModelID:  modelID,
			BaseURL:  publicBaseURL(cfg.Providers[provName].BaseURL),
		}, nil
	}

	return resolvedModel{}, fmt.Errorf("%w: unknown model %q", ErrInvalidModel, key)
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
