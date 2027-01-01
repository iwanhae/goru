package store

import (
	"errors"
	"fmt"
	"strings"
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
	ProviderTypeOpenAI                = "openai"
	ProviderTypeOpenCodeGo            = "opencode-go"
	ProviderAuthMethodAPIKey          = "api_key"
	ProviderAuthMethodOAuth           = "oauth"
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
	MaxDepth    int                       `json:"max_depth,omitempty"`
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
	Type                string           `json:"type"`
	BaseURL             string           `json:"base_url"`
	AuthMethod          string           `json:"auth_method,omitempty"`
	APIKey              string           `json:"api_key"`
	OAuth               *OAuthCredential `json:"oauth,omitempty"`
	AutoDiscover        bool             `json:"auto_discover,omitempty"`
	HeaderTimeoutSec    int              `json:"header_timeout_sec,omitempty"`
	ChunkIdleTimeoutSec int              `json:"chunk_idle_timeout_sec,omitempty"`
}

type OAuthCredential struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	OrgID        string    `json:"org_id"`
	OrgName      string    `json:"org_name,omitempty"`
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
	compactionEnabled := true
	return Config{
		Server: ServerConfig{Addr: defaultServerAddr},
		Agent: AgentConfig{
			Compaction: CompactionConfig{
				Enabled:          &compactionEnabled,
				ReserveTokens:    defaultCompactionReserveTokens,
				KeepRecentTokens: defaultCompactionKeepRecentTokens,
			},
			Subagents: SubagentsConfig{
				Concurrency: defaultSubagentConcurrency,
				MaxDepth:    defaultSubagentMaxDepth,
				Agents:      map[string]SubagentConfig{},
			},
		},
		Providers: map[string]ProviderConfig{
			"ollama": {
				Type:         ProviderTypeOpenAI,
				BaseURL:      defaultOllamaBaseURL,
				AuthMethod:   ProviderAuthMethodAPIKey,
				AutoDiscover: true,
			},
		},
		Models: map[string]ModelConfig{},
		Tools: ToolsConfig{
			Shell: ShellToolConfig{
				DefaultTimeoutSec:  defaultShellTimeoutSec,
				MaxTimeoutSec:      defaultShellMaxTimeoutSec,
				SpillRetentionDays: defaultSpillRetentionDays,
			},
		},
	}
}
