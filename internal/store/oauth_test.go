package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func oauthConfig() Config {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"go": {
			Type:       ProviderTypeOpenCodeGo,
			BaseURL:    DefaultOpenCodeGoBaseURL,
			AuthMethod: ProviderAuthMethodOAuth,
			OAuth: &OAuthCredential{
				AccessToken:  "access-1",
				RefreshToken: "refresh-1",
				ExpiresAt:    time.Now().UTC().Add(time.Hour),
				OrgID:        "org-1",
				OrgName:      "Org One",
			},
		},
	}
	return cfg
}

func TestLoadConfigLegacyProviderDefaultsToAPIKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	raw := `{"version":1,"server":{"addr":"127.0.0.1:8080"},"agent":{"max_steps":1},"providers":{"p":{"type":"openai","base_url":"http://p/v1","api_key":"k"}},"models":{},"tools":{"shell":{"default_timeout_sec":1,"max_timeout_sec":2,"spill_retention_days":1}}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfigFile(path)
	if err != nil {
		t.Fatalf("load legacy config: %v", err)
	}
	p := cfg.Providers["p"]
	if p.AuthMethod != ProviderAuthMethodAPIKey || p.OAuth != nil {
		t.Fatalf("legacy provider auth = %q oauth=%+v", p.AuthMethod, p.OAuth)
	}
}

func TestValidateProviderAuthMethods(t *testing.T) {
	validOAuth := func() *OAuthCredential {
		return &OAuthCredential{
			AccessToken:  "access",
			RefreshToken: "refresh",
			ExpiresAt:    time.Now().UTC().Add(time.Hour),
			OrgID:        "org",
		}
	}
	cases := []struct {
		name  string
		p     ProviderConfig
		field string
		ok    bool
	}{
		{name: "api key default", p: ProviderConfig{Type: ProviderTypeOpenAI, BaseURL: "http://p/v1"}, ok: true},
		{name: "invalid method", p: ProviderConfig{Type: ProviderTypeOpenAI, BaseURL: "http://p/v1", AuthMethod: "cookie"}, field: "auth_method"},
		{name: "oauth on openai", p: ProviderConfig{Type: ProviderTypeOpenAI, BaseURL: "http://p/v1", AuthMethod: ProviderAuthMethodOAuth}, field: "auth_method"},
		{name: "oauth missing base url uses default", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, AuthMethod: ProviderAuthMethodOAuth}, ok: true},
		{name: "oauth custom base url", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: "https://example.com/go", AuthMethod: ProviderAuthMethodOAuth}, field: "base_url"},
		{name: "oauth trailing slash accepted", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL + "/", AuthMethod: ProviderAuthMethodOAuth}, ok: true},
		{name: "oauth with api key", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, AuthMethod: ProviderAuthMethodOAuth, APIKey: "key"}, field: "api_key"},
		{name: "api key with oauth", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, APIKey: "key", OAuth: validOAuth()}, field: "oauth"},
		{name: "oauth missing access", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, AuthMethod: ProviderAuthMethodOAuth, OAuth: &OAuthCredential{RefreshToken: "r", OrgID: "o", ExpiresAt: time.Now()}}, field: "oauth"},
		{name: "oauth missing refresh", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, AuthMethod: ProviderAuthMethodOAuth, OAuth: &OAuthCredential{AccessToken: "a", OrgID: "o", ExpiresAt: time.Now()}}, field: "oauth"},
		{name: "oauth missing org", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, AuthMethod: ProviderAuthMethodOAuth, OAuth: &OAuthCredential{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now()}}, field: "oauth"},
		{name: "oauth missing expiry", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, AuthMethod: ProviderAuthMethodOAuth, OAuth: &OAuthCredential{AccessToken: "a", RefreshToken: "r", OrgID: "o"}}, field: "oauth"},
		{name: "oauth control char in token", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, AuthMethod: ProviderAuthMethodOAuth, OAuth: &OAuthCredential{AccessToken: "a\nb", RefreshToken: "r", OrgID: "o", ExpiresAt: time.Now()}}, field: "oauth"},
		{name: "oauth control char in org", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, AuthMethod: ProviderAuthMethodOAuth, OAuth: &OAuthCredential{AccessToken: "a", RefreshToken: "r", OrgID: "o\x00", ExpiresAt: time.Now()}}, field: "oauth"},
		{name: "oauth nil signed out", p: ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: DefaultOpenCodeGoBaseURL, AuthMethod: ProviderAuthMethodOAuth}, ok: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateProvider("p", tc.p)
			if tc.ok {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got.AuthMethod != ProviderAuthMethodAPIKey && got.AuthMethod != ProviderAuthMethodOAuth {
					t.Fatalf("auth method not canonical: %q", got.AuthMethod)
				}
				if got.AuthMethod == ProviderAuthMethodOAuth && got.BaseURL != DefaultOpenCodeGoBaseURL {
					t.Fatalf("oauth base url not canonical: %q", got.BaseURL)
				}
				return
			}
			var fieldErr *FieldError
			if !errors.As(err, &fieldErr) || fieldErr.Field != tc.field {
				t.Fatalf("want field %q, got %v", tc.field, err)
			}
		})
	}
}

func TestValidateProviderTrimsOAuthFields(t *testing.T) {
	cfg := oauthConfig()
	p := cfg.Providers["go"]
	p.OAuth.AccessToken = "  access  "
	p.OAuth.RefreshToken = "  refresh  "
	p.OAuth.OrgID = "  org  "
	p.OAuth.OrgName = "  Org Name  "
	got, err := ValidateProvider("go", p)
	if err != nil {
		t.Fatal(err)
	}
	if got.OAuth.AccessToken != "access" || got.OAuth.RefreshToken != "refresh" || got.OAuth.OrgID != "org" || got.OAuth.OrgName != "Org Name" {
		t.Fatalf("unexpected trimmed oauth: %+v", got.OAuth)
	}
}

func TestConfigManagerUpdateLatestWritesAndDeepCopiesOAuth(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := oauthConfig()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.ConfigPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := NewConfigManager(st.ConfigPath(), loaded)
	if err != nil {
		t.Fatal(err)
	}
	before := mgr.Current()
	_, beforeGen := mgr.CurrentWithGeneration()

	updated, gen, err := mgr.UpdateLatest(func(cfg *Config) error {
		p := cfg.Providers["go"]
		p.OAuth.AccessToken = "access-2"
		p.OAuth.RefreshToken = "refresh-2"
		cfg.Providers["go"] = p
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateLatest: %v", err)
	}
	if gen != beforeGen+1 {
		t.Fatalf("generation = %d, want %d", gen, beforeGen+1)
	}
	if updated.Providers["go"].OAuth.AccessToken != "access-2" || updated.Providers["go"].OAuth.RefreshToken != "refresh-2" {
		t.Fatalf("unexpected updated oauth: %+v", updated.Providers["go"].OAuth)
	}
	if before.Providers["go"].OAuth.AccessToken != "access-1" {
		t.Fatalf("UpdateLatest mutated previously returned config: %+v", before.Providers["go"].OAuth)
	}
	reloaded, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Providers["go"].OAuth.AccessToken != "access-2" || reloaded.Providers["go"].OAuth.OrgID != "org-1" {
		t.Fatalf("persisted oauth = %+v", reloaded.Providers["go"].OAuth)
	}

	_, failedGen, err := mgr.UpdateLatest(func(cfg *Config) error {
		p := cfg.Providers["go"]
		p.OAuth.AccessToken = "leaked"
		return errors.New("stop")
	})
	if err == nil || failedGen != 0 {
		t.Fatalf("expected mutate error and zero gen, got gen=%d err=%v", failedGen, err)
	}
	if current := mgr.Current(); current.Providers["go"].OAuth.AccessToken != "access-2" {
		t.Fatalf("failed UpdateLatest changed state: %+v", current.Providers["go"].OAuth)
	}
	if rawAfter, readErr := os.ReadFile(st.ConfigPath()); readErr != nil || strings.Contains(string(rawAfter), "leaked") {
		t.Fatalf("failed UpdateLatest wrote config: %v %s", readErr, rawAfter)
	}
}

func TestConfigManagerUpdateLatestIgnoresRevisionAndSurfacesReloadErrors(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := st.EnsureConfig()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := NewConfigManager(st.ConfigPath(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	edited := cfg
	edited.Agent.MaxSteps = 7
	raw, err := json.Marshal(edited)
	if err != nil {
		t.Fatal(err)
	}
	writeConfigAt(t, st.ConfigPath(), string(raw), time.Now().Add(2*time.Second))
	updated, _, err := mgr.UpdateLatest(func(cfg *Config) error {
		cfg.Agent.MaxSteps = 11
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateLatest over external edit: %v", err)
	}
	if updated.Agent.MaxSteps != 11 {
		t.Fatalf("max steps = %d", updated.Agent.MaxSteps)
	}

	if err := os.WriteFile(st.ConfigPath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(4 * time.Second)
	if err := os.Chtimes(st.ConfigPath(), future, future); err != nil {
		t.Fatal(err)
	}
	_, _, err = mgr.UpdateLatest(func(cfg *Config) error {
		cfg.Agent.MaxSteps = 12
		return nil
	})
	var reloadErr *ConfigReloadError
	if !errors.As(err, &reloadErr) {
		t.Fatalf("expected ConfigReloadError, got %v", err)
	}
}
