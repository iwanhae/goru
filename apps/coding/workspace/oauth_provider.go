package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"goru/apps/coding/config"
	"goru/core/llm"
	"goru/providers/opencode"
)

const oauthRefreshAhead = 5 * time.Minute

var (
	errOAuthRefreshChanged = errors.New("opencode oauth refresh token changed")
	errOAuthSignedOut      = errors.New("OpenCode account is not signed in")
)

type oauthProvider struct {
	rt          *Workspace
	name        string
	baseFactory ProviderFactory
}

func (r *Workspace) wrapProviderFactory(base ProviderFactory) ProviderFactory {
	return func(name string, cfg config.ProviderConfig) (llm.Provider, error) {
		if cfg.AuthMethod == config.ProviderAuthMethodOAuth {
			return &oauthProvider{rt: r, name: name, baseFactory: base}, nil
		}
		return base(name, cfg)
	}
}

func (p *oauthProvider) build(ctx context.Context) (llm.Provider, config.ProviderConfig, error) {
	fresh, err := p.rt.resolveOAuthProvider(ctx, p.name)
	if err != nil {
		return nil, config.ProviderConfig{}, err
	}
	prov, err := p.baseFactory(p.name, fresh)
	if err != nil {
		return nil, config.ProviderConfig{}, llm.RedactError(err, providerSecrets(fresh)...)
	}
	if prov == nil {
		return nil, config.ProviderConfig{}, fmt.Errorf("provider %q factory returned no provider", p.name)
	}
	return prov, fresh, nil
}

func (p *oauthProvider) Chat(ctx context.Context, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
	prov, fresh, err := p.build(ctx)
	if err != nil {
		return llm.ChatResponse{}, err
	}
	resp, err := prov.Chat(ctx, req, onDelta)
	if err != nil {
		return llm.ChatResponse{}, llm.RedactError(err, providerSecrets(fresh)...)
	}
	return resp, nil
}

func (p *oauthProvider) ListModels(ctx context.Context) ([]llm.ModelInfo, error) {
	prov, fresh, err := p.build(ctx)
	if err != nil {
		return nil, err
	}
	lister, ok := prov.(llm.ModelLister)
	if !ok {
		return nil, fmt.Errorf("provider %q does not support model listing", p.name)
	}
	models, err := lister.ListModels(ctx)
	if err != nil {
		return nil, llm.RedactError(err, providerSecrets(fresh)...)
	}
	return models, nil
}

func (p *oauthProvider) Quota(ctx context.Context) (opencode.Quota, error) {
	prov, fresh, err := p.build(ctx)
	if err != nil {
		return opencode.Quota{}, err
	}
	reporter, ok := prov.(opencode.QuotaReporter)
	if !ok {
		return opencode.Quota{}, &opencode.QuotaError{
			Code:    opencode.QuotaErrorUnavailable,
			Message: fmt.Sprintf("provider %q does not support quota reporting", p.name),
		}
	}
	quota, err := reporter.Quota(ctx)
	if err != nil {
		return opencode.Quota{}, llm.RedactError(err, providerSecrets(fresh)...)
	}
	return quota, nil
}

func (r *Workspace) currentTime() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func signedOutError(name string) error {
	return fmt.Errorf("provider %q: %w", name, errOAuthSignedOut)
}

func needsOAuthRefresh(expiresAt, now time.Time) bool {
	return !expiresAt.After(now.Add(oauthRefreshAhead))
}

func (r *Workspace) resolveOAuthProvider(ctx context.Context, name string) (config.ProviderConfig, error) {
	cfg, _ := r.config.CurrentWithGeneration()
	pcfg, ok := cfg.Providers[name]
	if !ok {
		return config.ProviderConfig{}, fmt.Errorf("provider %q not found", name)
	}
	if pcfg.AuthMethod != config.ProviderAuthMethodOAuth {
		return config.ProviderConfig{}, fmt.Errorf("provider %q does not use OpenCode account authentication", name)
	}
	if pcfg.OAuth == nil || strings.TrimSpace(pcfg.OAuth.AccessToken) == "" {
		return config.ProviderConfig{}, signedOutError(name)
	}
	if !needsOAuthRefresh(pcfg.OAuth.ExpiresAt, r.currentTime()) {
		return pcfg, nil
	}
	return r.refreshOAuthProvider(ctx, name)
}

