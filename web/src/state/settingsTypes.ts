export type SettingsSection = 'providers' | 'models' | 'agent' | 'tools' | 'server';
export type ProviderType = 'openai' | 'opencode-go';
export type ProviderAuthMethod = 'api_key' | 'oauth';
export type SettingsErrorCode =
  | 'revision_conflict' | 'in_use' | 'validation_failed' | 'not_found' | 'auth_failed';
export type SettingsChangeKind = 'provider' | 'model' | 'agent' | 'tools' | 'server';
export type ApiKeyView =
  | { configured: false }
  | { configured: true; source: 'inline' }
  | { configured: true; source: 'env'; env_var: string; env_present: boolean };
export interface OAuthOrg { id: string; name: string; }
export interface OAuthView { signed_in: boolean; org_id?: string; org_name?: string; }
export interface OAuthLoginStart {
  login_id: string; user_code: string; verification_uri: string;
  verification_uri_complete: string; expires_in: number; interval: number;
}
export type OAuthLoginStatus =
  | { status: 'pending'; interval: number }
  | { status: 'choose_org'; orgs: OAuthOrg[] }
  | { status: 'complete'; snapshot: SettingsSnapshot };
export type OAuthStartOutcome =
  | { ok: true; login: OAuthLoginStart }
  | { ok: false; failure: SettingsMutationFailure };
export type OAuthPollOutcome =
  | { ok: true; status: OAuthLoginStatus }
  | { ok: false; failure: SettingsMutationFailure };

export interface ProviderSettings {
  name: string; type: ProviderType; auth_method: ProviderAuthMethod; base_url: string;
  auto_discover: boolean; header_timeout_sec: number; chunk_idle_timeout_sec: number;
  api_key: ApiKeyView; oauth?: OAuthView;
  model_aliases: string[]; referenced_by: string[]; session_count: number;
}

export interface ModelAliasSettings {
  alias: string; provider: string; model: string; name: string;
  context_window: number; effective_context_window: number;
  referenced_by: string[]; session_count: number;
}

export interface ServerSettings { addr: string; active_addr: string; restart_required: boolean; }
export interface CompactionSettings { enabled: boolean; reserve_tokens: number; keep_recent_tokens: number; model: string; }
export interface SubagentsSettings { max_depth: number; }
export interface AgentSettings {
  default_model: string; max_steps: number; system_prompt: string;
  append_system_prompt: string; compaction: CompactionSettings; subagents: SubagentsSettings;
}
export interface ShellSettings { default_timeout_sec: number; max_timeout_sec: number; spill_retention_days: number; }
export interface ToolsSettings { shell: ShellSettings; }
export interface SettingsSnapshot {
  revision: number; server: ServerSettings; providers: ProviderSettings[];
  models: ModelAliasSettings[]; agent: AgentSettings; tools: ToolsSettings;
}

export type SecretWrite = { action: 'keep' } | { action: 'set'; value: string } | { action: 'clear' };
export interface DiscoveredModel { id: string; name?: string; context_window?: number; }
export type ProviderTestResult = { ok: true; models: DiscoveredModel[] } | { ok: false; error: string };
export interface SettingsErrorBody { code: SettingsErrorCode; message: string; field?: string; used_by?: string[]; }
export interface SettingsMutationFailure { message: string; code?: SettingsErrorCode; field?: string; usedBy?: string[]; }
export type SettingsMutationResult =
  | { ok: true; snapshot: SettingsSnapshot }
  | { ok: false; failure: SettingsMutationFailure };

export interface ProviderCreateBody {
  base_revision: number; name: string; type: ProviderType; auth_method: ProviderAuthMethod;
  base_url: string; auto_discover: boolean;
  header_timeout_sec: number; chunk_idle_timeout_sec: number; api_key: SecretWrite | null;
}
export interface ProviderUpdateBody {
  base_revision: number; type: ProviderType; auth_method: ProviderAuthMethod;
  base_url: string; auto_discover: boolean;
  header_timeout_sec: number; chunk_idle_timeout_sec: number; api_key: SecretWrite | null;
}
export interface ProviderTestBody {
  name?: string; type: ProviderType; auth_method: ProviderAuthMethod;
  base_url: string; auto_discover: boolean;
  header_timeout_sec: number; chunk_idle_timeout_sec: number; api_key: SecretWrite | null;
}
export interface ModelCreateBody {
  base_revision: number; alias: string; provider: string; model: string; name: string; context_window: number;
}
export interface ModelUpdateBody {
  base_revision: number; provider: string; model: string; name: string; context_window: number;
}
export interface AgentUpdateBody {
  base_revision: number; default_model: string; max_steps: number;
  system_prompt: string; append_system_prompt: string; compaction: CompactionSettings;
  subagents: SubagentsSettings;
}
export interface ToolsUpdateBody { base_revision: number; shell: ShellSettings; }
export interface ServerUpdateBody { base_revision: number; addr: string; }
export interface ModelContextUpdateBody { base_revision: number; model: string; context_window: number; }
