import type { SessionSummary } from './types.ts';

export const ACTIVE_POLL_MS = 1500;
export const IDLE_POLL_MS = 5000;

export function hasPendingActivity(sessions: SessionSummary[]): boolean {
  return sessions.some((session) => session.status === 'queued' || session.status === 'running');
}

export function pollDelayMs(sessions: SessionSummary[]): number {
  return hasPendingActivity(sessions) ? ACTIVE_POLL_MS : IDLE_POLL_MS;
}

export function sessionSummaryKey(session: SessionSummary | undefined): string {
  if (!session) return '';
  return [
    session.id,
    session.updated_at,
    session.status ?? 'idle',
    session.title,
    session.model ?? '',
    session.shell,
  ].join('\u0000');
}

export interface ActiveDetailCheck {
  activeId: string | null;
  syncedKey: string;
  summary: SessionSummary | undefined;
  streaming: boolean;
}

export function shouldSyncSessionDetail(check: ActiveDetailCheck): boolean {
  const { activeId, syncedKey, summary, streaming } = check;
  if (streaming || !activeId || !summary || summary.id !== activeId) return false;
  return sessionSummaryKey(summary) !== syncedKey;
}
