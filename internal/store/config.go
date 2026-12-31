package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultServerAddr                 = "127.0.0.1:8080"
	defaultShellTimeoutSec            = 120
	defaultShellMaxTimeoutSec         = 600
	defaultSpillRetentionDays         = 7
	defaultOllamaBaseURL              = "http://localhost:11434/v1"
	DefaultContextWindow              = 128000
	defaultCompactionReserveTokens    = 16384
	defaultCompactionKeepRecentTokens = 20000
	configVersion                     = 1
	ProviderTypeOpenAI                = "openai"
	ProviderTypeOpenCodeGo            = "opencode-go"
	DefaultOpenCodeGoBaseURL          = "https://opencode.ai/inference/go"
)

var (
	ErrUnknownModel    = errors.New("unknown model")
	ErrUnknownProvider = errors.New("unknown provider")
)

type ModelRef struct {
	Provider string
	Model    string
	Alias    bool
}

func ResolveModelRef(cfg Config, ref string) (ModelRef, error) {
	if mc, ok := cfg.Models[ref]; ok {
		return ModelRef{Provider: mc.Provider, Model: mc.Model, Alias: true}, nil
	}
	prov, modelID, hasSlash := strings.Cut(ref, "/")
	if !hasSlash || modelID == "" {
		return ModelRef{}, fmt.Errorf("%w %q (define it under models or write it as <provider>/<model>)", ErrUnknownModel, ref)
	}
	if _, exists := cfg.Providers[prov]; !exists {
		return ModelRef{}, fmt.Errorf("%w %q in model %q", ErrUnknownProvider, prov, ref)
	}
	return ModelRef{Provider: prov, Model: modelID}, nil
}

type Config struct {
	Version   int                       `json:"version"`
	Server    ServerConfig              `json:"server"`
	Agent     AgentConfig               `json:"agent"`
	Providers map[string]ProviderConfig `json:"providers"`
	Models    map[string]ModelConfig    `json:"models"`
	Tools     ToolsConfig               `json:"tools"`
}

type ServerConfig struct {
	Addr string `json:"addr"`
}

type CompactionConfig struct {
	Enabled          *bool  `json:"enabled,omitempty"`
	ReserveTokens    int    `json:"reserve_tokens,omitempty"`
	KeepRecentTokens int    `json:"keep_recent_tokens,omitempty"`
	Model            string `json:"model,omitempty"`
}

func (c CompactionConfig) IsEnabled() bool {
	return *c.Enabled
}

type AgentConfig struct {
	DefaultModel       string           `json:"default_model"`
	MaxSteps           int              `json:"max_steps"`
	SystemPrompt       string           `json:"system_prompt,omitempty"`
	AppendSystemPrompt string           `json:"append_system_prompt,omitempty"`
	Compaction         CompactionConfig `json:"compaction,omitempty"`
	Subagents          SubagentsConfig  `json:"subagents,omitempty"`
}

type SubagentsConfig struct {
	Concurrency int                       `json:"concurrency,omitempty"`
	Agents      map[string]SubagentConfig `json:"agents,omitempty"`
}

type SubagentConfig struct {
	Description string   `json:"description,omitempty"`
	Prompt      string   `json:"prompt,omitempty"`
	Tools       []string `json:"tools,omitempty"`
	Model       string   `json:"model,omitempty"`
	MaxSteps    *int     `json:"max_steps,omitempty"`
}

type ProviderConfig struct {
	Type                string `json:"type"`
	BaseURL             string `json:"base_url"`
	APIKey              string `json:"api_key"`
	AutoDiscover        bool   `json:"auto_discover,omitempty"`
	HeaderTimeoutSec    int    `json:"header_timeout_sec,omitempty"`
	ChunkIdleTimeoutSec int    `json:"chunk_idle_timeout_sec,omitempty"`
}

type ModelConfig struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
}

type ToolsConfig struct {
	Shell ShellToolConfig `json:"shell"`
}

type ShellToolConfig struct {
	DefaultTimeoutSec  int `json:"default_timeout_sec"`
	MaxTimeoutSec      int `json:"max_timeout_sec"`
	SpillRetentionDays int `json:"spill_retention_days"`
}

func DefaultConfig() Config {
	return Config{
		Version: configVersion,
		Providers: map[string]ProviderConfig{
			"ollama": {BaseURL: defaultOllamaBaseURL, AutoDiscover: true},
		},
	}
}

