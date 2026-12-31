import type {
  AgentEvent,
  CompactionEntry,
  Config,
  ProviderQuota,
  SessionDetail,
  SessionSummary,
} from '../state/types';

type HttpMethod = 'GET' | 'POST' | 'PATCH' | 'DELETE';

interface RequestOptions {
  method?: HttpMethod;
  body?: unknown;
  signal?: AbortSignal;
  toleratedStatus?: number;
}

interface ModelContextWindow {
  model: string;
  context_window: number;
  context_window_default: boolean;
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

export function updateModelContextWindow(
  model: string,
  contextWindow: number,
): Promise<ModelContextWindow> {
  return requestJson<ModelContextWindow>(
    '/api/config/models',
    'failed to update model config',
    { method: 'PATCH', body: { model, context_window: contextWindow } },
  );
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
