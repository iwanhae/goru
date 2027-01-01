import type { RefObject } from 'react';
import { patchSession } from '../api/client';
import { shellDisplayLabel, shellOptions } from '../state/workspace';
import type { SessionFieldChangeSource } from '../state/optimisticField';
import type { Config, SessionListRefresh, ShellOption } from '../state/types';
import { useOptimisticSessionField } from './useOptimisticSessionField';

interface UseSessionShellOptions {
  sessionIdRef: RefObject<string | null>;
  config: Config | null;
  refreshSessions: () => Promise<SessionListRefresh>;
  onError: (message: string) => void;
  onValueChange?: (
    value: string,
    source: SessionFieldChangeSource,
    sessionId: string | null,
  ) => void;
}

interface SessionShellState {
  sessionShell: string;
  shellLabel: string;
  shellOptions: ShellOption[];
  applyShell: (shell: string | undefined, sessionId?: string | null) => void;
  changeShell: (shell: string) => void;
  isShellPending: (sessionId: string | null) => boolean;
}

export function useSessionShell({
  sessionIdRef,
  config,
  refreshSessions,
  onError,
  onValueChange,
}: UseSessionShellOptions): SessionShellState {
  const field = useOptimisticSessionField<string>({
    sessionIdRef,
    initialValue: 'auto',
    normalize: (value) => value || 'auto',
    persist: async (sessionId, shell) => {
      const summary = await patchSession(sessionId, { shell });
      return summary.shell || shell;
    },
    refreshSessions,
    errorLabel: 'the new shell',
    onError,
    adoptNormalized: true,
    skipUnchanged: true,
    requireSession: true,
    onValueChange: (value, source, sessionId) => onValueChange?.(value, source, sessionId),
  });

  const currentShell = field.value || 'auto';
  const options = shellOptions(
    config?.shells ?? [],
    currentShell,
    config?.default_shell,
  );
  const label = shellDisplayLabel(currentShell, config?.default_shell);

  return {
    sessionShell: currentShell,
    shellLabel: label,
    shellOptions: options,
    applyShell: field.applyPersisted,
    changeShell: field.change,
    isShellPending: field.isPending,
  };
}