func normalizeAndValidate(cfg *Config) error {
	if cfg.Version == 0 {
		cfg.Version = configVersion
	}
	if strings.TrimSpace(cfg.Server.Addr) == "" {
		cfg.Server.Addr = defaultServerAddr
	}
	if cfg.Agent.MaxSteps < 0 {
		return fmt.Errorf("agent.max_steps must be >= 0")
	}
	if cfg.Agent.Compaction.Enabled == nil {
		enabled := true
		cfg.Agent.Compaction.Enabled = &enabled
	}
	if cfg.Agent.Compaction.ReserveTokens < 0 {
		return fmt.Errorf("agent.compaction.reserve_tokens must be >= 0")
	}
	if cfg.Agent.Compaction.ReserveTokens == 0 {
		cfg.Agent.Compaction.ReserveTokens = defaultCompactionReserveTokens
	}
	if cfg.Agent.Compaction.KeepRecentTokens < 0 {
		return fmt.Errorf("agent.compaction.keep_recent_tokens must be >= 0")
	}
	if cfg.Agent.Compaction.KeepRecentTokens == 0 {
		cfg.Agent.Compaction.KeepRecentTokens = defaultCompactionKeepRecentTokens
	}
	if cfg.Tools.Shell.DefaultTimeoutSec < 0 {
		return fmt.Errorf("tools.shell.default_timeout_sec must be >= 0")
	}
	if cfg.Tools.Shell.DefaultTimeoutSec == 0 {
		cfg.Tools.Shell.DefaultTimeoutSec = defaultShellTimeoutSec
	}
	if cfg.Tools.Shell.MaxTimeoutSec < 0 {
		return fmt.Errorf("tools.shell.max_timeout_sec must be >= 0")
	}
	if cfg.Tools.Shell.MaxTimeoutSec == 0 {
		cfg.Tools.Shell.MaxTimeoutSec = defaultShellMaxTimeoutSec
	}
	if cfg.Tools.Shell.SpillRetentionDays < 0 {
		return fmt.Errorf("tools.shell.spill_retention_days must be >= 0")
	}
	if cfg.Tools.Shell.SpillRetentionDays == 0 {
		cfg.Tools.Shell.SpillRetentionDays = defaultSpillRetentionDays
	}

	if len(cfg.Providers) == 0 {
		return fmt.Errorf("at least one provider must be defined in providers")
	}
	if cfg.Models == nil {
		cfg.Models = map[string]ModelConfig{}
	}

	for name, p := range cfg.Providers {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("provider name cannot be empty")
		}
		if strings.TrimSpace(p.Type) == "" {
			p.Type = ProviderTypeOpenAI
		}
		if p.Type != ProviderTypeOpenAI && p.Type != ProviderTypeOpenCodeGo {
			return fmt.Errorf("provider %q has unsupported type %q (supported types: %q, %q)", name, p.Type, ProviderTypeOpenAI, ProviderTypeOpenCodeGo)
		}
		p.BaseURL = strings.TrimSpace(p.BaseURL)
		if p.BaseURL == "" && p.Type == ProviderTypeOpenCodeGo {
			p.BaseURL = DefaultOpenCodeGoBaseURL
		}
		if p.BaseURL == "" {
			return fmt.Errorf("provider %q is missing base_url", name)
		}
		if p.Type == ProviderTypeOpenCodeGo && strings.HasSuffix(strings.TrimRight(p.BaseURL, "/"), "/openai/v1") {
			return fmt.Errorf("provider %q base_url must be the OpenCode Go API root (for example %s), not an OpenAI-compatible chat base", name, DefaultOpenCodeGoBaseURL)
		}
		if err := validateBaseURL(p.BaseURL); err != nil {
			return fmt.Errorf("provider %q has an invalid base_url: %w", name, err)
		}
		if p.HeaderTimeoutSec < 0 {
			return fmt.Errorf("provider %q header_timeout_sec must be >= 0", name)
		}
		if p.ChunkIdleTimeoutSec < 0 {
			return fmt.Errorf("provider %q chunk_idle_timeout_sec must be >= 0", name)
		}
		cfg.Providers[name] = p
	}

	for alias, m := range cfg.Models {
		if strings.TrimSpace(alias) == "" {
			return fmt.Errorf("model alias cannot be empty")
		}
		if _, ok := cfg.Providers[m.Provider]; !ok {
			return fmt.Errorf("model %q references unknown provider %q", alias, m.Provider)
		}
		m.Model = strings.TrimSpace(m.Model)
		if m.Model == "" {
			return fmt.Errorf("model %q is missing model id", alias)
		}
		if m.ContextWindow < 0 {
			return fmt.Errorf("model %q context_window must be >= 0", alias)
		}
		cfg.Models[alias] = m
	}

	validateModelRef := func(field, ref string) error {
		if _, err := ResolveModelRef(*cfg, ref); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		return nil
	}

	if dm := strings.TrimSpace(cfg.Agent.DefaultModel); dm != "" {
		cfg.Agent.DefaultModel = dm
		if err := validateModelRef("agent.default_model", dm); err != nil {
			return err
		}
	}
	if cm := strings.TrimSpace(cfg.Agent.Compaction.Model); cm != "" {
		cfg.Agent.Compaction.Model = cm
		if err := validateModelRef("agent.compaction.model", cm); err != nil {
			return err
		}
	}
	if err := normalizeSubagents(cfg, validateModelRef); err != nil {
		return err
	}

	return nil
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

func ResolveAPIKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "${") && strings.HasSuffix(trimmed, "}") && len(trimmed) > 3 {
		name := trimmed[2 : len(trimmed)-1]
		if isEnvVarName(name) {
			return os.Getenv(name)
		}
	}
	if strings.HasPrefix(trimmed, "$") && len(trimmed) > 1 {
		name := trimmed[1:]
		if isEnvVarName(name) {
			return os.Getenv(name)
		}
	}
	return raw
}

func isEnvVarName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func (s *Store) EnsureConfig() (Config, bool, error) {
	cfgPath := s.ConfigPath()
	_, err := os.Stat(cfgPath)
	if err == nil {
		cfg, loadErr := s.LoadConfig()
		return cfg, false, loadErr
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Config{}, false, fmt.Errorf("stat config %s: %w", cfgPath, err)
	}

	cfg := DefaultConfig()
	if err := normalizeAndValidate(&cfg); err != nil {
		return Config{}, false, err
	}
	if err := writeConfigAtomic(cfgPath, cfg); err != nil {
		return Config{}, false, err
	}
	return cfg, true, nil
}

func (s *Store) LoadConfig() (Config, error) {
	return loadConfigFile(s.ConfigPath())
}

func loadConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := normalizeAndValidate(&cfg); err != nil {
		return Config{}, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, nil
}

func writeConfigAtomic(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename config %s: %w", path, err)
	}
	return nil
}

type ConfigManager struct {
	path        string
	initialAddr string

	mu      sync.RWMutex
	cfg     Config
	gen     uint64
	modTime time.Time
	size    int64
}

func NewConfigManager(path string, initial Config) (*ConfigManager, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat config %s: %w", path, err)
	}
	return &ConfigManager{
		path:        path,
		initialAddr: initial.Server.Addr,
		cfg:         cloneConfig(initial),
		gen:         1,
		modTime:     info.ModTime(),
		size:        info.Size(),
	}, nil
}

func (m *ConfigManager) Current() Config {
	cfg, _ := m.current()
	return cfg
}

func (m *ConfigManager) current() (Config, uint64) {
	info, err := os.Stat(m.path)
	if err == nil {
		m.mu.RLock()
		unchanged := info.ModTime().Equal(m.modTime) && info.Size() == m.size
		if unchanged {
			defer m.mu.RUnlock()
			return cloneConfig(m.cfg), m.gen
		}
		m.mu.RUnlock()

		m.mu.Lock()
		defer m.mu.Unlock()

		m.reloadIfChanged()
		return cloneConfig(m.cfg), m.gen
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneConfig(m.cfg), m.gen
}

func (m *ConfigManager) reloadIfChanged() {
	info, err := os.Stat(m.path)
	if err != nil || (info.ModTime().Equal(m.modTime) && info.Size() == m.size) {
		return
	}
	m.modTime = info.ModTime()
	m.size = info.Size()

	nextCfg, loadErr := loadConfigFile(m.path)
	if loadErr != nil {
		log.Printf("config reload failed (keeping previous config): %v", loadErr)
		return
	}
	if nextCfg.Server.Addr != m.initialAddr {
		log.Printf("config reloaded: server.addr changed (%q -> %q); restart required to apply new listen address", m.initialAddr, nextCfg.Server.Addr)
	} else {
		log.Printf("config reloaded from %s", m.path)
	}
	m.cfg = nextCfg
	m.gen++
}

func (m *ConfigManager) CurrentWithGeneration() (Config, uint64) {
	return m.current()
}

func (m *ConfigManager) UpdateModelContextWindow(modelKey string, contextWindow int) (Config, error) {
	key := strings.TrimSpace(modelKey)
	m.mu.Lock()
	defer m.mu.Unlock()

	m.reloadIfChanged()
	ref, err := ResolveModelRef(m.cfg, key)
	if err != nil {
		return Config{}, err
	}
	cfg := cloneConfig(m.cfg)
	if cfg.Models == nil {
		cfg.Models = map[string]ModelConfig{}
	}
	if ref.Alias {
		mc := cfg.Models[key]
		mc.ContextWindow = contextWindow
		cfg.Models[key] = mc
	} else {
		cfg.Models[key] = ModelConfig{Provider: ref.Provider, Model: ref.Model, ContextWindow: contextWindow}
	}

	if err := normalizeAndValidate(&cfg); err != nil {
		return Config{}, err
	}
	if err := writeConfigAtomic(m.path, cfg); err != nil {
		return Config{}, err
	}
	if info, err := os.Stat(m.path); err == nil {
		m.modTime = info.ModTime()
		m.size = info.Size()
	}
	m.cfg = cfg
	m.gen++
	return cloneConfig(m.cfg), nil
}

func cloneConfig(in Config) Config {
	out := in
	if in.Agent.Compaction.Enabled != nil {
		v := *in.Agent.Compaction.Enabled
		out.Agent.Compaction.Enabled = &v
	}
	out.Providers = maps.Clone(in.Providers)
	out.Models = maps.Clone(in.Models)
	out.Agent.Subagents = cloneSubagents(in.Agent.Subagents)
	return out
}
