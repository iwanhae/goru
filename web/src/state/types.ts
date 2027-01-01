import type { QueuedInput, SessionDetail, SubagentResultStatus } from './recordTypes.ts';

export type {
  AcceptedInput,
  AgentEvent,
  CompactRequestRecord,
  CompactionRecord,
  ContextUsageFields,
  MetaRecord,
  ModelRecord,
  QueuedInput,
  Record,
  RunKind,
  RunToolInFlight,
  RunView,
  SessionDetail,
  SessionEvent,
  SessionListRefresh,
  SessionStatus,
  SessionSummary,
  StepFields,
  StoredToolCall,
  SubagentResultRecord,
  SubagentResultStatus,
  SystemMessageRecord,
  ToolCallFields,
  ToolRecord,
  Usage,
  UserRecord,
} from './recordTypes.ts';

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
  isError: boolean;
}

export interface SystemNoticeItem {
  id: string;
  kind: 'notice';
  variant: 'canceled' | 'compact_request';
  text: string;
}

export type TimelineItem =
  | UserItem
  | ThinkingItem
  | AssistantItem
  | ToolItem
  | CompactionItem
  | ErrorItem
  | NotificationItem
  | SystemNoticeItem;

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
  overrides: { [key: string]: boolean };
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
  toolItemIdByCallId: { [key: string]: string };
  contextTokens: number;
  nextSeq: number;
  status: 'running' | 'idle';
  queuedInputs: QueuedInput[];
}

export interface ReduceEventOptions {
  now?: number;
  defaultMaxSteps?: number;
}

export interface ReduceEventResult {
  state: TimelineState;
  contextWindowUpdate?: ContextWindowUpdate;
}
