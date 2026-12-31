export interface ModelOption {
  id: string;
  name: string;
  provider: string;
  model: string;
  context_window: number;
  context_window_default?: boolean;
  discovered?: boolean;
}

export interface DiscoveryError {
  provider: string;
  error: string;
}

export interface ProviderQuotaWindow {
  key: string;
  label: string;
  used_pct: number;
  limited?: boolean;
  resets_at?: string;
}

export interface ProviderQuotaError {
  code: string;
  message: string;
}

export interface ProviderQuota {
  provider: string;
  windows?: ProviderQuotaWindow[];
  error?: ProviderQuotaError;
}

export interface ProviderQuotaState {
  status: 'idle' | 'loading' | 'ready' | 'error';
  providers: ProviderQuota[];
  error?: string;
}

export interface Config {
  default_model: string;
  workdir: string;
  home_dir?: string;
  tools: string[];
  shells: string[];
  default_shell: string;
  max_steps: number;
  models?: ModelOption[];
  discovery_errors?: DiscoveryError[];
}

export interface ShellOption {
  value: string;
  label: string;
}

export type ConfigLoad =
  | { status: 'pending' }
  | { status: 'ready'; config: Config }
  | { status: 'failed'; error: string };

export type SessionStatus = 'queued' | 'running' | 'idle';

export interface SessionSummary {
  id: string;
  title: string;
  workdir?: string;
  model?: string;
  shell: string;
  created_at: string;
  updated_at: string;
  parent_id?: string;
  agent?: string;
  status?: SessionStatus;
}

export type SessionListRefresh =
  | { ok: true; sessions: SessionSummary[] }
  | { ok: false; reason: string };

export interface StoredToolCall {
  id: string;
  name: string;
  arguments: string;
}

export interface Usage {
  prompt_tokens?: number;
  completion_tokens?: number;
  total_tokens?: number;
}

export interface CompactionEntry {
  id: string;
  trigger: string;
  first_kept_index: number;
  at_message_index: number;
  tokens_before: number;
  summary: string;
  read_files?: string[];
  modified_files?: string[];
  ts?: string;
}

export interface StoredMessage {
  role: 'system' | 'user' | 'assistant' | 'tool';
  content?: string;
  reasoning?: string;
  tool_calls?: StoredToolCall[];
  tool_call_id?: string;
  tool_name?: string;
  kind?: string;
  is_error?: boolean;
  duration_ms?: number;
  usage?: Usage;
  ts?: string;
}

export interface SessionDetail {
  id: string;
  title: string;
  workdir?: string;
  model?: string;
  shell: string;
  context_window: number;
  context_window_default?: boolean;
  created_at: string;
  updated_at: string;
  parent_id?: string;
  agent?: string;
  status?: SessionStatus;
  messages: StoredMessage[];
  compactions?: CompactionEntry[];
}

interface StepFields {
  step?: number;
  max_steps?: number;
}

interface ToolCallFields {
  tool_call_id?: string;
  tool_name?: string;
}

interface ContextUsageFields {
  usage?: Usage;
  context_tokens?: number;
  context_window?: number;
  context_window_default?: boolean;
}

export type AgentEvent =
  | ({ type: 'step_start' } & StepFields)
  | ({ type: 'reasoning_delta' | 'assistant_delta'; text?: string })
  | ({ type: 'tool_call'; arguments?: string } & ToolCallFields)
  | ({ type: 'tool_output_delta'; output?: string } & ToolCallFields)
  | ({
      type: 'tool_result';
      output?: string;
      is_error?: boolean;
      duration_ms?: number;
    } & ToolCallFields)
  | ({ type: 'usage' } & ContextUsageFields)
  | { type: 'compaction_start' }
  | { type: 'compaction_end'; compaction?: CompactionEntry }
  | { type: 'done' }
  | { type: 'error'; error?: string };

interface UserItem {
  id: string;
  kind: 'user';
  text: string;
}

export interface ActiveThinkingItem {
  id: string;
  kind: 'thinking';
  text: string;
  active: true;
  startedAt: number;
}

export interface ClosedThinkingItem {
  id: string;
  kind: 'thinking';
  text: string;
  active: false;
  startedAt: number;
  endedAt: number;
}

export type ThinkingItem = ActiveThinkingItem | ClosedThinkingItem;

interface AssistantItem {
  id: string;
  kind: 'assistant';
  text: string;
  streaming: boolean;
}

export interface ToolItem {
  id: string;
  kind: 'tool';
  toolCallId: string;
  toolName: string;
  arguments: string;
  output: string;
  status: 'running' | 'ok' | 'error';
  durationMs?: number;
  startedAt: number;
}

export interface CompactionItem {
  id: string;
  kind: 'compaction';
  trigger: string;
  tokensBefore: number;
  summary: string;
  readFiles?: string[];
  modifiedFiles?: string[];
}

interface ErrorItem {
  id: string;
  kind: 'error';
  text: string;
}

export interface NotificationItem {
  id: string;
  kind: 'notification';
  text: string;
  childId?: string;
  agent?: string;
  title?: string;
  isError: boolean;
}

export type TimelineItem =
  | UserItem
  | ThinkingItem
  | AssistantItem
  | ToolItem
  | CompactionItem
  | ErrorItem
  | NotificationItem;

export interface RunStatus {
  step: number;
  maxSteps: number;
  phase: 'model' | 'tool' | 'compact';
  toolName?: string;
  startedAt: number;
}

export type ThemeMode = 'system' | 'light' | 'dark';

export interface GlobalExpandState {
  version: number;
  open: boolean;
}

export interface ContextWindowUpdate {
  contextWindow: number;
  isDefault: boolean;
}

export interface WorkspaceAlert {
  id: number;
  message: string;
}

export interface UseWorkspaceCallbacks {
  onSessionLoaded: (detail: SessionDetail) => void;
  onSessionReset: () => void;
  onWorkspaceError: (message: string) => void;
  onMobileCloseSidebar: () => void;
}

export interface TimelineState {
  items: TimelineItem[];
  runStatus: RunStatus | null;
  activeThinkingId: string | null;
  activeAssistantId: string | null;
  toolItemIdByCallId: Record<string, string>;
  contextTokens: number;
  nextSeq: number;
}

export interface ReduceEventOptions {
  now?: number;
  defaultMaxSteps?: number;
}

export interface ReduceEventResult {
  state: TimelineState;
  contextWindowUpdate?: ContextWindowUpdate;
}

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
export interface AgentSettings {
  default_model: string; max_steps: number; system_prompt: string;
  append_system_prompt: string; compaction: CompactionSettings;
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
}
export interface ToolsUpdateBody { base_revision: number; shell: ShellSettings; }
export interface ServerUpdateBody { base_revision: number; addr: string; }
export interface ModelContextUpdateBody { base_revision: number; model: string; context_window: number; }
