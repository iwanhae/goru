package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"goru/apps/coding/config"
	"goru/core/llm"
	"goru/providers/opencode"
)

const (
	modelDiscoverTimeout = 3 * time.Second
	modelDiscoverTTL     = 30 * time.Second
)

type ProviderFactory func(name string, cfg config.ProviderConfig) (llm.Provider, error)

func DefaultProviderFactory(name string, cfg config.ProviderConfig) (llm.Provider, error) {
	var apiKey, orgID string
	if cfg.AuthMethod == config.ProviderAuthMethodOAuth {
		if cfg.Type != config.ProviderTypeOpenCodeGo {
			if cfg.Type != config.ProviderTypeOpenAI {
				return nil, fmt.Errorf("provider %q has unsupported type %q", name, cfg.Type)
			}
			return nil, fmt.Errorf("provider %q: oauth authentication is only supported for %q providers", name, config.ProviderTypeOpenCodeGo)
		}
		if cfg.OAuth == nil || strings.TrimSpace(cfg.OAuth.AccessToken) == "" {
			return nil, fmt.Errorf("provider %q: OpenCode account is not signed in", name)
		}
		apiKey = cfg.OAuth.AccessToken
		orgID = cfg.OAuth.OrgID
	} else {
		apiKey = config.ResolveAPIKey(cfg.APIKey)
	}
	warnInsecureProvider(name, cfg.BaseURL, apiKey)
	headerTimeout := time.Duration(cfg.HeaderTimeoutSec) * time.Second
	chunkIdleTimeout := time.Duration(cfg.ChunkIdleTimeoutSec) * time.Second
	switch cfg.Type {
	case config.ProviderTypeOpenAI:
		return llm.NewOpenAIProvider(llm.OpenAIConfig{
			BaseURL:          cfg.BaseURL,
			APIKey:           apiKey,
			HeaderTimeout:    headerTimeout,
			ChunkIdleTimeout: chunkIdleTimeout,
		}), nil
	case config.ProviderTypeOpenCodeGo:
		p, err := opencode.NewProvider(opencode.Config{
			BaseURL:          cfg.BaseURL,
			APIKey:           apiKey,
			OrgID:            orgID,
			UserAgent:        UserAgent,
			HeaderTimeout:    headerTimeout,
			ChunkIdleTimeout: chunkIdleTimeout,
		})
		if err != nil {
			return nil, fmt.Errorf("provider %q: %w", name, err)
		}
		return p, nil
	default:
		return nil, fmt.Errorf("provider %q has unsupported type %q", name, cfg.Type)
	}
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

type modelCacheEntry struct {
	cfgFingerprint string
	models         []llm.ModelInfo
	contextWindows map[string]int
	fetchedAt      time.Time
	stale          bool
}

type providerFingerprintMode int

const (
	providerFingerprintMetadata providerFingerprintMode = iota
	providerFingerprintConfig
)

func providerFingerprint(cfg config.ProviderConfig, mode providerFingerprintMode) string {
	var fields []string
	switch mode {
	case providerFingerprintMetadata:
		orgID := ""
		if cfg.OAuth != nil {
			orgID = strings.TrimSpace(cfg.OAuth.OrgID)
		}
		fields = []string{
			strings.TrimSpace(cfg.Type),
			strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
			cfg.AuthMethod,
			orgID,
		}
	case providerFingerprintConfig:
		accessToken, refreshToken, orgID, orgName, expiresAt := "", "", "", "", ""
		if cfg.OAuth != nil {
			accessToken = cfg.OAuth.AccessToken
			refreshToken = cfg.OAuth.RefreshToken
			orgID = cfg.OAuth.OrgID
			orgName = cfg.OAuth.OrgName
			expiresAt = cfg.OAuth.ExpiresAt.UTC().Format(time.RFC3339Nano)
		}
		fields = []string{
			cfg.Type,
			cfg.BaseURL,
			cfg.AuthMethod,
			cfg.APIKey,
			accessToken,
			refreshToken,
			orgID,
			orgName,
			expiresAt,
			strconv.FormatBool(cfg.AutoDiscover),
			strconv.Itoa(cfg.HeaderTimeoutSec),
			strconv.Itoa(cfg.ChunkIdleTimeoutSec),
		}
	default:
		panic(fmt.Sprintf("runtime: unknown provider fingerprint mode %d", mode))
	}
	raw := strings.Join(fields, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

type modelCatalog struct {
	factory ProviderFactory
	now     func() time.Time

	mu        sync.Mutex
	gen       uint64
	providers map[string]llm.Provider
	models    map[string]modelCacheEntry
}

func newModelCatalog(factory ProviderFactory) *modelCatalog {
	return &modelCatalog{
		factory: factory,
		now:     time.Now,
		models:  make(map[string]modelCacheEntry),
	}
}

func (c *modelCatalog) snapshot(cfg config.Config, gen uint64) (map[string]llm.Provider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.providers != nil && c.gen == gen {
		return c.providers, nil
	}
	providers := make(map[string]llm.Provider, len(cfg.Providers))
	for name, pcfg := range cfg.Providers {
		p, err := c.factory(name, pcfg)
		if err != nil {
			return nil, fmt.Errorf("create provider %q: %w", name, err)
		}
		providers[name] = p
	}
	for name, entry := range c.models {
		pcfg, ok := cfg.Providers[name]
		if !ok || providerFingerprint(pcfg, providerFingerprintMetadata) != entry.cfgFingerprint {
			delete(c.models, name)
			continue
		}
		entry.stale = true
		c.models[name] = entry
	}
	c.providers = providers
	c.gen = gen
	return providers, nil
}

func (c *modelCatalog) cachedModels(gen uint64, provName string) ([]llm.ModelInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return nil, false
	}
	entry, ok := c.models[provName]
	if !ok || entry.stale || c.now().Sub(entry.fetchedAt) >= modelDiscoverTTL {
		return nil, false
	}
	return slices.Clone(entry.models), true
}

func (c *modelCatalog) storeModels(gen uint64, provName string, cfg config.ProviderConfig, models []llm.ModelInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	windows := make(map[string]int, len(models))
	for _, m := range models {
		if m.ContextWindow > 0 {
			windows[m.ID] = m.ContextWindow
		}
	}
	c.models[provName] = modelCacheEntry{
		cfgFingerprint: providerFingerprint(cfg, providerFingerprintMetadata),
		models:         slices.Clone(models),
		contextWindows: windows,
		fetchedAt:      c.now(),
		stale:          false,
	}
}

func (c *modelCatalog) discover(ctx context.Context, cfg config.Config, gen uint64, providers map[string]llm.Provider, provName string, forceRefresh bool) ([]llm.ModelInfo, *DiscoveryError) {
	if !forceRefresh {
		if models, ok := c.cachedModels(gen, provName); ok {
			return models, nil
		}
	}
	pcfg := cfg.Providers[provName]
	lister, ok := providers[provName].(llm.ModelLister)
	if !ok {
		return nil, &DiscoveryError{Provider: provName, Error: fmt.Sprintf("provider %q does not support model listing", provName)}
	}
	dctx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
	fetched, err := lister.ListModels(dctx)
	cancel()
	if err != nil {
		message := sanitizeProviderError(err, pcfg.BaseURL, providerSecrets(pcfg)...)
		log.Printf("warning: model auto-discovery failed for provider %q (%s): %s", provName, publicBaseURL(pcfg.BaseURL), message)
		return nil, &DiscoveryError{Provider: provName, Error: message}
	}
	c.storeModels(gen, provName, pcfg, fetched)
	return fetched, nil
}

func redactRunKeys(cfg config.Config) []string {
	keys := make([]string, 0, len(cfg.Providers)*3)
	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		for _, secret := range providerSecrets(cfg.Providers[name]) {
			if secret != "" {
				keys = append(keys, secret)
			}
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (r *Workspace) runRedactionKeys(cfg config.Config) []string {
	keys := redactRunKeys(cfg)
	if r != nil && r.config != nil {
		latest, _ := r.config.CurrentWithGeneration()
		keys = append(keys, redactRunKeys(latest)...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (r *Workspace) redactRunText(cfg config.Config, text string) string {
	return llm.RedactSecrets(text, r.runRedactionKeys(cfg)...)
}

func (r *Workspace) redactRunError(cfg config.Config, err error) error {
	return llm.RedactError(err, r.runRedactionKeys(cfg)...)
}

func sanitizeProviderError(err error, baseURL string, secrets ...string) string {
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
	return llm.RedactSecrets(text, secrets...)
}

func (c *modelCatalog) listOptions(ctx context.Context, cfg config.Config, gen uint64, forceRefresh bool) ([]ModelOption, []DiscoveryError, error) {
	providers, err := c.snapshot(cfg, gen)
	if err != nil {
		return nil, nil, err
	}

	seen := make(map[string]struct{}, len(cfg.Models))
	for alias := range cfg.Models {
		seen[alias] = struct{}{}
	}

	var discoveryErrors []DiscoveryError
	var discoveredOptions []ModelOption
	for _, provName := range slices.Sorted(maps.Keys(cfg.Providers)) {
		if !cfg.Providers[provName].AutoDiscover {
			continue
		}
		models, discoveryErr := c.discover(ctx, cfg, gen, providers, provName, forceRefresh)
		if discoveryErr != nil {
			discoveryErrors = append(discoveryErrors, *discoveryErr)
			continue
		}
		for _, model := range models {
			key := provName + "/" + model.ID
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			displayName := model.ID
			if model.Name != "" {
				displayName = model.Name
			}
			ctxWindow := config.DefaultContextWindow
			isDefault := true
			if model.ContextWindow > 0 {
				ctxWindow = model.ContextWindow
				isDefault = false
			}
			discoveredOptions = append(discoveredOptions, ModelOption{
				ID:                   key,
				Name:                 displayName + " (" + provName + ")",
				Provider:             provName,
				Model:                model.ID,
				ContextWindow:        ctxWindow,
				ContextWindowDefault: isDefault,
				Discovered:           true,
			})
		}
	}

	options := make([]ModelOption, 0, len(cfg.Models)+len(discoveredOptions))
	for _, alias := range slices.Sorted(maps.Keys(cfg.Models)) {
		mc := cfg.Models[alias]
		display := strings.TrimSpace(mc.Name)
		if display == "" {
			display = alias
		}
		ctxWindow, isDefault := c.contextWindow(cfg, alias)
		options = append(options, ModelOption{
			ID:                   alias,
			Name:                 display,
			Provider:             mc.Provider,
			Model:                mc.Model,
			ContextWindow:        ctxWindow,
			ContextWindowDefault: isDefault,
		})
	}
	options = append(options, discoveredOptions...)
	return options, discoveryErrors, nil
}

func (c *modelCatalog) resolve(ctx context.Context, cfg config.Config, gen uint64, requestedKey string) (resolvedModel, error) {
	providers, err := c.snapshot(cfg, gen)
	if err != nil {
		return resolvedModel{}, err
	}

	key := strings.TrimSpace(requestedKey)
	if key == "" {
		options, _, listErr := c.listOptions(ctx, cfg, gen, false)
		if listErr != nil {
			return resolvedModel{}, listErr
		}
		key = defaultModelKey(cfg, options)
	}
	if key == "" {
		return resolvedModel{}, fmt.Errorf("%w: no model configured or discovered; define models in config.json or start a provider with auto_discover enabled", ErrInvalidModel)
	}

	ref, err := config.ResolveModelRef(cfg, key)
	if err != nil {
		return resolvedModel{}, fmt.Errorf("%w: %w", ErrInvalidModel, err)
	}
	return resolvedModel{
		Key:      key,
		Provider: providers[ref.Provider],
		ModelID:  ref.Model,
	}, nil
}

func (c *modelCatalog) contextWindow(cfg config.Config, key string) (int, bool) {
	key = strings.TrimSpace(key)
	if mc, ok := cfg.Models[key]; ok && mc.ContextWindow > 0 {
		return mc.ContextWindow, false
	}
	if ref, err := config.ResolveModelRef(cfg, key); err == nil {
		if window, ok := c.knownContextWindow(cfg, ref); ok {
			return window, false
		}
	}
	return config.DefaultContextWindow, true
}

func (c *modelCatalog) knownContextWindow(cfg config.Config, ref config.ModelRef) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.models[ref.Provider]
	if !ok {
		return 0, false
	}
	if _, exists := cfg.Providers[ref.Provider]; !exists {
		return 0, false
	}
	cw, found := entry.contextWindows[ref.Model]
	return cw, found && cw > 0
}

func defaultModelKey(cfg config.Config, options []ModelOption) string {
	if dm := strings.TrimSpace(cfg.Agent.DefaultModel); dm != "" {
		return dm
	}
	if len(options) > 0 {
		return options[0].ID
	}
	return ""
}
