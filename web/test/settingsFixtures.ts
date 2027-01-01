import type {
  AgentSettings,
  ModelAliasSettings,
  OAuthLoginStart,
  ProviderSettings,
  ServerSettings,
  SettingsSnapshot,
  ToolsSettings,
} from '../src/state/settingsTypes.ts';

export function provider(overrides: Partial<ProviderSettings> = {}): ProviderSettings {
  return {
    name: 'one',
    type: 'openai',
    auth_method: 'api_key',
    base_url: 'http://localhost:11434/v1',
    auto_discover: true,
    header_timeout_sec: 0,
    chunk_idle_timeout_sec: 30,
    api_key: { configured: true, source: 'inline' },
    model_aliases: [],
    referenced_by: [],
    session_count: 0,
    ...overrides,
  };
}

export function model(overrides: Partial<ModelAliasSettings> = {}): ModelAliasSettings {
  return {
    alias: 'fast',
    provider: 'one',
    model: 'gpt-4o-mini',
    name: '',
    context_window: 0,
    effective_context_window: 128000,
    referenced_by: [],
    session_count: 0,
    ...overrides,
  };
}

export function agent(overrides: Partial<AgentSettings> = {}): AgentSettings {
  return {
    default_model: '',
    max_steps: 12,
    system_prompt: '',
    append_system_prompt: '',
    compaction: { enabled: true, reserve_tokens: 16384, keep_recent_tokens: 20000, model: '' },
    subagents: { max_depth: 1 },
    ...overrides,
  };
}

export function tools(): ToolsSettings {
  return { shell: { default_timeout_sec: 120, max_timeout_sec: 600, spill_retention_days: 7 } };
}

export function server(overrides: Partial<ServerSettings> = {}): ServerSettings {
  return { addr: '127.0.0.1:8080', active_addr: '127.0.0.1:8080', restart_required: false, ...overrides };
}

export function settingsSnapshot(
  revision: number,
  overrides: Partial<SettingsSnapshot> = {},
): SettingsSnapshot {
  return {
    revision,
    server: server(),
    providers: [provider()],
    models: [model()],
    agent: agent(),
    tools: tools(),
    ...overrides,
  };
}

export const oauthLogin: OAuthLoginStart = {
  login_id: 'l1',
  user_code: 'ABCD',
  verification_uri: 'https://verify.test',
  verification_uri_complete: 'https://verify.test?code=ABCD',
  expires_in: 60,
  interval: 5,
};
