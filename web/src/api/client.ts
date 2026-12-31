import type {
  AgentEvent,
  AgentUpdateBody,
  CompactionEntry,
  Config,
  ModelCreateBody,
  ModelUpdateBody,
  OAuthLoginStart,
  OAuthLoginStatus,
  ProviderCreateBody,
  ProviderQuota,
  ProviderTestBody,
  ProviderTestResult,
  ProviderUpdateBody,
  ServerUpdateBody,
  SessionDetail,
  SessionSummary,
  SettingsErrorBody,
  SettingsErrorCode,
  SettingsSnapshot,
  ToolsUpdateBody,
} from '../state/types';

type HttpMethod = 'GET' | 'POST' | 'PATCH' | 'DELETE';

interface RequestOptions {
  method?: HttpMethod;
  body?: unknown;
  signal?: AbortSignal;
  toleratedStatus?: number;
}

interface SessionPatch {
  title?: string;
  model?: string;
  shell?: string;
}

async function request(
  url: string,
  failure: string,
  options: RequestOptions = {},
): Promise<Response> {
  const { method = 'GET', body, signal, toleratedStatus } = options;
  const res = await fetch(url, {
    method,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  });
  if (res.ok || res.status === toleratedStatus) return res;
  const detail = (await res.text()).trim();
  throw new Error(`HTTP ${res.status}: ${detail || failure}`);
}

async function requestJson<T>(url: string, failure: string, options?: RequestOptions): Promise<T> {
  const res = await request(url, failure, options);
  return res.json() as Promise<T>;
}

function sessionUrl(sessionId: string, suffix = ''): string {
  return `/api/sessions/${encodeURIComponent(sessionId)}${suffix}`;
}

export function fetchConfig(refresh = false): Promise<Config> {
  const url = refresh ? '/api/config?refresh=1' : '/api/config';
  return requestJson<Config>(url, 'failed to load config');
}

export function fetchProviderQuotas(
  refresh = false,
  signal?: AbortSignal,
): Promise<ProviderQuota[]> {
  const url = refresh ? '/api/quotas?refresh=1' : '/api/quotas';
  return requestJson<ProviderQuota[]>(url, 'failed to load provider quotas', { signal });
}

export function listSessions(signal?: AbortSignal): Promise<SessionSummary[]> {
  return requestJson<SessionSummary[]>('/api/sessions', 'failed to load sessions', { signal });
}

export function createSession(model?: string): Promise<SessionDetail> {
  return requestJson<SessionDetail>('/api/sessions', 'failed to create session', {
    method: 'POST',
    body: model ? { model } : {},
  });
}

export function getSession(sessionId: string, signal?: AbortSignal): Promise<SessionDetail> {
  return requestJson<SessionDetail>(sessionUrl(sessionId), 'failed to load session', { signal });
}

export function patchSession(sessionId: string, patch: SessionPatch): Promise<SessionSummary> {
  return requestJson<SessionSummary>(sessionUrl(sessionId), 'failed to update session', {
    method: 'PATCH',
    body: patch,
  });
}

export async function deleteSession(sessionId: string): Promise<void> {
  await request(sessionUrl(sessionId), 'failed to delete session', {
    method: 'DELETE',
    toleratedStatus: 404,
  });
}

interface CancelResult {
  cancelled?: boolean;
}

export async function cancelSession(sessionId: string): Promise<boolean> {
  const result = await requestJson<CancelResult>(
    sessionUrl(sessionId, '/cancel'),
    'failed to cancel the run',
    { method: 'POST' },
  );
  return result.cancelled === true;
}

export function compactSession(
  sessionId: string,
  instructions?: string,
  signal?: AbortSignal,
): Promise<CompactionEntry> {
  return requestJson<CompactionEntry>(
    sessionUrl(sessionId, '/compact'),
    'failed to compact session',
    { method: 'POST', body: instructions ? { instructions } : {}, signal },
  );
}

const SETTINGS_ERROR_CODES: SettingsErrorCode[] = [
  'revision_conflict',
  'in_use',
  'validation_failed',
  'not_found',
  'auth_failed',
];

