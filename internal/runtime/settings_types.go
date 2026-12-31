package runtime

import "encoding/json"

const (
	SettingsCodeRevisionConflict = "revision_conflict"
	SettingsCodeInUse            = "in_use"
	SettingsCodeValidationFailed = "validation_failed"
	SettingsCodeNotFound         = "not_found"
	SettingsCodeAuthFailed       = "auth_failed"
)

type SettingsError struct {
	Code    string
	Message string
	Field   string
	UsedBy  []string
}

func (e *SettingsError) Error() string {
	return e.Message
}

type SettingsErrorBody struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Field   string   `json:"field,omitempty"`
	UsedBy  []string `json:"used_by,omitempty"`
}

type ApiKeyView struct {
	Configured bool   `json:"configured"`
	Source     string `json:"source,omitempty"`
	EnvVar     string `json:"env_var,omitempty"`
	EnvPresent *bool  `json:"env_present,omitempty"`
}

type OAuthSettings struct {
	SignedIn bool   `json:"signed_in"`
	OrgID    string `json:"org_id,omitempty"`
	OrgName  string `json:"org_name,omitempty"`
}

type ProviderSettings struct {
	Name                string         `json:"name"`
	Type                string         `json:"type"`
	BaseURL             string         `json:"base_url"`
	AuthMethod          string         `json:"auth_method"`
	OAuth               *OAuthSettings `json:"oauth,omitempty"`
	AutoDiscover        bool           `json:"auto_discover"`
	HeaderTimeoutSec    int            `json:"header_timeout_sec"`
	ChunkIdleTimeoutSec int            `json:"chunk_idle_timeout_sec"`
	APIKey              ApiKeyView     `json:"api_key"`
	ModelAliases        []string       `json:"model_aliases"`
	ReferencedBy        []string       `json:"referenced_by"`
	SessionCount        int            `json:"session_count"`
}

type ModelAliasSettings struct {
	Alias                  string   `json:"alias"`
	Provider               string   `json:"provider"`
	Model                  string   `json:"model"`
	Name                   string   `json:"name"`
	ContextWindow          int      `json:"context_window"`
	EffectiveContextWindow int      `json:"effective_context_window"`
	ReferencedBy           []string `json:"referenced_by"`
	SessionCount           int      `json:"session_count"`
}

type SettingsSnapshot struct {
	Revision  uint64               `json:"revision"`
	Server    ServerSettings       `json:"server"`
	Providers []ProviderSettings   `json:"providers"`
	Models    []ModelAliasSettings `json:"models"`
	Agent     AgentSettings        `json:"agent"`
	Tools     ToolsSettings        `json:"tools"`
}

type ServerSettings struct {
	Addr            string `json:"addr"`
	ActiveAddr      string `json:"active_addr"`
	RestartRequired bool   `json:"restart_required"`
}

type AgentSettings struct {
	DefaultModel       string             `json:"default_model"`
	MaxSteps           int                `json:"max_steps"`
	SystemPrompt       string             `json:"system_prompt"`
	AppendSystemPrompt string             `json:"append_system_prompt"`
	Compaction         CompactionSettings `json:"compaction"`
	Subagents          SubagentsSettings  `json:"subagents"`
}

type SubagentsSettings struct {
	MaxDepth int `json:"max_depth"`
}

type CompactionSettings struct {
	Enabled          bool   `json:"enabled"`
	ReserveTokens    int    `json:"reserve_tokens"`
	KeepRecentTokens int    `json:"keep_recent_tokens"`
	Model            string `json:"model"`
}

type ToolsSettings struct {
	Shell ShellSettings `json:"shell"`
}

type ShellSettings struct {
	DefaultTimeoutSec  int `json:"default_timeout_sec"`
	MaxTimeoutSec      int `json:"max_timeout_sec"`
	SpillRetentionDays int `json:"spill_retention_days"`
}

type SecretWrite struct {
	action string
	value  string
}

