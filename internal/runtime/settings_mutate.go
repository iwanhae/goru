package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"goru/internal/store"
)

const settingsRunningMessage = "settings cannot be changed while a chat turn or compaction is running"

func errSettingsValidation(field, message string) *SettingsError {
	return &SettingsError{Code: SettingsCodeValidationFailed, Message: message, Field: field}
}

func errSettingsNotFound(message string) *SettingsError {
	return &SettingsError{Code: SettingsCodeNotFound, Message: message}
}

func errSettingsInUse(message string, usedBy []string) *SettingsError {
	return &SettingsError{Code: SettingsCodeInUse, Message: message, UsedBy: usedBy}
}

func (r *Runtime) mutateSettings(baseRevision uint64, mutate func(*store.Config) error) (SettingsSnapshot, error) {
	if baseRevision == 0 {
		return SettingsSnapshot{}, errSettingsValidation("base_revision", "base_revision must be a positive integer")
	}
	if r.AnyRunning() {
		return SettingsSnapshot{}, &SettingsError{Code: SettingsCodeInUse, Message: settingsRunningMessage}
	}
	cfg, revision, err := r.config.Update(baseRevision, mutate)
	if err != nil {
		var settingsErr *SettingsError
		if errors.As(err, &settingsErr) {
			return SettingsSnapshot{}, settingsErr
		}
		if errors.Is(err, store.ErrRevisionConflict) {
			return SettingsSnapshot{}, &SettingsError{Code: SettingsCodeRevisionConflict, Message: err.Error()}
		}
		return SettingsSnapshot{}, settingsErrorFromField(err)
	}
	return r.settingsSnapshot(cfg, revision), nil
}

func settingsErrorFromField(err error) error {
	var fieldErr *store.FieldError
	if errors.As(err, &fieldErr) {
		return errSettingsValidation(fieldErr.Field, fieldErr.Message)
	}
	return err
}

func applyAPIKeyWrite(existing string, write *SecretWrite, creating bool) (string, error) {
	if write == nil {
		if creating {
			return "", errSettingsValidation("api_key", "api_key must specify set or clear when creating a provider")
		}
		return existing, nil
	}
	switch write.action {
	case "keep":
		if creating {
			return "", errSettingsValidation("api_key", "api_key cannot keep a value when creating a provider")
		}
		return existing, nil
	case "clear":
		return "", nil
	case "set":
		return store.NormalizeAPIKeyValue(write.value)
	default:
		return "", errSettingsValidation("api_key", "api_key action must be keep, set, or clear")
	}
}

func providerConfigFromRequest(typ, baseURL, authMethod string, autoDiscover bool, headerTimeoutSec, chunkIdleTimeoutSec int) store.ProviderConfig {
	return store.ProviderConfig{
		Type:                typ,
		BaseURL:             baseURL,
		AuthMethod:          authMethod,
		AutoDiscover:        autoDiscover,
		HeaderTimeoutSec:    headerTimeoutSec,
		ChunkIdleTimeoutSec: chunkIdleTimeoutSec,
	}
}

func validateOAuthAPIKeyWrite(write *SecretWrite) error {
	if write == nil || write.action == "clear" {
		return nil
	}
	return errSettingsValidation("api_key", "api_key cannot be set when auth_method is oauth")
}

func (r *Runtime) CreateProvider(_ context.Context, req ProviderCreateRequest, baseRevision uint64) (SettingsSnapshot, error) {
	return r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		if err := store.ValidateName(req.Name, "name"); err != nil {
			return err
		}
		if _, exists := cfg.Providers[req.Name]; exists {
			return errSettingsValidation("name", fmt.Sprintf("provider %q already exists", req.Name))
		}
		pcfg := providerConfigFromRequest(req.Type, req.BaseURL, req.AuthMethod, req.AutoDiscover, req.HeaderTimeoutSec, req.ChunkIdleTimeoutSec)
		normalized, err := store.ValidateProvider(req.Name, pcfg)
		if err != nil {
			return err
		}
		if normalized.AuthMethod == store.ProviderAuthMethodOAuth {
			if err := validateOAuthAPIKeyWrite(req.APIKey); err != nil {
				return err
			}
			normalized.APIKey = ""
			normalized.OAuth = nil
		} else {
			apiKey, err := applyAPIKeyWrite("", req.APIKey, true)
			if err != nil {
				return err
			}
			normalized.APIKey = apiKey
			normalized.OAuth = nil
		}
		cfg.Providers[req.Name] = normalized
		return nil
	})
}

func (r *Runtime) UpdateProvider(_ context.Context, name string, req ProviderUpdateRequest, baseRevision uint64) (SettingsSnapshot, error) {
	var targetAuthMethod string
	snapshot, err := r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		existing, ok := cfg.Providers[name]
		if !ok {
			return errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
		}
		authMethod, err := store.NormalizeAuthMethod(req.AuthMethod, true)
		if err != nil {
			return err
		}
		targetAuthMethod = authMethod
		pcfg := providerConfigFromRequest(req.Type, req.BaseURL, authMethod, req.AutoDiscover, req.HeaderTimeoutSec, req.ChunkIdleTimeoutSec)
		if authMethod == store.ProviderAuthMethodOAuth && existing.AuthMethod == store.ProviderAuthMethodOAuth && existing.OAuth != nil {
			cred := *existing.OAuth
			pcfg.OAuth = &cred
		}
		normalized, err := store.ValidateProvider(name, pcfg)
		if err != nil {
			return err
		}
		if normalized.AuthMethod == store.ProviderAuthMethodOAuth {
			if err := validateOAuthAPIKeyWrite(req.APIKey); err != nil {
				return err
			}
			normalized.APIKey = ""
		} else {
			apiKey, err := applyAPIKeyWrite(existing.APIKey, req.APIKey, false)
			if err != nil {
				return err
			}
			normalized.APIKey = apiKey
			normalized.OAuth = nil
		}
		cfg.Providers[name] = normalized
		return nil
	})
	if err == nil && targetAuthMethod != store.ProviderAuthMethodOAuth {
		r.cancelProviderLogins(name)
	}
	return snapshot, err
}