export class SettingsApiError extends Error {
  readonly code: SettingsErrorCode;
  readonly field?: string;
  readonly usedBy?: string[];

  constructor(body: SettingsErrorBody) {
    super(body.message);
    this.name = 'SettingsApiError';
    this.code = body.code;
    this.field = body.field;
    this.usedBy = body.used_by;
  }
}

function isSettingsErrorBody(value: unknown): value is SettingsErrorBody {
  if (!value || typeof value !== 'object') return false;
  const body = value as Record<string, unknown>;
  const validCode =
    typeof body.code === 'string' &&
    SETTINGS_ERROR_CODES.includes(body.code as SettingsErrorCode);
  const validField = body.field === undefined || typeof body.field === 'string';
  const validUsedBy =
    body.used_by === undefined ||
    (Array.isArray(body.used_by) && body.used_by.every((item) => typeof item === 'string'));
  return validCode && validField && validUsedBy && typeof body.message === 'string';
}

async function settingsError(res: Response, failure: string): Promise<never> {
  const text = (await res.text()).trim();
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    parsed = null;
  }
  if (isSettingsErrorBody(parsed)) throw new SettingsApiError(parsed);
  throw new Error(`HTTP ${res.status}: ${text || failure}`);
}

function providerSettingsUrl(name: string): string {
  return `/api/settings/providers/${encodeURIComponent(name)}`;
}

async function settingsRequest<T>(
  url: string,
  failure: string,
  method: HttpMethod = 'GET',
  body?: unknown,
): Promise<T> {
  const res = await fetch(url, {
    method,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    cache: method === 'GET' ? 'no-store' : undefined,
  });
  if (!res.ok) return settingsError(res, failure);
  return res.json() as Promise<T>;
}

async function settingsRequestNoContent(
  url: string,
  failure: string,
  method: HttpMethod,
): Promise<void> {
  const res = await fetch(url, { method });
  if (!res.ok) return settingsError(res, failure);
}

export function fetchSettings(): Promise<SettingsSnapshot> {
  return settingsRequest<SettingsSnapshot>('/api/settings', 'failed to load settings');
}

export function createProvider(body: ProviderCreateBody): Promise<SettingsSnapshot> {
  return settingsRequest('/api/settings/providers', 'failed to create provider', 'POST', body);
}

export function updateProvider(name: string, body: ProviderUpdateBody): Promise<SettingsSnapshot> {
  return settingsRequest(providerSettingsUrl(name), 'failed to update provider', 'PATCH', body);
}

export function deleteProvider(name: string, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(
    `${providerSettingsUrl(name)}?base_revision=${baseRevision}`,
    'failed to delete provider',
    'DELETE',
  );
}

export function testProvider(body: ProviderTestBody): Promise<ProviderTestResult> {
  return settingsRequest('/api/settings/providers/test', 'failed to test provider', 'POST', body);
}

export function discoverProvider(name: string): Promise<ProviderTestResult> {
  return settingsRequest(`${providerSettingsUrl(name)}/discover`, 'failed to discover models', 'POST');
}

export function startProviderOAuth(name: string): Promise<OAuthLoginStart> {
  return settingsRequest(
    `${providerSettingsUrl(name)}/oauth/device`,
    'failed to start OpenCode sign-in',
    'POST',
  );
}

export function pollProviderOAuth(name: string, loginId: string): Promise<OAuthLoginStatus> {
  return settingsRequest(
    `${providerSettingsUrl(name)}/oauth/device/${encodeURIComponent(loginId)}`,
    'failed to check OpenCode sign-in',
  );
}

export function selectProviderOAuthOrg(
  name: string,
  loginId: string,
  orgId: string,
): Promise<SettingsSnapshot> {
  return settingsRequest(
    `${providerSettingsUrl(name)}/oauth/device/${encodeURIComponent(loginId)}/org`,
    'failed to select OpenCode organization',
    'POST',
    { org_id: orgId },
  );
}