func (s *SecretWrite) UnmarshalJSON(data []byte) error {
	var payload struct {
		Action string `json:"action"`
		Value  string `json:"value"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return err
	}
	s.action = payload.Action
	s.value = payload.Value
	return nil
}

func (s SecretWrite) MarshalJSON() ([]byte, error) {
	return []byte("{}"), nil
}

type DiscoveredModel struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
}

type ProviderTestResult struct {
	OK     bool
	Models []DiscoveredModel
	Error  string
}

func (r ProviderTestResult) MarshalJSON() ([]byte, error) {
	if r.OK {
		models := r.Models
		if models == nil {
			models = []DiscoveredModel{}
		}
		return json.Marshal(struct {
			OK     bool              `json:"ok"`
			Models []DiscoveredModel `json:"models"`
		}{OK: true, Models: models})
	}
	return json.Marshal(struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}{OK: false, Error: r.Error})
}

type ProviderCreateRequest struct {
	BaseRevision        *uint64      `json:"base_revision"`
	Name                string       `json:"name"`
	Type                string       `json:"type"`
	BaseURL             string       `json:"base_url"`
	AuthMethod          string       `json:"auth_method"`
	AutoDiscover        bool         `json:"auto_discover"`
	HeaderTimeoutSec    int          `json:"header_timeout_sec"`
	ChunkIdleTimeoutSec int          `json:"chunk_idle_timeout_sec"`
	APIKey              *SecretWrite `json:"api_key"`
}

type ProviderUpdateRequest struct {
	BaseRevision        *uint64      `json:"base_revision"`
	Type                string       `json:"type"`
	BaseURL             string       `json:"base_url"`
	AuthMethod          string       `json:"auth_method"`
	AutoDiscover        bool         `json:"auto_discover"`
	HeaderTimeoutSec    int          `json:"header_timeout_sec"`
	ChunkIdleTimeoutSec int          `json:"chunk_idle_timeout_sec"`
	APIKey              *SecretWrite `json:"api_key"`
}

type ProviderTestRequest struct {
	Name                string       `json:"name"`
	Type                string       `json:"type"`
	BaseURL             string       `json:"base_url"`
	AuthMethod          string       `json:"auth_method"`
	AutoDiscover        bool         `json:"auto_discover"`
	HeaderTimeoutSec    int          `json:"header_timeout_sec"`
	ChunkIdleTimeoutSec int          `json:"chunk_idle_timeout_sec"`
	APIKey              *SecretWrite `json:"api_key"`
}

type ModelCreateRequest struct {
	BaseRevision  *uint64 `json:"base_revision"`
	Alias         string  `json:"alias"`
	Provider      string  `json:"provider"`
	Model         string  `json:"model"`
	Name          string  `json:"name"`
	ContextWindow int     `json:"context_window"`
}

type ModelUpdateRequest struct {
	BaseRevision  *uint64 `json:"base_revision"`
	Provider      string  `json:"provider"`
	Model         string  `json:"model"`
	Name          string  `json:"name"`
	ContextWindow int     `json:"context_window"`
}

type ModelContextUpdateRequest struct {
	BaseRevision  *uint64 `json:"base_revision"`
	Model         string  `json:"model"`
	ContextWindow int     `json:"context_window"`
}

type CompactionUpdate struct {
	Enabled          *bool  `json:"enabled"`
	ReserveTokens    int    `json:"reserve_tokens"`
	KeepRecentTokens int    `json:"keep_recent_tokens"`
	Model            string `json:"model"`
}

type AgentUpdateRequest struct {
	BaseRevision       *uint64           `json:"base_revision"`
	DefaultModel       string            `json:"default_model"`
	MaxSteps           int               `json:"max_steps"`
	SystemPrompt       string            `json:"system_prompt"`
	AppendSystemPrompt string            `json:"append_system_prompt"`
	Compaction         CompactionUpdate  `json:"compaction"`
	Subagents          SubagentsSettings `json:"subagents"`
}

type ShellUpdate struct {
	DefaultTimeoutSec  int `json:"default_timeout_sec"`
	MaxTimeoutSec      int `json:"max_timeout_sec"`
	SpillRetentionDays int `json:"spill_retention_days"`
}

type ToolsUpdateRequest struct {
	BaseRevision *uint64     `json:"base_revision"`
	Shell        ShellUpdate `json:"shell"`
}

type ServerUpdateRequest struct {
	BaseRevision *uint64 `json:"base_revision"`
	Addr         string  `json:"addr"`
}

type OAuthLoginStart struct {
	LoginID                 string `json:"login_id"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type OAuthOrg struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type OAuthLoginStatus struct {
	Status   string            `json:"status"`
	Interval int               `json:"interval"`
	Orgs     []OAuthOrg        `json:"orgs,omitempty"`
	Snapshot *SettingsSnapshot `json:"snapshot,omitempty"`
}