func (r *Runtime) DeleteProvider(_ context.Context, name string, baseRevision uint64) (SettingsSnapshot, error) {
	snapshot, err := r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		if _, ok := cfg.Providers[name]; !ok {
			return errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
		}
		usedBy := providerReferencedBy(*cfg, name)
		if len(usedBy) > 0 {
			return errSettingsInUse(fmt.Sprintf("provider %q is used by %s", name, strings.Join(usedBy, ", ")), usedBy)
		}
		if len(cfg.Providers) == 1 {
			return errSettingsInUse("at least one provider must remain", nil)
		}
		delete(cfg.Providers, name)
		return nil
	})
	if err == nil {
		r.cancelProviderLogins(name)
	}
	return snapshot, err
}

func (r *Runtime) CreateModelAlias(_ context.Context, req ModelCreateRequest, baseRevision uint64) (SettingsSnapshot, error) {
	return r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		if _, exists := cfg.Models[req.Alias]; exists {
			return errSettingsValidation("alias", fmt.Sprintf("model alias %q already exists", req.Alias))
		}
		normalized, err := store.ValidateModelAlias(req.Alias, store.ModelConfig{
			Provider:      req.Provider,
			Model:         req.Model,
			Name:          req.Name,
			ContextWindow: req.ContextWindow,
		}, cfg.Providers)
		if err != nil {
			return err
		}
		if cfg.Models == nil {
			cfg.Models = map[string]store.ModelConfig{}
		}
		cfg.Models[req.Alias] = normalized
		return nil
	})
}

func (r *Runtime) UpdateModelAlias(_ context.Context, alias string, req ModelUpdateRequest, baseRevision uint64) (SettingsSnapshot, error) {
	return r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		if _, ok := cfg.Models[alias]; !ok {
			return errSettingsNotFound(fmt.Sprintf("model alias %q not found", alias))
		}
		normalized, err := store.ValidateModelAlias(alias, store.ModelConfig{
			Provider:      req.Provider,
			Model:         req.Model,
			Name:          req.Name,
			ContextWindow: req.ContextWindow,
		}, cfg.Providers)
		if err != nil {
			return err
		}
		cfg.Models[alias] = normalized
		return nil
	})
}

func (r *Runtime) DeleteModelAlias(_ context.Context, alias string, baseRevision uint64) (SettingsSnapshot, error) {
	return r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		if _, ok := cfg.Models[alias]; !ok {
			return errSettingsNotFound(fmt.Sprintf("model alias %q not found", alias))
		}
		refs := aliasReferencedBy(*cfg, alias)
		if len(refs) > 0 {
			return errSettingsInUse(fmt.Sprintf("model alias %q is used by %s", alias, strings.Join(refs, ", ")), refs)
		}
		delete(cfg.Models, alias)
		return nil
	})
}

func (r *Runtime) UpdateModelContextWindow(_ context.Context, req ModelContextUpdateRequest, baseRevision uint64) (SettingsSnapshot, error) {
	return r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		key := strings.TrimSpace(req.Model)
		if key == "" {
			return errSettingsValidation("model", "model is required")
		}
		ref, err := store.ResolveModelRef(*cfg, key)
		if err != nil {
			return errSettingsValidation("model", fmt.Sprintf("model %q is not resolvable: %v", key, err))
		}
		if mc, ok := cfg.Models[key]; ok {
			mc.ContextWindow = req.ContextWindow
			cfg.Models[key] = mc
		} else {
			cfg.Models[key] = store.ModelConfig{
				Provider:      ref.Provider,
				Model:         ref.Model,
				ContextWindow: req.ContextWindow,
			}
		}
		return nil
	})
}

func (r *Runtime) UpdateAgentSettings(_ context.Context, req AgentUpdateRequest, baseRevision uint64) (SettingsSnapshot, error) {
	return r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		subagents := cfg.Agent.Subagents
		subagents.MaxDepth = req.Subagents.MaxDepth
		cfg.Agent = store.AgentConfig{
			DefaultModel:       req.DefaultModel,
			MaxSteps:           req.MaxSteps,
			SystemPrompt:       req.SystemPrompt,
			AppendSystemPrompt: req.AppendSystemPrompt,
			Compaction: store.CompactionConfig{
				Enabled:          req.Compaction.Enabled,
				ReserveTokens:    req.Compaction.ReserveTokens,
				KeepRecentTokens: req.Compaction.KeepRecentTokens,
				Model:            req.Compaction.Model,
			},
			Subagents: subagents,
		}
		return nil
	})
}

func (r *Runtime) UpdateToolsSettings(_ context.Context, req ToolsUpdateRequest, baseRevision uint64) (SettingsSnapshot, error) {
	return r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		cfg.Tools.Shell = store.ShellToolConfig{
			DefaultTimeoutSec:  req.Shell.DefaultTimeoutSec,
			MaxTimeoutSec:      req.Shell.MaxTimeoutSec,
			SpillRetentionDays: req.Shell.SpillRetentionDays,
		}
		return nil
	})
}

func (r *Runtime) UpdateServerSettings(_ context.Context, req ServerUpdateRequest, baseRevision uint64) (SettingsSnapshot, error) {
	return r.mutateSettings(baseRevision, func(cfg *store.Config) error {
		cfg.Server.Addr = req.Addr
		return nil
	})
}
