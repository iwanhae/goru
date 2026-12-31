import { useCallback, useState } from 'react';
import { listSessions } from '../api/client';
import { errorMessage } from '../state/errors';
import { applyIfNewest, createRequestSequence } from '../state/workspace';
import type { SessionListRefresh, SessionSummary } from '../state/types';

export function useSessionList() {
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [requests] = useState(createRequestSequence);

  const refreshSessions = useCallback(
    async (signal?: AbortSignal): Promise<SessionListRefresh> => {
      const ticket = requests.next();
      try {
        const list = await listSessions(signal);
        await applyIfNewest(requests, ticket, list, setSessions);
        return { ok: true, sessions: list };
      } catch (err) {
        return { ok: false, reason: errorMessage(err) };
      }
    },
    [requests],
  );

  return { sessions, refreshSessions };
}
