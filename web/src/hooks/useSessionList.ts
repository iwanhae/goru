import { useCallback, useRef, useState } from 'react';
import { listSessions } from '../api/client';
import { refreshSessionList } from '../state/sessionList';
import { createRequestSequence } from '../state/workspace';
import type { SessionListRefresh, SessionSummary } from '../state/types';

export function useSessionList() {
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [requests] = useState(createRequestSequence);
  const sessionsRef = useRef<SessionSummary[]>(sessions);

  const applySessions = useCallback((next: SessionSummary[]) => {
    sessionsRef.current = next;
    setSessions(next);
  }, []);

  const refreshSessions = useCallback(
    (signal?: AbortSignal): Promise<SessionListRefresh> =>
      refreshSessionList(
        {
          sequence: requests,
          appliedSessions: () => sessionsRef.current,
          applySessions,
        },
        listSessions,
        signal,
      ),
    [applySessions, requests],
  );

  return { sessions, refreshSessions };
}
