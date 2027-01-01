import type {
  AgentUpdateBody,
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
  SessionEvent,
  SessionSummary,
  SettingsErrorBody,
  SettingsErrorCode,
  SettingsSnapshot,
  ToolsUpdateBody,
  TurnView,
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

export function startCompact(sessionId: string, instructions?: string): Promise<TurnView> {
  return requestJson<TurnView>(sessionUrl(sessionId, '/compact'), 'failed to compact session', {
    method: 'POST',
    body: instructions ? { instructions } : {},
  });
}

export function startChat(sessionId: string, message: string): Promise<TurnView> {
  return requestJson<TurnView>(sessionUrl(sessionId, '/chat'), 'failed to send the message', {
    method: 'POST',
    body: { message },
  });
}

export function subscribeSession(
  sessionId: string,
  onEvent: (event: SessionEvent) => void,
  onError?: (error: Error) => void,
): () => void {
  const source = new EventSource(sessionUrl(sessionId, '/events'));
  source.onmessage = (message) => {
    let event: SessionEvent;
    try {
      event = JSON.parse(message.data) as SessionEvent;
    } catch {
      onError?.(new Error('Malformed session event'));
      return;
    }
    onEvent(event);
  };
  source.onerror = () => {
    onError?.(new Error('Session stream disconnected'));
  };
  return () => source.close();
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

function withRevision(url: string, baseRevision: number): string {
  return `${url}?base_revision=${baseRevision}`;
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

export function createProvider(body: ProviderCreateBody, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(withRevision('/api/settings/providers', baseRevision), 'failed to create provider', 'POST', body);
}

export function updateProvider(name: string, body: ProviderUpdateBody, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(withRevision(providerSettingsUrl(name), baseRevision), 'failed to update provider', 'PATCH', body);
}

export function deleteProvider(name: string, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(withRevision(providerSettingsUrl(name), baseRevision), 'failed to delete provider', 'DELETE');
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
    withRevision(`${providerSettingsUrl(name)}/oauth`, baseRevision),
    'failed to sign out of OpenCode',
    'DELETE',
  );
}

export function createModelAlias(body: ModelCreateBody, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(withRevision('/api/settings/models', baseRevision), 'failed to create model alias', 'POST', body);
}

export function updateModelAlias(alias: string, body: ModelUpdateBody, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(
    withRevision(`/api/settings/models/${encodeURIComponent(alias)}`, baseRevision), 'failed to update model alias', 'PATCH', body,
  );
}

export function deleteModelAlias(alias: string, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(
    withRevision(`/api/settings/models/${encodeURIComponent(alias)}`, baseRevision), 'failed to delete model alias', 'DELETE',
  );
}

export function updateModelContextWindow(
  model: string,
  contextWindow: number,
  baseRevision: number,
): Promise<SettingsSnapshot> {
  return settingsRequest(
    withRevision('/api/settings/model-context', baseRevision),
    'failed to update model context window',
    'PATCH',
    {
      model,
      context_window: contextWindow,
    },
  );
}

export function updateAgentSettings(body: AgentUpdateBody, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(withRevision('/api/settings/agent', baseRevision), 'failed to update agent settings', 'PATCH', body);
}

export function updateToolsSettings(body: ToolsUpdateBody, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(withRevision('/api/settings/tools', baseRevision), 'failed to update tools settings', 'PATCH', body);
}

export function updateServerSettings(body: ServerUpdateBody, baseRevision: number): Promise<SettingsSnapshot> {
  return settingsRequest(withRevision('/api/settings/server', baseRevision), 'failed to update server settings', 'PATCH', body);
}
