import type { AgentEvent, CompactionEntry, Config, SessionDetail, SessionSummary } from '../state/types';

export async function fetchConfig(refresh = false): Promise<Config> {
  const url = refresh ? '/api/config?refresh=1' : '/api/config';
  const res = await fetch(url);
  if (!res.ok) {
    throw new Error(`HTTP ${res.status}: failed to load config`);
  }
  return res.json();
}

export async function listSessions(): Promise<SessionSummary[]> {
  const res = await fetch('/api/sessions');
  if (!res.ok) {
    throw new Error(`HTTP ${res.status}: failed to load sessions`);
  }
  return res.json();
}

export async function createSession(model?: string): Promise<SessionDetail> {
  const res = await fetch('/api/sessions', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(model ? { model } : {}),
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(`HTTP ${res.status}: ${text || 'failed to create session'}`);
  }
  return res.json();
}

export async function getSession(sessionId: string): Promise<SessionDetail> {
  const res = await fetch(`/api/sessions/${encodeURIComponent(sessionId)}`);
  if (!res.ok) {
    throw new Error(`HTTP ${res.status}: failed to load session`);
  }
  return res.json();
}

export async function patchSession(
  sessionId: string,
  patch: { title?: string; model?: string },
): Promise<SessionSummary> {
  const res = await fetch(`/api/sessions/${encodeURIComponent(sessionId)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(patch),
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(`HTTP ${res.status}: ${text || 'failed to update session'}`);
  }
  return res.json();
}

export async function deleteSession(sessionId: string): Promise<void> {
  const res = await fetch(`/api/sessions/${encodeURIComponent(sessionId)}`, {
    method: 'DELETE',
  });
  if (!res.ok && res.status !== 404) {
    throw new Error(`HTTP ${res.status}: failed to delete session`);
  }
}

export async function cancelSession(sessionId: string): Promise<void> {
  const res = await fetch(`/api/sessions/${encodeURIComponent(sessionId)}/cancel`, {
    method: 'POST',
  });
  if (!res.ok) {
    throw new Error(`HTTP ${res.status}: failed to cancel the run`);
  }
}

export async function compactSession(
  sessionId: string,
  instructions?: string,
): Promise<CompactionEntry> {
  const res = await fetch(`/api/sessions/${encodeURIComponent(sessionId)}/compact`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(instructions ? { instructions } : {}),
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(`HTTP ${res.status}: ${text || 'failed to compact session'}`);
  }
  return res.json();
}

export async function updateModelContextWindow(
  model: string,
  contextWindow: number,
): Promise<{ model: string; context_window: number; context_window_default: boolean }> {
  const res = await fetch('/api/config/models', {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ model, context_window: contextWindow }),
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(`HTTP ${res.status}: ${text || 'failed to update model config'}`);
  }
  return res.json();
}

export async function streamChat(
  sessionId: string,
  message: string,
  onEvent: (ev: AgentEvent) => void,
  signal?: AbortSignal,
): Promise<void> {
  const res = await fetch(`/api/sessions/${encodeURIComponent(sessionId)}/chat`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ message }),
    signal,
  });

  if (!res.ok) {
    const text = await res.text();
    throw new Error(`HTTP ${res.status}: ${text || res.statusText}`);
  }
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
