package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
)

const oauthRefreshAhead = 5 * time.Minute

var (
	errOAuthRefreshChanged = errors.New("opencode oauth refresh token changed")
	errOAuthSignedOut      = errors.New("OpenCode account is not signed in")
)

type oauthProvider struct {
	rt          *Runtime
	name        string
	baseFactory ProviderFactory
}

func (r *Runtime) wrapProviderFactory(base ProviderFactory) ProviderFactory {
	return func(name string, cfg store.ProviderConfig) (provider, error) {
		if effectiveAuthMethod(cfg.AuthMethod) == store.ProviderAuthMethodOAuth {
			return &oauthProvider{rt: r, name: name, baseFactory: base}, nil
		}
		return base(name, cfg)
	}
}

func (p *oauthProvider) build(ctx context.Context) (provider, store.ProviderConfig, error) {
	fresh, err := p.rt.resolveOAuthProvider(ctx, p.name)
	if err != nil {
		return nil, store.ProviderConfig{}, err
	}
	prov, err := p.baseFactory(p.name, fresh)
	if err != nil {
		return nil, store.ProviderConfig{}, redactErrorSecrets(err, providerSecrets(fresh)...)
	}
	if prov == nil {
		return nil, store.ProviderConfig{}, fmt.Errorf("provider %q factory returned no provider", p.name)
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
		return llm.ChatResponse{}, redactErrorSecrets(err, providerSecrets(fresh)...)
	}
	return resp, nil
}

func (p *oauthProvider) ListModels(ctx context.Context) ([]llm.ModelInfo, error) {
	prov, fresh, err := p.build(ctx)
	if err != nil {
		return nil, err
	}
	models, err := prov.ListModels(ctx)
	if err != nil {
		return nil, redactErrorSecrets(err, providerSecrets(fresh)...)
	}
	return models, nil
}

func (p *oauthProvider) Quota(ctx context.Context) (llm.Quota, error) {
	prov, fresh, err := p.build(ctx)
	if err != nil {
		return llm.Quota{}, err
	}
	reporter, ok := prov.(llm.QuotaReporter)
	if !ok {
		return llm.Quota{}, &llm.QuotaError{
			Code:    llm.QuotaErrorUnavailable,
			Message: fmt.Sprintf("provider %q does not support quota reporting", p.name),
		}
	}
	quota, err := reporter.Quota(ctx)
	if err != nil {
		return llm.Quota{}, redactErrorSecrets(err, providerSecrets(fresh)...)
	}
	return quota, nil
}

func (r *Runtime) currentTime() time.Time {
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

func (r *Runtime) resolveOAuthProvider(ctx context.Context, name string) (store.ProviderConfig, error) {
	cfg, _ := r.config.CurrentWithGeneration()
	pcfg, ok := cfg.Providers[name]
	if !ok {
		return store.ProviderConfig{}, fmt.Errorf("provider %q not found", name)
	}
	if effectiveAuthMethod(pcfg.AuthMethod) != store.ProviderAuthMethodOAuth {
		return store.ProviderConfig{}, fmt.Errorf("provider %q does not use OpenCode account authentication", name)
	}
	if pcfg.OAuth == nil || strings.TrimSpace(pcfg.OAuth.AccessToken) == "" {
		return store.ProviderConfig{}, signedOutError(name)
	}
	if !needsOAuthRefresh(pcfg.OAuth.ExpiresAt, r.currentTime()) {
		return pcfg, nil
	}
	return r.refreshOAuthProvider(ctx, name)
}

func (r *Runtime) refreshOAuthProvider(ctx context.Context, name string) (store.ProviderConfig, error) {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	for range 5 {
		cfg, _ := r.config.CurrentWithGeneration()
		pcfg, ok := cfg.Providers[name]
		if !ok {
			return store.ProviderConfig{}, fmt.Errorf("provider %q not found", name)
		}
		if effectiveAuthMethod(pcfg.AuthMethod) != store.ProviderAuthMethodOAuth {
			return store.ProviderConfig{}, fmt.Errorf("provider %q does not use OpenCode account authentication", name)
		}
		if pcfg.OAuth == nil || strings.TrimSpace(pcfg.OAuth.AccessToken) == "" {
			return store.ProviderConfig{}, signedOutError(name)
		}
		if !needsOAuthRefresh(pcfg.OAuth.ExpiresAt, r.currentTime()) {
			return pcfg, nil
		}
		refreshToken := strings.TrimSpace(pcfg.OAuth.RefreshToken)
		if refreshToken == "" {
			return store.ProviderConfig{}, fmt.Errorf("provider %q: OpenCode account refresh token is missing", name)
		}
		secrets := []string{pcfg.OAuth.AccessToken, pcfg.OAuth.RefreshToken}
		token, err := r.auth.RefreshToken(ctx, refreshToken)
		if err != nil {
			message := redactSecretsText(fmt.Sprintf("provider %q: refresh OpenCode account token failed: %v", name, err), secrets...)
			return store.ProviderConfig{}, &redactedProviderError{msg: message, err: err}
		}
		if strings.TrimSpace(token.AccessToken) == "" {
			return store.ProviderConfig{}, fmt.Errorf("provider %q: refresh OpenCode account token failed: response is missing access_token", name)
		}
		newRefresh := strings.TrimSpace(token.RefreshToken)
		if newRefresh == "" {
			newRefresh = refreshToken
		}
		expiresAt := r.currentTime().UTC().Add(time.Duration(token.ExpiresIn) * time.Second)
		updated, _, err := r.config.UpdateLatest(func(cfg *store.Config) error {
			current, exists := cfg.Providers[name]
			if !exists {
				return errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
			}
			if effectiveAuthMethod(current.AuthMethod) != store.ProviderAuthMethodOAuth || current.OAuth == nil {
				return signedOutError(name)
			}
			if current.OAuth.RefreshToken != pcfg.OAuth.RefreshToken {
				return errOAuthRefreshChanged
			}
			current.OAuth = &store.OAuthCredential{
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
				return store.ProviderConfig{}, settingsErr
			}
			message := redactSecretsText(err.Error(), append(secrets, token.AccessToken, newRefresh)...)
			return store.ProviderConfig{}, &redactedProviderError{msg: message, err: err}
		}
		fresh, exists := updated.Providers[name]
		if !exists {
			return store.ProviderConfig{}, fmt.Errorf("provider %q not found", name)
		}
		return fresh, nil
	}
	return store.ProviderConfig{}, fmt.Errorf("provider %q: refresh OpenCode account token failed: credentials changed during refresh", name)
}

func providerSecrets(pcfg store.ProviderConfig) []string {
	secrets := make([]string, 0, 3)
	if key := store.ResolveAPIKey(pcfg.APIKey); key != "" {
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

func redactSecretsText(text string, secrets ...string) string {
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, secret, "***")
	}
	return text
}

func redactErrorSecrets(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	sanitized := redactSecretsText(err.Error(), secrets...)
	if sanitized == err.Error() {
		return err
	}
	return &redactedProviderError{msg: sanitized, err: err}
}
