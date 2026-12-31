package runtime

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

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/version"
)

const (
	modelDiscoverTimeout = 3 * time.Second
	modelDiscoverTTL     = 30 * time.Second
)

type provider interface {
	llm.Provider
	llm.ModelLister
}

type ProviderFactory func(name string, cfg store.ProviderConfig) (provider, error)

func DefaultProviderFactory(name string, cfg store.ProviderConfig) (provider, error) {
	authMethod := effectiveAuthMethod(cfg.AuthMethod)
	var apiKey, orgID string
	if authMethod == store.ProviderAuthMethodOAuth {
		if cfg.Type != store.ProviderTypeOpenCodeGo {
			if cfg.Type != store.ProviderTypeOpenAI {
				return nil, fmt.Errorf("provider %q has unsupported type %q", name, cfg.Type)
			}
			return nil, fmt.Errorf("provider %q: oauth authentication is only supported for %q providers", name, store.ProviderTypeOpenCodeGo)
		}
		if cfg.OAuth == nil || strings.TrimSpace(cfg.OAuth.AccessToken) == "" {
			return nil, fmt.Errorf("provider %q: OpenCode account is not signed in", name)
		}
		apiKey = cfg.OAuth.AccessToken
		orgID = cfg.OAuth.OrgID
	} else {
		apiKey = store.ResolveAPIKey(cfg.APIKey)
	}
	warnInsecureProvider(name, cfg.BaseURL, apiKey)
	headerTimeout := time.Duration(cfg.HeaderTimeoutSec) * time.Second
	chunkIdleTimeout := time.Duration(cfg.ChunkIdleTimeoutSec) * time.Second
	switch cfg.Type {
	case store.ProviderTypeOpenAI:
		return llm.NewOpenAIProvider(llm.OpenAIConfig{
			BaseURL:          cfg.BaseURL,
			APIKey:           apiKey,
			HeaderTimeout:    headerTimeout,
			ChunkIdleTimeout: chunkIdleTimeout,
		}), nil
	case store.ProviderTypeOpenCodeGo:
		p, err := llm.NewOpenCodeGoProvider(llm.OpenCodeGoConfig{
			BaseURL:          cfg.BaseURL,
			APIKey:           apiKey,
			OrgID:            orgID,
			UserAgent:        version.UserAgent(),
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

type discoveredCacheEntry struct {
	models    []llm.ModelInfo
	fetchedAt time.Time
}

type knownModelsEntry struct {
	cfgFingerprint string
	models         []llm.ModelInfo
}

func providerConfigFingerprint(cfg store.ProviderConfig) string {
	accessToken, refreshToken, orgID, orgName, expiresAt := "", "", "", "", ""
	if cfg.OAuth != nil {
		accessToken = cfg.OAuth.AccessToken
		refreshToken = cfg.OAuth.RefreshToken
		orgID = cfg.OAuth.OrgID
		orgName = cfg.OAuth.OrgName
		expiresAt = cfg.OAuth.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	raw := strings.Join([]string{
		cfg.Type,
		cfg.BaseURL,
		effectiveAuthMethod(cfg.AuthMethod),
		cfg.APIKey,
		accessToken,
		refreshToken,
		orgID,
		orgName,
		expiresAt,
		strconv.FormatBool(cfg.AutoDiscover),
		strconv.Itoa(cfg.HeaderTimeoutSec),
		strconv.Itoa(cfg.ChunkIdleTimeoutSec),
	}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func providerMetadataFingerprint(cfg store.ProviderConfig) string {
	orgID := ""
	if cfg.OAuth != nil {
		orgID = strings.TrimSpace(cfg.OAuth.OrgID)
	}
	raw := strings.Join([]string{
		strings.TrimSpace(cfg.Type),
		strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		effectiveAuthMethod(cfg.AuthMethod),
		orgID,
	}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

type modelCatalog struct {
	factory ProviderFactory
	now     func() time.Time

	mu         sync.Mutex
	gen        uint64
	providers  map[string]provider
	discovered map[string]discoveredCacheEntry
	known      map[string]knownModelsEntry
}

func newModelCatalog(factory ProviderFactory) *modelCatalog {
	return &modelCatalog{
		factory:    factory,
		now:        time.Now,
		discovered: make(map[string]discoveredCacheEntry),
		known:      make(map[string]knownModelsEntry),
	}
}

func (c *modelCatalog) snapshot(cfg store.Config, gen uint64) (map[string]provider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.providers != nil && c.gen == gen {
		return c.providers, nil
	}
	providers := make(map[string]provider, len(cfg.Providers))
	for name, pcfg := range cfg.Providers {
		p, err := c.factory(name, pcfg)
		if err != nil {
			return nil, fmt.Errorf("create provider %q: %w", name, err)
		}
		providers[name] = p
	}
	for name, entry := range c.known {
		pcfg, ok := cfg.Providers[name]
		if !ok || providerMetadataFingerprint(pcfg) != entry.cfgFingerprint {
			delete(c.known, name)
		}
	}
	c.providers = providers
	c.discovered = make(map[string]discoveredCacheEntry)
	c.gen = gen
	return providers, nil
}

func (c *modelCatalog) cachedModels(gen uint64, provName string) ([]llm.ModelInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return nil, false
	}
	entry, ok := c.discovered[provName]
	if !ok || c.now().Sub(entry.fetchedAt) >= modelDiscoverTTL {
		return nil, false
	}
	return slices.Clone(entry.models), true
}

func (c *modelCatalog) storeModels(gen uint64, provName string, cfg store.ProviderConfig, models []llm.ModelInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	copied := slices.Clone(models)
	c.discovered[provName] = discoveredCacheEntry{models: copied, fetchedAt: c.now()}
	c.known[provName] = knownModelsEntry{cfgFingerprint: providerMetadataFingerprint(cfg), models: copied}
}

func (c *modelCatalog) discover(ctx context.Context, cfg store.Config, gen uint64, providers map[string]provider, provName string, forceRefresh bool) ([]llm.ModelInfo, *DiscoveryError) {
	if !forceRefresh {
		if models, ok := c.cachedModels(gen, provName); ok {
			return models, nil
		}
	}
	pcfg := cfg.Providers[provName]
	dctx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
	fetched, err := providers[provName].ListModels(dctx)
	cancel()
	if err != nil {
		message := sanitizeProviderError(err, pcfg.BaseURL)
		message = redactSecretsText(message, providerSecrets(pcfg)...)
		log.Printf("warning: model auto-discovery failed for provider %q (%s): %s", provName, publicBaseURL(pcfg.BaseURL), message)
		return nil, &DiscoveryError{Provider: provName, Error: message}
	}
	c.storeModels(gen, provName, pcfg, fetched)
	return fetched, nil
}

type redactedProviderError struct {
	msg string
	err error
}

func (e *redactedProviderError) Error() string {
	return e.msg
}

func (e *redactedProviderError) Unwrap() error {
	return e.err
}

func redactRunKeys(cfg store.Config, modelKey string) []string {
	keys := make([]string, 0, 6)
	addKey := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		resolved, resolveErr := store.ResolveModelRef(cfg, ref)
		if resolveErr != nil {
			return
		}
		pcfg, ok := cfg.Providers[resolved.Provider]
		if !ok {
			return
		}
		keys = append(keys, providerSecrets(pcfg)...)
	}
	addKey(modelKey)
	addKey(cfg.Agent.Compaction.Model)
	slices.Sort(keys)
	return slices.Compact(keys)
}

func redactRunText(cfg store.Config, modelKey, text string) string {
	if text == "" {
		return text
	}
	for _, key := range redactRunKeys(cfg, modelKey) {
		text = strings.ReplaceAll(text, key, "***")
	}
	return text
}

func (r *Runtime) runRedactionKeys(cfg store.Config, modelKey string) []string {
	keys := redactRunKeys(cfg, modelKey)
	if r != nil && r.config != nil {
		latest, _ := r.config.CurrentWithGeneration()
		keys = append(keys, redactRunKeys(latest, modelKey)...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (r *Runtime) redactRunText(cfg store.Config, modelKey, text string) string {
	if text == "" {
		return text
	}
	for _, key := range r.runRedactionKeys(cfg, modelKey) {
		text = strings.ReplaceAll(text, key, "***")
	}
	return text
}

func (r *Runtime) redactRunError(cfg store.Config, modelKey string, err error) error {
	if err == nil {
		return nil
	}
	text := r.redactRunText(cfg, modelKey, err.Error())
	if text == err.Error() {
		return err
	}
	return &redactedProviderError{msg: text, err: err}
}

func redactRunError(cfg store.Config, modelKey string, err error) error {
	if err == nil {
		return nil
	}
	text := redactRunText(cfg, modelKey, err.Error())
	if text == err.Error() {
		return err
	}
	return &redactedProviderError{msg: text, err: err}
}

func sanitizeProviderError(err error, baseURL string) string {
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

func (c *modelCatalog) listOptions(ctx context.Context, cfg store.Config, gen uint64, forceRefresh bool) ([]ModelOption, []DiscoveryError, error) {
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
			ctxWindow := store.DefaultContextWindow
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

func (c *modelCatalog) resolve(ctx context.Context, cfg store.Config, gen uint64, requestedKey string) (resolvedModel, error) {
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

func (c *modelCatalog) contextWindow(cfg store.Config, key string) (int, bool) {
	if _, exists := cfg.Models[key]; !exists {
		key = strings.TrimSpace(key)
	}
	if mc, ok := cfg.Models[key]; ok && mc.ContextWindow > 0 {
		return mc.ContextWindow, false
	}
	if ref, err := store.ResolveModelRef(cfg, key); err == nil {
		if window, ok := c.knownContextWindow(cfg, ref); ok {
			return window, false
		}
	}
	return store.DefaultContextWindow, true
}

func (c *modelCatalog) knownContextWindow(cfg store.Config, ref store.ModelRef) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.known[ref.Provider]
	if !ok {
		return 0, false
	}
	pcfg, exists := cfg.Providers[ref.Provider]
	if !exists || entry.cfgFingerprint != providerMetadataFingerprint(pcfg) {
		return 0, false
	}
	for _, model := range entry.models {
		if model.ID == ref.Model && model.ContextWindow > 0 {
			return model.ContextWindow, true
		}
	}
	return 0, false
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