export function cancelProviderOAuth(name: string, loginId: string): Promise<void> {
  return settingsRequestNoContent(
    `${providerSettingsUrl(name)}/oauth/device/${encodeURIComponent(loginId)}`,
    'failed to cancel OpenCode sign-in',
    'DELETE',
  );
}

export function signOutProviderOAuth(name: string, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(
    `${providerSettingsUrl(name)}/oauth?base_revision=${baseRevision}`,
    'failed to sign out of OpenCode',
    'DELETE',
  );
}

export function createModelAlias(body: ModelCreateBody): Promise<SettingsSnapshot> {
  return settingsRequest('/api/settings/models', 'failed to create model alias', 'POST', body);
}

export function updateModelAlias(alias: string, body: ModelUpdateBody): Promise<SettingsSnapshot> {
  return settingsRequest(
    `/api/settings/models/${encodeURIComponent(alias)}`,
    'failed to update model alias',
    'PATCH',
    body,
  );
}

export function deleteModelAlias(alias: string, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(
    `/api/settings/models/${encodeURIComponent(alias)}?base_revision=${baseRevision}`,
    'failed to delete model alias',
    'DELETE',
  );
}

export function updateModelContextWindow(
  model: string,
  contextWindow: number,
  baseRevision: number,
): Promise<SettingsSnapshot> {
  return settingsRequest('/api/settings/model-context', 'failed to update model context window', 'PATCH', {
    base_revision: baseRevision,
    model,
    context_window: contextWindow,
  });
}

export function updateAgentSettings(body: AgentUpdateBody): Promise<SettingsSnapshot> {
  return settingsRequest('/api/settings/agent', 'failed to update agent settings', 'PATCH', body);
}

export function updateToolsSettings(body: ToolsUpdateBody): Promise<SettingsSnapshot> {
  return settingsRequest('/api/settings/tools', 'failed to update tools settings', 'PATCH', body);
}

export function updateServerSettings(body: ServerUpdateBody): Promise<SettingsSnapshot> {
  return settingsRequest('/api/settings/server', 'failed to update server settings', 'PATCH', body);
}

export async function streamChat(
  sessionId: string,
  message: string,
  onEvent: (ev: AgentEvent) => void,
  signal?: AbortSignal,
): Promise<void> {
  const res = await request(sessionUrl(sessionId, '/chat'), 'failed to send the message', {
    method: 'POST',
    body: { message },
    signal,
  });
  if (!res.body) {
    throw new Error('Response body is empty');
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  let finished = false;

  const dispatchBlock = (block: string) => {
    const dataLines: string[] = [];
    for (const rawLine of block.split(/\r?\n/)) {
      if (rawLine.startsWith('data:')) {
        const val = rawLine.slice(5);
        dataLines.push(val.startsWith(' ') ? val.slice(1) : val);
      }
    }
    if (dataLines.length === 0) return;
    const payload = dataLines.join('\n').trim();
    if (!payload) return;
    let event: AgentEvent;
    try {
      event = JSON.parse(payload) as AgentEvent;
    } catch {
      throw new Error(`Malformed server event: ${payload.slice(0, 200)}`);
    }
    if (event.type === 'done' || event.type === 'error') finished = true;
    onEvent(event);
  };

  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });

      let sepIndex = buffer.search(/\r?\n\r?\n/);
      while (sepIndex !== -1) {
        const sepMatch = buffer.slice(sepIndex).match(/^\r?\n\r?\n/);
        const sepLen = sepMatch ? sepMatch[0].length : 2;
        const block = buffer.slice(0, sepIndex);
        buffer = buffer.slice(sepIndex + sepLen);
        dispatchBlock(block);
        sepIndex = buffer.search(/\r?\n\r?\n/);
      }
    }

    buffer += decoder.decode();
    if (buffer.trim()) {
      dispatchBlock(buffer);
    }
  } finally {
    await reader.cancel().catch(() => undefined);
  }

  if (!finished) {
    throw new Error('Stream closed before the run finished');
  }
}
