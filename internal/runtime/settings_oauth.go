package runtime

import (
	"context"
	"errors"
	"fmt"

	"goru/internal/store"
)

const oauthTestSignedOutMessage = "Sign in with your OpenCode account before testing this provider."

func (r *Runtime) testOAuthProvider(ctx context.Context, req ProviderTestRequest) (ProviderTestResult, error) {
	draft := store.ProviderConfig{
		Type:                req.Type,
		BaseURL:             req.BaseURL,
		AuthMethod:          store.ProviderAuthMethodOAuth,
		AutoDiscover:        req.AutoDiscover,
		HeaderTimeoutSec:    req.HeaderTimeoutSec,
		ChunkIdleTimeoutSec: req.ChunkIdleTimeoutSec,
	}
	if _, err := store.ValidateProvider(req.Name, draft); err != nil {
		return ProviderTestResult{}, settingsErrorFromField(err)
	}
	if err := validateOAuthAPIKeyWrite(req.APIKey); err != nil {
		return ProviderTestResult{}, err
	}
	if req.Name == "" {
		return ProviderTestResult{}, errSettingsValidation("oauth", oauthTestSignedOutMessage)
	}
	cfg, _ := r.config.CurrentWithGeneration()
	existing, exists := cfg.Providers[req.Name]
	if !exists {
		return ProviderTestResult{}, errSettingsValidation("oauth", oauthTestSignedOutMessage)
	}
	if effectiveAuthMethod(existing.AuthMethod) != store.ProviderAuthMethodOAuth {
		return ProviderTestResult{}, errSettingsValidation("auth_method", fmt.Sprintf("provider %q does not use auth_method oauth", req.Name))
	}
	if existing.OAuth == nil || existing.OAuth.AccessToken == "" {
		return ProviderTestResult{}, errSettingsValidation("oauth", oauthTestSignedOutMessage)
	}
	fresh, err := r.resolveOAuthProvider(ctx, req.Name)
	if err != nil {
		var settingsErr *SettingsError
		if errors.As(err, &settingsErr) {
			return ProviderTestResult{}, settingsErr
		}
		if errors.Is(err, errOAuthSignedOut) {
			return ProviderTestResult{}, errSettingsValidation("oauth", oauthTestSignedOutMessage)
		}
		message := redactSecretsText(err.Error(), providerSecrets(existing)...)
		return ProviderTestResult{}, errSettingsAuthFailed(message)
	}
	cred := *fresh.OAuth
	final := draft
	final.OAuth = &cred
	normalized, err := store.ValidateProvider(req.Name, final)
	if err != nil {
		return ProviderTestResult{}, settingsErrorFromField(err)
	}
	secrets := append([]string{}, providerSecrets(existing)...)
	secrets = append(secrets, providerSecrets(normalized)...)
	p, err := r.baseFactory(req.Name, normalized)
	if err != nil {
		return ProviderTestResult{OK: false, Error: sanitizeProviderErrorWithSecrets(err, normalized.BaseURL, secrets...)}, nil
	}
	listCtx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
	models, err := p.ListModels(listCtx)
	cancel()
	if err != nil {
		return ProviderTestResult{OK: false, Error: sanitizeProviderErrorWithSecrets(err, normalized.BaseURL, secrets...)}, nil
	}
	return ProviderTestResult{OK: true, Models: discoveredModels(models)}, nil
}
