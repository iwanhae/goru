import { useCallback, useRef, useState, type RefObject } from 'react';
import { patchSession } from '../api/client';
import { errorMessage } from '../state/errors';
import { sessionListRefreshFailed, shellDisplayLabel, shellOptions } from '../state/workspace';
import type { Config, SessionListRefresh, ShellOption } from '../state/types';

interface UseSessionShellOptions {
  sessionIdRef: RefObject<string | null>;
  config: Config | null;
  refreshSessions: () => Promise<SessionListRefresh>;
  onError: (message: string) => void;
}

interface SessionShellState {
  sessionShell: string;
  shellLabel: string;
  shellOptions: ShellOption[];
  applyShell: (shell: string | undefined) => void;
  changeShell: (shell: string) => void;
}

export function useSessionShell({
  sessionIdRef,
  config,
  refreshSessions,
  onError,
}: UseSessionShellOptions): SessionShellState {
  const [sessionShell, setSessionShell] = useState('auto');
  const sessionShellRef = useRef('auto');
  sessionShellRef.current = sessionShell;
  const persistedShellRef = useRef('auto');
  const nextTicketRef = useRef(0);
  const latestTicketsRef = useRef(new Map<string, number>());
  const queueRef = useRef<Promise<void>>(Promise.resolve());

  const showShell = useCallback((shell: string) => {
    const normalized = shell || 'auto';
    sessionShellRef.current = normalized;
    setSessionShell(normalized);
  }, []);

  const applyShell = useCallback(
    (shell: string | undefined) => {
      const normalized = shell || 'auto';
      persistedShellRef.current = normalized;
      showShell(normalized);
    },
    [showShell],
  );

  const changeShell = useCallback(
    (shell: string) => {
      const sessionId = sessionIdRef.current;
      if (!sessionId) return;
      const nextShell = shell || 'auto';
      if (nextShell === sessionShellRef.current) return;
      showShell(nextShell);
      nextTicketRef.current += 1;
      const ticket = nextTicketRef.current;
      latestTicketsRef.current.set(sessionId, ticket);
      const isLatest = () => latestTicketsRef.current.get(sessionId) === ticket;
      queueRef.current = queueRef.current.then(async () => {
        try {
          const summary = await patchSession(sessionId, { shell: nextShell });
          const saved = summary.shell || nextShell;
          const active = sessionIdRef.current === sessionId;
          if (active) persistedShellRef.current = saved;
          if (active && isLatest()) showShell(saved);
          const refresh = await refreshSessions();
          if (!refresh.ok) {
            onError(sessionListRefreshFailed('updated', 'the new shell', refresh.reason));
          }
        } catch (err) {
          if (isLatest()) {
            if (sessionIdRef.current === sessionId) showShell(persistedShellRef.current);
            onError(errorMessage(err));
          }
        }
      });
    },
    [onError, refreshSessions, sessionIdRef, showShell],
  );

  const currentShell = sessionShell || 'auto';
  const options = shellOptions(
    config?.shells ?? [],
    currentShell,
    config?.default_shell,
  );
  const label = shellDisplayLabel(currentShell, config?.default_shell);

  return { sessionShell: currentShell, shellLabel: label, shellOptions: options, applyShell, changeShell };
}
