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

func requireBaseRevision(revision *uint64) error {
	if revision == nil {
		return errSettingsValidation("base_revision", "base_revision is required")
	}
	return nil
}

func (r *Runtime) mutateSettingsRequest(revision *uint64, mutate func(*store.Config) error) (SettingsSnapshot, error) {
	if err := requireBaseRevision(revision); err != nil {
		return SettingsSnapshot{}, err
	}
	if r.AnyRunning() {
		return SettingsSnapshot{}, &SettingsError{Code: SettingsCodeInUse, Message: settingsRunningMessage}
	}
	return r.applySettingsMutation(*revision, mutate)
}

func (r *Runtime) mutateSettingsRevision(baseRevision uint64, mutate func(*store.Config) error) (SettingsSnapshot, error) {
	if r.AnyRunning() {
		return SettingsSnapshot{}, &SettingsError{Code: SettingsCodeInUse, Message: settingsRunningMessage}
	}
	return r.applySettingsMutation(baseRevision, mutate)
}

func (r *Runtime) applySettingsMutation(baseRevision uint64, mutate func(*store.Config) error) (SettingsSnapshot, error) {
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

func effectiveAuthMethod(raw string) string {
	if strings.TrimSpace(raw) == store.ProviderAuthMethodOAuth {
		return store.ProviderAuthMethodOAuth
	}
	return store.ProviderAuthMethodAPIKey
}

func requestAuthMethod(raw string) (string, error) {
	method := strings.TrimSpace(raw)
	if method == "" {
		return store.ProviderAuthMethodAPIKey, nil
	}
	if method != store.ProviderAuthMethodAPIKey && method != store.ProviderAuthMethodOAuth {
		return "", errSettingsValidation("auth_method", fmt.Sprintf("auth_method must be %q or %q", store.ProviderAuthMethodAPIKey, store.ProviderAuthMethodOAuth))
	}
	return method, nil
}

func requestUpdateAuthMethod(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errSettingsValidation("auth_method", "auth_method is required")
	}
	return requestAuthMethod(raw)
}

func validateOAuthAPIKeyWrite(write *SecretWrite) error {
	if write == nil || write.action == "clear" {
		return nil
	}
	return errSettingsValidation("api_key", "api_key cannot be set when auth_method is oauth")
}

