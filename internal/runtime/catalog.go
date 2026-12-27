package runtime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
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

func OpenAIProviderFactory(name string, cfg store.ProviderConfig) provider {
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
	if err != nil || u.Scheme != "http" || IsLoopbackHost(u.Hostname()) {
		return
	}
	log.Printf("warning: provider %q sends its API key in cleartext to %s; use https or keep the endpoint on loopback", name, urlOrigin(u))
}

func publicBaseURL(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return ""
	}
	return urlOrigin(u)
}

func urlOrigin(u *url.URL) string {
	if u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func IsLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

type resolvedModel struct {
	Key      string
	Provider llm.Provider
	ModelID  string
}

type discoveredCacheEntry struct {
	models    []string
	fetchedAt time.Time
}

type modelCatalog struct {
	factory ProviderFactory
	now     func() time.Time

	mu         sync.Mutex
	gen        uint64
	providers  map[string]provider
	discovered map[string]discoveredCacheEntry
}

func newModelCatalog(factory ProviderFactory) *modelCatalog {
	return &modelCatalog{
		factory: factory,
		now:     time.Now,
	}
}

func (c *modelCatalog) snapshot(cfg store.Config, gen uint64) map[string]provider {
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

func (c *modelCatalog) cachedModels(gen uint64, provName string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return nil, false
	}
	entry, ok := c.discovered[provName]
	if !ok || c.now().Sub(entry.fetchedAt) >= modelDiscoverTTL {
		return nil, false
	}
	return entry.models, true
}

func (c *modelCatalog) storeModels(gen uint64, provName string, models []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	c.discovered[provName] = discoveredCacheEntry{models: models, fetchedAt: c.now()}
}

func (c *modelCatalog) discover(ctx context.Context, cfg store.Config, gen uint64, providers map[string]provider, provName string, forceRefresh bool) ([]string, *DiscoveryError) {
	if !forceRefresh {
		if models, ok := c.cachedModels(gen, provName); ok {
			return models, nil
		}
	}
	dctx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
	fetched, err := providers[provName].ListModels(dctx)
	cancel()
	if err != nil {
		message := sanitizeDiscoveryError(err, cfg.Providers[provName].BaseURL)
		log.Printf("warning: model auto-discovery failed for provider %q (%s): %s", provName, publicBaseURL(cfg.Providers[provName].BaseURL), message)
		return nil, &DiscoveryError{Provider: provName, Error: message}
	}
	c.storeModels(gen, provName, fetched)
	return fetched, nil
}

func sanitizeDiscoveryError(err error, baseURL string) string {
	text := err.Error()
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.URL != "" {
		if safe := publicBaseURL(urlErr.URL); safe != "" {
			text = strings.ReplaceAll(text, urlErr.URL, safe)
		}
	}
	if trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/"); trimmed != "" {
		if safe := publicBaseURL(trimmed); safe != "" && safe != trimmed {
			text = strings.ReplaceAll(text, trimmed, safe)
		}
	}
	return text
}

func (c *modelCatalog) listOptions(ctx context.Context, cfg store.Config, gen uint64, forceRefresh bool) ([]ModelOption, []DiscoveryError) {
	providers := c.snapshot(cfg, gen)

	options := make([]ModelOption, 0, len(cfg.Models))
	seen := make(map[string]struct{}, len(cfg.Models))
	for _, alias := range slices.Sorted(maps.Keys(cfg.Models)) {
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
	for _, provName := range slices.Sorted(maps.Keys(cfg.Providers)) {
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

func (c *modelCatalog) resolve(ctx context.Context, cfg store.Config, gen uint64, requestedKey string) (resolvedModel, error) {
	providers := c.snapshot(cfg, gen)

	key := strings.TrimSpace(requestedKey)
	if key == "" {
		options, _ := c.listOptions(ctx, cfg, gen, false)
		key = defaultModelKey(cfg, options)
	}
	if key == "" {
		return resolvedModel{}, fmt.Errorf("%w: no model configured or discovered; define models in config.json or start a provider with auto_discover enabled", ErrInvalidModel)
	}

	ref, err := store.ResolveModelRef(cfg, key)
	if err != nil {
		return resolvedModel{}, fmt.Errorf("%w: %w", ErrInvalidModel, err)
	}
	return resolvedModel{
		Key:      key,
		Provider: providers[ref.Provider],
		ModelID:  ref.Model,
	}, nil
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
