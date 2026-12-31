package runtime

import (
	"context"
	"fmt"

	"goru/internal/llm"
	"goru/internal/store"
)

func (r *Runtime) TestProvider(ctx context.Context, req ProviderTestRequest) (ProviderTestResult, error) {
	authMethod, err := requestAuthMethod(req.AuthMethod)
	if err != nil {
		return ProviderTestResult{}, err
	}
	if authMethod == store.ProviderAuthMethodOAuth {
		return r.testOAuthProvider(ctx, req)
	}
	pcfg := store.ProviderConfig{
		Type:                req.Type,
		BaseURL:             req.BaseURL,
		AuthMethod:          authMethod,
		AutoDiscover:        req.AutoDiscover,
		HeaderTimeoutSec:    req.HeaderTimeoutSec,
		ChunkIdleTimeoutSec: req.ChunkIdleTimeoutSec,
	}
	normalized, err := store.ValidateProvider(req.Name, pcfg)
	if err != nil {
		return ProviderTestResult{}, settingsErrorFromField(err)
	}

	action := "keep"
	if req.APIKey != nil {
		action = req.APIKey.action
	}
	var cfg store.Config
	if req.Name != "" {
		cfg, _ = r.config.CurrentWithGeneration()
	}
	existing, nameExists := cfg.Providers[req.Name]
	var rawKey string
	switch action {
	case "keep":
		if req.Name == "" {
			return ProviderTestResult{}, errSettingsValidation("name", "name is required to test the stored API key")
		}
		if !nameExists {
			return ProviderTestResult{}, errSettingsNotFound(fmt.Sprintf("provider %q not found", req.Name))
		}
		rawKey = existing.APIKey
	case "clear":
		if req.Name != "" && !nameExists {
			if err := store.ValidateName(req.Name, "name"); err != nil {
				return ProviderTestResult{}, settingsErrorFromField(err)
			}
		}
	case "set":
		if req.Name != "" && !nameExists {
			if err := store.ValidateName(req.Name, "name"); err != nil {
				return ProviderTestResult{}, settingsErrorFromField(err)
			}
		}
		normalizedKey, err := store.NormalizeAPIKeyValue(req.APIKey.value)
		if err != nil {
			return ProviderTestResult{}, settingsErrorFromField(err)
		}
		rawKey = normalizedKey
	default:
		return ProviderTestResult{}, errSettingsValidation("api_key", "api_key action must be keep, set, or clear")
	}

	resolvedKey := store.ResolveAPIKey(rawKey)
	normalized.APIKey = resolvedKey
	normalized.OAuth = nil
	p, err := r.baseFactory(req.Name, normalized)
	if err != nil {
		return ProviderTestResult{OK: false, Error: sanitizeProviderErrorWithKey(err, normalized.BaseURL, resolvedKey)}, nil
	}
	listCtx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
	models, err := p.ListModels(listCtx)
	cancel()
	if err != nil {
		return ProviderTestResult{OK: false, Error: sanitizeProviderErrorWithKey(err, normalized.BaseURL, resolvedKey)}, nil
	}
	return ProviderTestResult{OK: true, Models: discoveredModels(models)}, nil
}

func (r *Runtime) DiscoverProvider(ctx context.Context, name string) (ProviderTestResult, error) {
	cfg, gen := r.config.CurrentWithGeneration()
	if _, ok := cfg.Providers[name]; !ok {
		return ProviderTestResult{}, errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
	}
	providers, err := r.catalog.snapshot(cfg, gen)
	if err != nil {
		return ProviderTestResult{}, err
	}
	models, discoveryErr := r.catalog.discover(ctx, cfg, gen, providers, name, true)
	if discoveryErr != nil {
		return ProviderTestResult{OK: false, Error: discoveryErr.Error}, nil
	}
	return ProviderTestResult{OK: true, Models: discoveredModels(models)}, nil
}

func discoveredModels(models []llm.ModelInfo) []DiscoveredModel {
	out := make([]DiscoveredModel, 0, len(models))
	for _, model := range models {
		out = append(out, DiscoveredModel{
			ID:            model.ID,
			Name:          model.Name,
			ContextWindow: model.ContextWindow,
		})
	}
	return out
}

func sanitizeProviderErrorWithKey(err error, baseURL, key string) string {
	return sanitizeProviderErrorWithSecrets(err, baseURL, key)
}

func sanitizeProviderErrorWithSecrets(err error, baseURL string, secrets ...string) string {
	return redactSecretsText(sanitizeProviderError(err, baseURL), secrets...)
}
