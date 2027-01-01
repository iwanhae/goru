import { useEffect, useRef } from 'react';
import { fetchConfig } from '../api/client';
import { errorMessage } from '../state/errors';
import { readHashSessionId, readLastSessionId } from '../state/storage';
import { pickInitialSession } from '../state/workspace';
import type { Config, SessionListRefresh } from '../state/types';

interface UseWorkspaceBootstrapOptions {
  beginWork: () => void;
  endWork: () => void;
  applyConfig: (config: Config) => void;
  failConfig: (error: string) => void;
  refreshSessions: () => Promise<SessionListRefresh>;
  openSession: (id: string) => Promise<void>;
  startNewSession: (preferredModel?: string) => Promise<void>;
  setSessionError: (error: string) => void;
  hasActiveSession: () => boolean;
}

export function useWorkspaceBootstrap(options: UseWorkspaceBootstrapOptions): void {
  const optionsRef = useRef(options);
  optionsRef.current = options;
  const initializedRef = useRef(false);

  useEffect(() => {
    if (initializedRef.current) return;
    initializedRef.current = true;
    void (async () => {
      const current = optionsRef.current;
      current.beginWork();
      let loadedConfig: Config | null = null;
      try {
        loadedConfig = await fetchConfig();
        current.applyConfig(loadedConfig);
      } catch (err) {
        current.failConfig(errorMessage(err));
      }

      try {
        const refresh = await current.refreshSessions();
        if (!refresh.ok) throw new Error(refresh.reason);
        if (current.hasActiveSession()) return;
        const preferred = pickInitialSession(
          refresh.sessions,
          readHashSessionId(),
          readLastSessionId(),
        );
        if (preferred) {
          await current.openSession(preferred);
        } else {
          await current.startNewSession(loadedConfig?.default_model || undefined);
        }
      } catch (err) {
        current.setSessionError(errorMessage(err));
      } finally {
        current.endWork();
      }
    })();
  }, []);
}
