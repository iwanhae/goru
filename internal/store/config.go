package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultServerAddr               = ":8080"
	defaultBashTimeoutSec           = 120
	defaultBashMaxTimeoutSec        = 600
	defaultSpillRetentionDays       = 7
	defaultOllamaBaseURL            = "http://localhost:11434/v1"
	DefaultContextWindow            = 128000
	DefaultCompactionReserveTokens  = 16384
	DefaultCompactionKeepRecentToks = 20000
)

// Config represents the persistent config.json structure.
type Config struct {
	Version   int                       `json:"version"`
	Server    ServerConfig              `json:"server"`
	Agent     AgentConfig               `json:"agent"`
	Providers map[string]ProviderConfig `json:"providers"`
	Models    map[string]ModelConfig    `json:"models"`
	Tools     ToolsConfig               `json:"tools"`
}

// ServerConfig configures the HTTP server.
type ServerConfig struct {
	Addr string `json:"addr"`
}

// CompactionConfig configures automatic and manual context compaction.
type CompactionConfig struct {
	Enabled          *bool  `json:"enabled,omitempty"`
	ReserveTokens    int    `json:"reserve_tokens,omitempty"`
	KeepRecentTokens int    `json:"keep_recent_tokens,omitempty"`
	Model            string `json:"model,omitempty"`
}

// IsEnabled reports whether auto-compaction is enabled (defaults to true).
func (c CompactionConfig) IsEnabled() bool {
	if c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

// AgentConfig configures default agent behavior.
type AgentConfig struct {
	DefaultModel       string           `json:"default_model"`
	MaxSteps           int              `json:"max_steps"`
	SystemPrompt       string           `json:"system_prompt,omitempty"`
	AppendSystemPrompt string           `json:"append_system_prompt,omitempty"`
	Compaction         CompactionConfig `json:"compaction,omitempty"`
}

// ProviderConfig configures an LLM provider endpoint.
type ProviderConfig struct {
	Type                string `json:"type"`
	BaseURL             string `json:"base_url"`
	APIKey              string `json:"api_key"`
	AutoDiscover        bool   `json:"auto_discover,omitempty"`
	HeaderTimeoutSec    int    `json:"header_timeout_sec,omitempty"`
	ChunkIdleTimeoutSec int    `json:"chunk_idle_timeout_sec,omitempty"`
}

// ModelConfig defines a named model alias bound to a provider.
type ModelConfig struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
}

// ToolsConfig configures built-in tools.
type ToolsConfig struct {
	Bash BashToolConfig `json:"bash"`
}

// BashToolConfig configures bash execution timeouts and spill log retention.
type BashToolConfig struct {
	DefaultTimeoutSec  int `json:"default_timeout_sec"`
	MaxTimeoutSec      int `json:"max_timeout_sec"`
	SpillRetentionDays int `json:"spill_retention_days"`
}

// DefaultConfig returns the initial config.json written on first startup.
func DefaultConfig() Config {
	enabled := true
	return Config{
		Version: 1,
		Server: ServerConfig{
			Addr: defaultServerAddr,
		},
		Agent: AgentConfig{
			DefaultModel: "",
			MaxSteps:     0,
			Compaction: CompactionConfig{
				Enabled:          &enabled,
				ReserveTokens:    DefaultCompactionReserveTokens,
				KeepRecentTokens: DefaultCompactionKeepRecentToks,
			},
		},
		Providers: map[string]ProviderConfig{
			"ollama": {
				Type:         "openai",
				BaseURL:      defaultOllamaBaseURL,
				APIKey:       "",
				AutoDiscover: true,
			},
		},
		Models: map[string]ModelConfig{},
		Tools: ToolsConfig{
			Bash: BashToolConfig{
				DefaultTimeoutSec:  defaultBashTimeoutSec,
				MaxTimeoutSec:      defaultBashMaxTimeoutSec,
				SpillRetentionDays: defaultSpillRetentionDays,
			},
		},
	}
}

