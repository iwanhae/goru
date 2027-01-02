package workspace

import (
	"context"
	"errors"
	"fmt"

	"goru/apps/coding/config"
	"goru/core/llm"
)

const oauthTestSignedOutMessage = "Sign in with your OpenCode account before testing this provider."

func (r *Workspace) testOAuthProvider(ctx context.Context, req ProviderTestRequest) (ProviderTestResult, error) {
	draft := providerConfigFromRequest(req.Type, req.BaseURL, config.ProviderAuthMethodOAuth, req.AutoDiscover, req.HeaderTimeoutSec, req.ChunkIdleTimeoutSec)
	if _, err := config.ValidateProvider(req.Name, draft); err != nil {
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
	if existing.AuthMethod != config.ProviderAuthMethodOAuth {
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
		message := sanitizeProviderError(err, existing.BaseURL, providerSecrets(existing)...)
		return ProviderTestResult{}, errSettingsAuthFailed(message)
	}
	cred := *fresh.OAuth
	final := draft
	final.OAuth = &cred
	normalized, err := config.ValidateProvider(req.Name, final)
	if err != nil {
		return ProviderTestResult{}, settingsErrorFromField(err)
	}
	secrets := append([]string{}, providerSecrets(existing)...)
	secrets = append(secrets, providerSecrets(normalized)...)
	p, err := r.baseFactory(req.Name, normalized)
	if err != nil {
		return ProviderTestResult{OK: false, Error: sanitizeProviderError(err, normalized.BaseURL, secrets...)}, nil
	}
	lister, ok := p.(llm.ModelLister)
	if !ok {
		return ProviderTestResult{OK: false, Error: fmt.Sprintf("provider %q does not support model listing", req.Name)}, nil
	}
	listCtx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
	models, err := lister.ListModels(listCtx)
	cancel()
	if err != nil {
		return ProviderTestResult{OK: false, Error: sanitizeProviderError(err, normalized.BaseURL, secrets...)}, nil
	}
	return ProviderTestResult{OK: true, Models: models}, nil
}