func (r *Runtime) CreateProvider(_ context.Context, req ProviderCreateRequest) (SettingsSnapshot, error) {
	return r.mutateSettingsRequest(req.BaseRevision, func(cfg *store.Config) error {
		if err := store.ValidateName(req.Name, "name"); err != nil {
			return err
		}
		if _, exists := cfg.Providers[req.Name]; exists {
			return errSettingsValidation("name", fmt.Sprintf("provider %q already exists", req.Name))
		}
		authMethod, err := requestAuthMethod(req.AuthMethod)
		if err != nil {
			return err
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
			return err
		}
		if authMethod == store.ProviderAuthMethodOAuth {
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

func (r *Runtime) UpdateProvider(_ context.Context, name string, req ProviderUpdateRequest) (SettingsSnapshot, error) {
	snapshot, err := r.mutateSettingsRequest(req.BaseRevision, func(cfg *store.Config) error {
		existing, ok := cfg.Providers[name]
		if !ok {
			return errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
		}
		authMethod, err := requestUpdateAuthMethod(req.AuthMethod)
		if err != nil {
			return err
		}
		pcfg := store.ProviderConfig{
			Type:                req.Type,
			BaseURL:             req.BaseURL,
			AuthMethod:          authMethod,
			AutoDiscover:        req.AutoDiscover,
			HeaderTimeoutSec:    req.HeaderTimeoutSec,
			ChunkIdleTimeoutSec: req.ChunkIdleTimeoutSec,
		}
		if authMethod == store.ProviderAuthMethodOAuth && effectiveAuthMethod(existing.AuthMethod) == store.ProviderAuthMethodOAuth && existing.OAuth != nil {
			cred := *existing.OAuth
			pcfg.OAuth = &cred
		}
		normalized, err := store.ValidateProvider(name, pcfg)
		if err != nil {
			return err
		}
		if authMethod == store.ProviderAuthMethodOAuth {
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
	if err == nil && effectiveAuthMethod(req.AuthMethod) != store.ProviderAuthMethodOAuth {
		r.cancelProviderLogins(name)
	}
	return snapshot, err
}

func (r *Runtime) DeleteProvider(_ context.Context, name string, baseRevision uint64) (SettingsSnapshot, error) {
	snapshot, err := r.mutateSettingsRevision(baseRevision, func(cfg *store.Config) error {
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

func (r *Runtime) CreateModelAlias(_ context.Context, req ModelCreateRequest) (SettingsSnapshot, error) {
	return r.mutateSettingsRequest(req.BaseRevision, func(cfg *store.Config) error {
		if err := store.ValidateName(req.Alias, "alias"); err != nil {
			return err
		}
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

func (r *Runtime) UpdateModelAlias(_ context.Context, alias string, req ModelUpdateRequest) (SettingsSnapshot, error) {
	return r.mutateSettingsRequest(req.BaseRevision, func(cfg *store.Config) error {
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
	return r.mutateSettingsRevision(baseRevision, func(cfg *store.Config) error {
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

func (r *Runtime) UpdateModelContextWindow(_ context.Context, req ModelContextUpdateRequest) (SettingsSnapshot, error) {
	return r.mutateSettingsRequest(req.BaseRevision, func(cfg *store.Config) error {
		if strings.TrimSpace(req.Model) == "" {
			return errSettingsValidation("model", "model is required")
		}
		if req.ContextWindow < 0 {
			return errSettingsValidation("context_window", "context_window must be >= 0")
		}
		key := req.Model
		if _, ok := cfg.Models[key]; !ok {
			key = strings.TrimSpace(req.Model)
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

func (r *Runtime) UpdateAgentSettings(_ context.Context, req AgentUpdateRequest) (SettingsSnapshot, error) {
	return r.mutateSettingsRequest(req.BaseRevision, func(cfg *store.Config) error {
		if req.Compaction.Enabled == nil {
			return errSettingsValidation("agent.compaction.enabled", "agent.compaction.enabled is required")
		}
		if req.MaxSteps < 0 {
			return errSettingsValidation("agent.max_steps", "agent.max_steps must be >= 0")
		}
		if req.Compaction.ReserveTokens < 1 {
			return errSettingsValidation("agent.compaction.reserve_tokens", "agent.compaction.reserve_tokens must be >= 1")
		}
		if req.Compaction.KeepRecentTokens < 1 {
			return errSettingsValidation("agent.compaction.keep_recent_tokens", "agent.compaction.keep_recent_tokens must be >= 1")
		}
		if req.Subagents.MaxDepth < 1 {
			return errSettingsValidation("agent.subagents.max_depth", "agent.subagents.max_depth must be >= 1")
		}
		enabled := *req.Compaction.Enabled
		subagents := cfg.Agent.Subagents
		subagents.MaxDepth = req.Subagents.MaxDepth
		cfg.Agent = store.AgentConfig{
			DefaultModel:       req.DefaultModel,
			MaxSteps:           req.MaxSteps,
			SystemPrompt:       req.SystemPrompt,
			AppendSystemPrompt: req.AppendSystemPrompt,
			Compaction: store.CompactionConfig{
				Enabled:          &enabled,
				ReserveTokens:    req.Compaction.ReserveTokens,
				KeepRecentTokens: req.Compaction.KeepRecentTokens,
				Model:            req.Compaction.Model,
			},
			Subagents: subagents,
		}
		return nil
	})
}

func (r *Runtime) UpdateToolsSettings(_ context.Context, req ToolsUpdateRequest) (SettingsSnapshot, error) {
	return r.mutateSettingsRequest(req.BaseRevision, func(cfg *store.Config) error {
		shell := store.ShellToolConfig{
			DefaultTimeoutSec:  req.Shell.DefaultTimeoutSec,
			MaxTimeoutSec:      req.Shell.MaxTimeoutSec,
			SpillRetentionDays: req.Shell.SpillRetentionDays,
		}
		if err := store.ValidateShell(shell); err != nil {
			return err
		}
		cfg.Tools.Shell = shell
		return nil
	})
}

func (r *Runtime) UpdateServerSettings(_ context.Context, req ServerUpdateRequest) (SettingsSnapshot, error) {
	return r.mutateSettingsRequest(req.BaseRevision, func(cfg *store.Config) error {
		addr, err := store.ValidateServerAddr(req.Addr)
		if err != nil {
			return err
		}
		cfg.Server.Addr = addr
		return nil
	})
}