// NormalizeAndValidate fills default values and validates config invariants.
func NormalizeAndValidate(cfg *Config) error {
	if cfg.Version == 0 {
		cfg.Version = 1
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
		cfg.Agent.Compaction.ReserveTokens = DefaultCompactionReserveTokens
	}
	if cfg.Agent.Compaction.KeepRecentTokens < 0 {
		return fmt.Errorf("agent.compaction.keep_recent_tokens must be >= 0")
	}
	if cfg.Agent.Compaction.KeepRecentTokens == 0 {
		cfg.Agent.Compaction.KeepRecentTokens = DefaultCompactionKeepRecentToks
	}
	if cfg.Tools.Bash.DefaultTimeoutSec <= 0 {
		cfg.Tools.Bash.DefaultTimeoutSec = defaultBashTimeoutSec
	}
	if cfg.Tools.Bash.MaxTimeoutSec <= 0 {
		cfg.Tools.Bash.MaxTimeoutSec = defaultBashMaxTimeoutSec
	}
	if cfg.Tools.Bash.SpillRetentionDays <= 0 {
		cfg.Tools.Bash.SpillRetentionDays = defaultSpillRetentionDays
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
			p.Type = "openai"
		}
		if p.Type != "openai" {
			return fmt.Errorf("provider %q has unsupported type %q (only \"openai\" is supported)", name, p.Type)
		}
		p.BaseURL = strings.TrimSpace(p.BaseURL)
		if p.BaseURL == "" {
			return fmt.Errorf("provider %q is missing base_url", name)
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
		if _, ok := cfg.Models[ref]; ok {
			return nil
		}
		prov, modelID, hasSlash := strings.Cut(ref, "/")
		if !hasSlash || modelID == "" {
			return fmt.Errorf("%s %q is not defined in models and is not in <provider>/<model> format", field, ref)
		}
		if _, ok := cfg.Providers[prov]; !ok {
			return fmt.Errorf("%s %q references unknown provider %q", field, ref, prov)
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

	return nil
}

// ResolveAPIKey expands "$VAR" or "${VAR}" references via os.Getenv,
// otherwise returning raw verbatim.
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

// EnsureConfig creates config.json with DefaultConfig() if missing,
// then loads and validates the configuration.
// It returns (cfg, created, err).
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
	if err := NormalizeAndValidate(&cfg); err != nil {
		return Config{}, false, err
	}
	if err := writeConfigAtomic(cfgPath, cfg); err != nil {
		return Config{}, false, err
	}
	return cfg, true, nil
}

// LoadConfig reads, parses, normalizes, and validates config.json.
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
	if err := NormalizeAndValidate(&cfg); err != nil {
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

// ConfigManager watches config.json via stat checks and hot-reloads valid updates.
type ConfigManager struct {
	path        string
	initialAddr string

	mu      sync.RWMutex
	cfg     Config
	gen     uint64
	modTime time.Time
	size    int64
}

// NewConfigManager creates a ConfigManager initialized with initial.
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

// Current returns the active Config, reloading from disk if the file changed.
// On parse/validation error, it logs a warning and retains the previous valid Config.
func (m *ConfigManager) Current() Config {
	info, err := os.Stat(m.path)
	if err == nil {
		m.mu.RLock()
		unchanged := info.ModTime().Equal(m.modTime) && info.Size() == m.size
		if unchanged {
			cfg := cloneConfig(m.cfg)
			m.mu.RUnlock()
			return cfg
		}
		m.mu.RUnlock()

		m.mu.Lock()
		defer m.mu.Unlock()

		// Re-check under write lock.
		if info.ModTime().Equal(m.modTime) && info.Size() == m.size {
			return cloneConfig(m.cfg)
		}
		m.modTime = info.ModTime()
		m.size = info.Size()

		nextCfg, loadErr := loadConfigFile(m.path)
		if loadErr != nil {
			log.Printf("config reload failed (keeping previous config): %v", loadErr)
			return cloneConfig(m.cfg)
		}
		if nextCfg.Server.Addr != m.initialAddr {
			log.Printf("config reloaded: server.addr changed (%q -> %q); restart required to apply new listen address", m.initialAddr, nextCfg.Server.Addr)
		} else {
			log.Printf("config reloaded from %s", m.path)
		}
		m.cfg = nextCfg
		m.gen++
		return cloneConfig(m.cfg)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneConfig(m.cfg)
}

// Generation returns the monotonically increasing reload generation counter.
func (m *ConfigManager) Generation() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.gen
}

// CurrentWithGeneration checks for reload and returns both Config and its generation.
func (m *ConfigManager) CurrentWithGeneration() (Config, uint64) {
	cfg := m.Current()
	m.mu.RLock()
	gen := m.gen
	m.mu.RUnlock()
	return cfg, gen
}

// UpdateModelContextWindow sets context_window for modelKey in config.json and persists it atomically.
// If modelKey is in <provider>/<model> form for a known provider and not yet defined in models,
// an explicit model entry is created.
func (m *ConfigManager) UpdateModelContextWindow(modelKey string, contextWindow int) (Config, error) {
	key := strings.TrimSpace(modelKey)
	if key == "" {
		return Config{}, fmt.Errorf("model is required")
	}
	if contextWindow < 0 {
		return Config{}, fmt.Errorf("context_window must be >= 0")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cfg := cloneConfig(m.cfg)
	if cfg.Models == nil {
		cfg.Models = map[string]ModelConfig{}
	}

	if mc, ok := cfg.Models[key]; ok {
		mc.ContextWindow = contextWindow
		cfg.Models[key] = mc
	} else if prov, modelID, hasSlash := strings.Cut(key, "/"); hasSlash && modelID != "" {
		if _, exists := cfg.Providers[prov]; !exists {
			return Config{}, fmt.Errorf("unknown provider %q in model %q", prov, key)
		}
		cfg.Models[key] = ModelConfig{
			Provider:      prov,
			Model:         modelID,
			ContextWindow: contextWindow,
		}
	} else {
		return Config{}, fmt.Errorf("unknown model %q", key)
	}

	if err := NormalizeAndValidate(&cfg); err != nil {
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
	if in.Providers != nil {
		out.Providers = make(map[string]ProviderConfig, len(in.Providers))
		for k, v := range in.Providers {
			out.Providers[k] = v
		}
	}
	if in.Models != nil {
		out.Models = make(map[string]ModelConfig, len(in.Models))
		for k, v := range in.Models {
			out.Models[k] = v
		}
	}
	return out
}