func (r *Workspace) refreshOAuthProvider(ctx context.Context, name string) (config.ProviderConfig, error) {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	for range 5 {
		cfg, _ := r.config.CurrentWithGeneration()
		pcfg, ok := cfg.Providers[name]
		if !ok {
			return config.ProviderConfig{}, fmt.Errorf("provider %q not found", name)
		}
		if pcfg.AuthMethod != config.ProviderAuthMethodOAuth {
			return config.ProviderConfig{}, fmt.Errorf("provider %q does not use OpenCode account authentication", name)
		}
		if pcfg.OAuth == nil || strings.TrimSpace(pcfg.OAuth.AccessToken) == "" {
			return config.ProviderConfig{}, signedOutError(name)
		}
		if !needsOAuthRefresh(pcfg.OAuth.ExpiresAt, r.currentTime()) {
			return pcfg, nil
		}
		refreshToken := strings.TrimSpace(pcfg.OAuth.RefreshToken)
		if refreshToken == "" {
			return config.ProviderConfig{}, fmt.Errorf("provider %q: OpenCode account refresh token is missing", name)
		}
		secrets := []string{pcfg.OAuth.AccessToken, pcfg.OAuth.RefreshToken}
		token, err := r.auth.RefreshToken(ctx, refreshToken)
		if err != nil {
			return config.ProviderConfig{}, llm.RedactError(fmt.Errorf("provider %q: refresh OpenCode account token failed: %w", name, err), secrets...)
		}
		if strings.TrimSpace(token.AccessToken) == "" {
			return config.ProviderConfig{}, fmt.Errorf("provider %q: refresh OpenCode account token failed: response is missing access_token", name)
		}
		newRefresh := strings.TrimSpace(token.RefreshToken)
		if newRefresh == "" {
			newRefresh = refreshToken
		}
		expiresAt := r.currentTime().UTC().Add(time.Duration(token.ExpiresIn) * time.Second)
		updated, _, err := r.config.UpdateLatest(func(cfg *config.Config) error {
			current, exists := cfg.Providers[name]
			if !exists {
				return errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
			}
			if current.AuthMethod != config.ProviderAuthMethodOAuth || current.OAuth == nil {
				return signedOutError(name)
			}
			if current.OAuth.RefreshToken != pcfg.OAuth.RefreshToken {
				return errOAuthRefreshChanged
			}
			current.OAuth = &config.OAuthCredential{
				AccessToken:  token.AccessToken,
				RefreshToken: newRefresh,
				ExpiresAt:    expiresAt,
				OrgID:        current.OAuth.OrgID,
				OrgName:      current.OAuth.OrgName,
			}
			cfg.Providers[name] = current
			return nil
		})
		if errors.Is(err, errOAuthRefreshChanged) {
			continue
		}
		if err != nil {
			var settingsErr *SettingsError
			if errors.As(err, &settingsErr) {
				return config.ProviderConfig{}, settingsErr
			}
			return config.ProviderConfig{}, llm.RedactError(err, append(secrets, token.AccessToken, newRefresh)...)
		}
		fresh, exists := updated.Providers[name]
		if !exists {
			return config.ProviderConfig{}, fmt.Errorf("provider %q not found", name)
		}
		return fresh, nil
	}
	return config.ProviderConfig{}, fmt.Errorf("provider %q: refresh OpenCode account token failed: credentials changed during refresh", name)
}

func providerSecrets(pcfg config.ProviderConfig) []string {
	secrets := make([]string, 0, 3)
	if key := config.ResolveAPIKey(pcfg.APIKey); key != "" {
		secrets = append(secrets, key)
	}
	if pcfg.OAuth != nil {
		if pcfg.OAuth.AccessToken != "" {
			secrets = append(secrets, pcfg.OAuth.AccessToken)
		}
		if pcfg.OAuth.RefreshToken != "" {
			secrets = append(secrets, pcfg.OAuth.RefreshToken)
		}
	}
	return secrets
}
