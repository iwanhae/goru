package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type FieldError struct {
	Field   string
	Message string
}

func (e *FieldError) Error() string {
	return e.Message
}

const (
	nameRuleMessage       = `name must be 1-64 characters using letters, digits, ".", "_" or "-", starting with a letter or digit`
	serverAddrRuleMessage = "addr must be host:port with port 1-65535; use [::1]:8080 for IPv6"
	maxTimeoutSec         = math.MaxInt64 / int64(time.Second)
	maxSpillRetentionDays = math.MaxInt64 / int64(24*time.Hour)
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func ValidateName(raw, field string) error {
	if !namePattern.MatchString(raw) {
		return &FieldError{Field: field, Message: nameRuleMessage}
	}
	return nil
}

func NormalizeAuthMethod(raw string, required bool) (string, error) {
	method := strings.TrimSpace(raw)
	if method == "" {
		if required {
			return "", &FieldError{Field: "auth_method", Message: "auth_method is required"}
		}
		return ProviderAuthMethodAPIKey, nil
	}
	if method != ProviderAuthMethodAPIKey && method != ProviderAuthMethodOAuth {
		return "", &FieldError{Field: "auth_method", Message: fmt.Sprintf("auth_method must be %q or %q", ProviderAuthMethodAPIKey, ProviderAuthMethodOAuth)}
	}
	return method, nil
}

func ValidateProvider(name string, p ProviderConfig) (ProviderConfig, error) {
	switch p.Type {
	case ProviderTypeOpenAI:
	case ProviderTypeOpenCodeGo:
	default:
		return ProviderConfig{}, &FieldError{
			Field:   "type",
			Message: fmt.Sprintf("provider %q has unsupported type %q (supported types: %q, %q)", name, p.Type, ProviderTypeOpenAI, ProviderTypeOpenCodeGo),
		}
	}
	authMethod, err := NormalizeAuthMethod(p.AuthMethod, false)
	if err != nil {
		return ProviderConfig{}, err
	}
	p.AuthMethod = authMethod
	if p.AuthMethod == ProviderAuthMethodOAuth && p.Type != ProviderTypeOpenCodeGo {
		return ProviderConfig{}, &FieldError{Field: "auth_method", Message: fmt.Sprintf("provider %q auth_method %q is only supported for %q providers", name, ProviderAuthMethodOAuth, ProviderTypeOpenCodeGo)}
	}
	p.BaseURL = strings.TrimSpace(p.BaseURL)
	if p.BaseURL == "" && p.Type == ProviderTypeOpenCodeGo {
		p.BaseURL = DefaultOpenCodeGoBaseURL
	}
	if p.BaseURL == "" {
		return ProviderConfig{}, &FieldError{Field: "base_url", Message: fmt.Sprintf("provider %q is missing base_url", name)}
	}
	if p.AuthMethod == ProviderAuthMethodOAuth {
		if strings.TrimRight(p.BaseURL, "/") != DefaultOpenCodeGoBaseURL {
			return ProviderConfig{}, &FieldError{
				Field:   "base_url",
				Message: fmt.Sprintf("provider %q with auth_method %q must use base_url %s", name, ProviderAuthMethodOAuth, DefaultOpenCodeGoBaseURL),
			}
		}
		p.BaseURL = DefaultOpenCodeGoBaseURL
	}
	if p.Type == ProviderTypeOpenCodeGo && strings.HasSuffix(strings.TrimRight(p.BaseURL, "/"), "/openai/v1") {
		return ProviderConfig{}, &FieldError{
			Field:   "base_url",
			Message: fmt.Sprintf("provider %q base_url must be the OpenCode Go API root (for example %s), not an OpenAI-compatible chat base", name, DefaultOpenCodeGoBaseURL),
		}
	}
	if err := validateBaseURL(p.BaseURL); err != nil {
		return ProviderConfig{}, &FieldError{Field: "base_url", Message: fmt.Sprintf("provider %q has an invalid base_url: %v", name, err)}
	}
	if p.HeaderTimeoutSec < 0 {
		return ProviderConfig{}, &FieldError{Field: "header_timeout_sec", Message: fmt.Sprintf("provider %q header_timeout_sec must be >= 0", name)}
	}
	if int64(p.HeaderTimeoutSec) > maxTimeoutSec {
		return ProviderConfig{}, &FieldError{Field: "header_timeout_sec", Message: fmt.Sprintf("provider %q header_timeout_sec must be <= %d", name, maxTimeoutSec)}
	}
	if p.ChunkIdleTimeoutSec < 0 {
		return ProviderConfig{}, &FieldError{Field: "chunk_idle_timeout_sec", Message: fmt.Sprintf("provider %q chunk_idle_timeout_sec must be >= 0", name)}
	}
	if int64(p.ChunkIdleTimeoutSec) > maxTimeoutSec {
		return ProviderConfig{}, &FieldError{Field: "chunk_idle_timeout_sec", Message: fmt.Sprintf("provider %q chunk_idle_timeout_sec must be <= %d", name, maxTimeoutSec)}
	}
	if p.AuthMethod == ProviderAuthMethodOAuth {
		if p.APIKey != "" {
			return ProviderConfig{}, &FieldError{Field: "api_key", Message: fmt.Sprintf("provider %q api_key must be empty when auth_method is %q", name, ProviderAuthMethodOAuth)}
		}
		p.APIKey = ""
		if p.OAuth == nil {
			return p, nil
		}
		cred := *p.OAuth
		for _, field := range []struct {
			label string
			value string
		}{
			{label: "access_token", value: cred.AccessToken},
			{label: "refresh_token", value: cred.RefreshToken},
			{label: "org_id", value: cred.OrgID},
			{label: "org_name", value: cred.OrgName},
		} {
			if containsControlChar(field.value) {
				return ProviderConfig{}, &FieldError{Field: "oauth", Message: fmt.Sprintf("provider %q oauth %s must not contain control characters", name, field.label)}
			}
		}
		cred.AccessToken = strings.TrimSpace(cred.AccessToken)
		cred.RefreshToken = strings.TrimSpace(cred.RefreshToken)
		cred.OrgID = strings.TrimSpace(cred.OrgID)
		cred.OrgName = strings.TrimSpace(cred.OrgName)
		if cred.AccessToken == "" {
			return ProviderConfig{}, &FieldError{Field: "oauth", Message: fmt.Sprintf("provider %q oauth access_token is required", name)}
		}
		if cred.RefreshToken == "" {
			return ProviderConfig{}, &FieldError{Field: "oauth", Message: fmt.Sprintf("provider %q oauth refresh_token is required", name)}
		}
		if cred.OrgID == "" {
			return ProviderConfig{}, &FieldError{Field: "oauth", Message: fmt.Sprintf("provider %q oauth org_id is required", name)}
		}
		if cred.ExpiresAt.IsZero() {
			return ProviderConfig{}, &FieldError{Field: "oauth", Message: fmt.Sprintf("provider %q oauth expires_at is required", name)}
		}
		p.OAuth = &cred
		return p, nil
	}
	if p.OAuth != nil {
		return ProviderConfig{}, &FieldError{Field: "oauth", Message: fmt.Sprintf("provider %q oauth credentials require auth_method %q", name, ProviderAuthMethodOAuth)}
	}
	return p, nil
}

func containsControlChar(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateModelKey(alias string, providers map[string]ProviderConfig) error {
	if ValidateName(alias, "alias") == nil {
		return nil
	}
	prov, modelID, direct := strings.Cut(alias, "/")
	if direct && modelID != "" && prov == strings.TrimSpace(prov) && modelID == strings.TrimSpace(modelID) && ValidateName(prov, "name") == nil {
		if _, exists := providers[prov]; exists {
			return nil
		}
	}
	return ValidateName(alias, "alias")
}

func validateModelAlias(alias string, m ModelConfig, providers map[string]ProviderConfig) (ModelConfig, error) {
	if err := validateModelKey(alias, providers); err != nil {
		return ModelConfig{}, err
	}
	return validateModelConfig(alias, m, providers)
}

func validateModelConfig(alias string, m ModelConfig, providers map[string]ProviderConfig) (ModelConfig, error) {
	if _, ok := providers[m.Provider]; !ok {
		return ModelConfig{}, &FieldError{Field: "provider", Message: fmt.Sprintf("model %q references unknown provider %q", alias, m.Provider)}
	}
	m.Model = strings.TrimSpace(m.Model)
	if m.Model == "" {
		return ModelConfig{}, &FieldError{Field: "model", Message: fmt.Sprintf("model %q is missing model id", alias)}
	}
	if m.ContextWindow < 0 {
		return ModelConfig{}, &FieldError{Field: "context_window", Message: fmt.Sprintf("model %q context_window must be >= 0", alias)}
	}
	m.Name = strings.TrimSpace(m.Name)
	return m, nil
}

func validateShell(shell ShellToolConfig) error {
	if shell.DefaultTimeoutSec < 1 {
		return &FieldError{Field: "tools.shell.default_timeout_sec", Message: "tools.shell.default_timeout_sec must be >= 1"}
	}
	if int64(shell.DefaultTimeoutSec) > maxTimeoutSec {
		return &FieldError{Field: "tools.shell.default_timeout_sec", Message: fmt.Sprintf("tools.shell.default_timeout_sec must be <= %d", maxTimeoutSec)}
	}
	if shell.MaxTimeoutSec < 1 {
		return &FieldError{Field: "tools.shell.max_timeout_sec", Message: "tools.shell.max_timeout_sec must be >= 1"}
	}
	if int64(shell.MaxTimeoutSec) > maxTimeoutSec {
		return &FieldError{Field: "tools.shell.max_timeout_sec", Message: fmt.Sprintf("tools.shell.max_timeout_sec must be <= %d", maxTimeoutSec)}
	}
	if shell.DefaultTimeoutSec > shell.MaxTimeoutSec {
		return &FieldError{Field: "tools.shell.default_timeout_sec", Message: "tools.shell.default_timeout_sec must be <= tools.shell.max_timeout_sec"}
	}
	if shell.SpillRetentionDays < 1 {
		return &FieldError{Field: "tools.shell.spill_retention_days", Message: "tools.shell.spill_retention_days must be >= 1"}
	}
	if int64(shell.SpillRetentionDays) > maxSpillRetentionDays {
		return &FieldError{Field: "tools.shell.spill_retention_days", Message: fmt.Sprintf("tools.shell.spill_retention_days must be <= %d", maxSpillRetentionDays)}
	}
	return nil
}

func ValidateServerAddr(raw string) (string, error) {
	invalid := &FieldError{Field: "addr", Message: serverAddrRuleMessage}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", invalid
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil || port == "" {
		return "", invalid
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return "", invalid
		}
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", invalid
	}
	if host != "" {
		if net.ParseIP(host) == nil && !isDNSHostname(host) {
			return "", invalid
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(portNum)), nil
}

func isDNSHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 || strings.HasSuffix(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
			isDigit := c >= '0' && c <= '9'
			if !isLetter && !isDigit && c != '-' {
				return false
			}
		}
	}
	return true
}

func validateBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("the base URL is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("only http and https base URLs are supported")
	}
	if u.Host == "" {
		return errors.New("the base URL must include a host")
	}
	if u.User != nil {
		return errors.New("credentials belong in api_key, not in base_url")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return errors.New("query strings and fragments are not supported in base_url")
	}
	return nil
}

func normalizeAndValidate(cfg *Config) error {
	addr, err := ValidateServerAddr(cfg.Server.Addr)
	if err != nil {
		return err
	}
	cfg.Server.Addr = addr

	if cfg.Agent.MaxSteps < 0 {
		return &FieldError{Field: "agent.max_steps", Message: "agent.max_steps must be >= 0"}
	}
	if cfg.Agent.Compaction.Enabled == nil {
		return &FieldError{Field: "agent.compaction.enabled", Message: "agent.compaction.enabled is required"}
	}
	if cfg.Agent.Compaction.ReserveTokens < 1 {
		return &FieldError{Field: "agent.compaction.reserve_tokens", Message: "agent.compaction.reserve_tokens must be >= 1"}
	}
	if cfg.Agent.Compaction.KeepRecentTokens < 1 {
		return &FieldError{Field: "agent.compaction.keep_recent_tokens", Message: "agent.compaction.keep_recent_tokens must be >= 1"}
	}
	if err := validateShell(cfg.Tools.Shell); err != nil {
		return err
	}

	if len(cfg.Providers) == 0 {
		return &FieldError{Field: "providers", Message: "at least one provider must be defined in providers"}
	}
	if cfg.Models == nil {
		cfg.Models = map[string]ModelConfig{}
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		if err := ValidateName(name, "name"); err != nil {
			return err
		}
		normalized, err := ValidateProvider(name, cfg.Providers[name])
		if err != nil {
			return err
		}
		cfg.Providers[name] = normalized
	}

	for _, alias := range slices.Sorted(maps.Keys(cfg.Models)) {
		normalized, err := validateModelAlias(alias, cfg.Models[alias], cfg.Providers)
		if err != nil {
			return err
		}
		cfg.Models[alias] = normalized
	}

	cfg.Agent.DefaultModel = strings.TrimSpace(cfg.Agent.DefaultModel)
	if cfg.Agent.DefaultModel != "" {
		if _, err := ResolveModelRef(*cfg, cfg.Agent.DefaultModel); err != nil {
			return &FieldError{Field: "agent.default_model", Message: fmt.Sprintf("agent.default_model: %v", err)}
		}
	}
	cfg.Agent.Compaction.Model = strings.TrimSpace(cfg.Agent.Compaction.Model)
	if cfg.Agent.Compaction.Model != "" {
		if _, err := ResolveModelRef(*cfg, cfg.Agent.Compaction.Model); err != nil {
			return &FieldError{Field: "agent.compaction.model", Message: fmt.Sprintf("agent.compaction.model: %v", err)}
		}
	}
	if err := normalizeSubagents(cfg); err != nil {
		return err
	}
	return nil
}
