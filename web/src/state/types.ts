export interface ModelOption {
  id: string;
  name: string;
  provider: string;
  model: string;
  context_window: number;
  context_window_default?: boolean;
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

export type SubagentResultStatus = 'completed' | 'failed' | 'canceled' | 'interrupted';

export interface SubagentResult {
  task_id: string;
  agent?: string;
  title?: string;
  status: SubagentResultStatus;
  content?: string;
  output_bytes?: number;
  truncated?: boolean;
}

export interface StoredMessage {
  role?: 'system' | 'user' | 'assistant' | 'tool';
  content?: string;
  reasoning?: string;
  tool_calls?: StoredToolCall[];
  tool_call_id?: string;
  tool_name?: string;
  subagent_result?: SubagentResult;
  is_error?: boolean;
  duration_ms?: number;
  usage?: Usage;
  ts?: string;
}

export type TurnState = 'queued' | 'running' | 'completed' | 'failed' | 'canceled' | 'interrupted';

export interface TurnToolInFlight {
  tool?: string;
  arguments?: string;
  started_at?: string;
}

export interface TurnView {
  id: string;
  kind: string;
  state: TurnState;
  input?: string;
  step?: number;
  max_steps?: number;
  activity?: string;
  latest?: string;
  in_flight?: TurnToolInFlight;
  trace?: unknown[];
  error?: string;
  started_at?: string;
  ended_at?: string;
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
  active_turn?: TurnView;
  queued_turns?: TurnView[];
  last_turn?: TurnView;
  messages: StoredMessage[];
  compactions?: CompactionEntry[];
}

export type SessionEvent =
  | { type: 'snapshot'; session: SessionDetail }
  | { type: 'turn'; turn: TurnView; messages?: StoredMessage[] }
  | { type: 'agent'; turn?: TurnView; event: AgentEvent }
  | { type: 'records'; messages?: StoredMessage[]; compaction?: CompactionEntry };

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
  status?: SubagentResultStatus;
  outputBytes?: number;
  truncated?: boolean;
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

export interface ToolExpansionState {
  baselineOpen: boolean;
  overrides: Record<string, boolean>;
}

export type ActiveDetailOrigin = 'open' | 'new' | 'create' | 'poll' | 'snapshot';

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
  onSessionSynced: (detail: SessionDetail) => void;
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

export type {
  AgentSettings,
  AgentUpdateBody,
  ApiKeyView,
  CompactionSettings,
  DiscoveredModel,
  ModelAliasSettings,
  ModelContextUpdateBody,
  ModelCreateBody,
  ModelUpdateBody,
  OAuthLoginStart,
  OAuthLoginStatus,
  OAuthOrg,
  OAuthPollOutcome,
  OAuthStartOutcome,
  OAuthView,
  ProviderAuthMethod,
  ProviderCreateBody,
  ProviderSettings,
  ProviderTestBody,
  ProviderTestResult,
  ProviderType,
  ProviderUpdateBody,
  SecretWrite,
  ServerSettings,
  ServerUpdateBody,
  SettingsChangeKind,
  SettingsErrorBody,
  SettingsErrorCode,
  SettingsMutationFailure,
  SettingsMutationResult,
  SettingsSection,
  SettingsSnapshot,
  ShellSettings,
  SubagentsSettings,
  ToolsSettings,
  ToolsUpdateBody,
} from './settingsTypes.ts';
