import type {
  AgentUpdateBody,
  ModelCreateBody,
  ModelUpdateBody,
  OAuthPollOutcome,
  OAuthStartOutcome,
  ProviderAuthMethod,
  ProviderCreateBody,
  ProviderTestBody,
  ProviderTestResult,
  ProviderType,
  ProviderUpdateBody,
  ServerUpdateBody,
  SettingsChangeKind,
  SettingsMutationFailure,
  SettingsMutationResult,
  SettingsSnapshot,
  ToolsUpdateBody,
} from './types.ts';

export type FieldErrors = Record<string, string>;
export type DraftResult<T> = { ok: true; body: T } | { ok: false; errors: FieldErrors };
export type ApiKeyMode = 'value' | 'env';
export type ApiKeyEditAction = 'keep' | 'replace' | 'clear';

export interface ApiKeyDraft {
  edit: ApiKeyEditAction;
  mode: ApiKeyMode;
  value: string;
  env_var: string;
}

export interface ProviderDraft {
  name: string;
  type: ProviderType;
  auth_method: ProviderAuthMethod;
  base_url: string;
  auto_discover: boolean;
  header_timeout_sec: string;
  chunk_idle_timeout_sec: string;
  api_key: ApiKeyDraft;
}

export interface ModelAliasDraft {
  alias: string;
  name: string;
  provider: string;
  model: string;
  context_window: string;
}

export interface ModelRefDraft {
  select: string;
  custom: string;
}

export interface CompactionDraft {
  enabled: boolean;
  reserve_tokens: string;
  keep_recent_tokens: string;
  model: ModelRefDraft;
}

export interface SubagentsDraft {
  max_depth: string;
}

export interface AgentDraft {
  default_model: ModelRefDraft;
  max_steps: string;
  system_prompt: string;
  append_system_prompt: string;
  compaction: CompactionDraft;
  subagents: SubagentsDraft;
}

export interface ToolsDraft {
  default_timeout_sec: string;
  max_timeout_sec: string;
  spill_retention_days: string;
}

export type DeleteBlockerAction = 'models' | 'agent';

export interface DeleteBlocker {
  title: string;
  message: string;
  actions: DeleteBlockerAction[];
}

export type SettingsTestOutcome =
  | { ok: true; result: ProviderTestResult }
  | { ok: false; failure: SettingsMutationFailure };

export interface SettingsActions {
  testProvider: (body: ProviderTestBody) => Promise<SettingsTestOutcome>;
  discoverProvider: (name: string) => Promise<ProviderTestResult>;
  createProvider: (body: ProviderCreateBody, baseRevision: number) => Promise<SettingsMutationResult>;
  updateProvider: (name: string, body: ProviderUpdateBody, baseRevision: number) => Promise<SettingsMutationResult>;
  deleteProvider: (name: string, baseRevision: number) => Promise<SettingsMutationResult>;
  startProviderOAuth: (name: string) => Promise<OAuthStartOutcome>;
  pollProviderOAuth: (name: string, loginId: string) => Promise<OAuthPollOutcome>;
  selectProviderOAuthOrg: (name: string, loginId: string, orgId: string) => Promise<SettingsMutationResult>;
  cancelProviderOAuth: (name: string, loginId: string) => Promise<SettingsMutationFailure | null>;
  signOutProviderOAuth: (name: string, baseRevision: number) => Promise<SettingsMutationResult>;
  createModel: (body: ModelCreateBody, baseRevision: number) => Promise<SettingsMutationResult>;
  updateModel: (alias: string, body: ModelUpdateBody, baseRevision: number) => Promise<SettingsMutationResult>;
  deleteModel: (alias: string, baseRevision: number) => Promise<SettingsMutationResult>;
  saveAgent: (body: AgentUpdateBody, baseRevision: number) => Promise<SettingsMutationResult>;
  saveTools: (body: ToolsUpdateBody, baseRevision: number) => Promise<SettingsMutationResult>;
  saveServer: (body: ServerUpdateBody, baseRevision: number) => Promise<SettingsMutationResult>;
}

export interface SettingsState {
  snapshot: SettingsSnapshot | null;
  status: 'idle' | 'loading' | 'ready' | 'error';
  error: string | null;
  stale: boolean;
  pending: boolean;
  pendingKind: SettingsChangeKind | null;
  resetKey: number;
  actions: SettingsActions;
  load: () => Promise<void>;
}
