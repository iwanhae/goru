import { useCallback, useState } from 'react';
import { listSessions } from '../api/client';
import { errorMessage } from '../state/errors';
import { createRequestSequence } from '../state/workspace';
import type { SessionSummary } from '../state/types';

export type SessionListRefresh =
  | { ok: true; sessions: SessionSummary[] }
  | { ok: false; reason: string };

export function useSessionList() {
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [requests] = useState(createRequestSequence);

  const refreshSessions = useCallback(async (): Promise<SessionListRefresh> => {
    const ticket = requests.next();
    try {
      const list = await listSessions();
      if (requests.isCurrent(ticket)) setSessions(list);
      return { ok: true, sessions: list };
    } catch (err) {
      return { ok: false, reason: errorMessage(err) };
    }
  }, [requests]);

  return { sessions, refreshSessions };
}
