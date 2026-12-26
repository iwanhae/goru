import { useCallback, useEffect, useRef, useState } from 'react';
import {
  createSession,
  deleteSession as deleteSessionApi,
  fetchConfig,
  getSession,
  patchSession,
  updateModelContextWindow,
} from '../api/client';
import { errorMessage } from '../state/errors';
import {
  clearActiveSessionId,
  persistActiveSessionId,
  readHashSessionId,
  readLastSessionId,
} from '../state/storage';
import { DEFAULT_CONTEXT_WINDOW } from '../state/timeline';
import {
  createRequestSequence,
  deriveContextWindow,
  isMobileViewport,
  isSameSessionModel,
} from '../state/workspace';
import type { Config, ContextWindowUpdate, SessionDetail, SessionSummary } from '../state/types';
import { useSessionList } from './useSessionList';
import { useSessionModel } from './useSessionModel';

export interface UseWorkspaceCallbacks {
  onSessionLoaded: (detail: SessionDetail) => void;
  onSessionReset: () => void;
  onWorkspaceError: (message: string) => void;
  onMobileCloseSidebar: () => void;
}

interface ConfigLoad {
  config: Config | null;
  error: string | null;
}

const ACTIVATION_SUPERSEDED =
  'The active session changed while a new one was being created. Send the message again.';

const loadedConfig = (config: Config): ConfigLoad => ({ config, error: null });
const failedConfig = (error: string): ConfigLoad => ({ config: null, error });

const sessionListRefreshFailed = (reason: string) =>
  `The session was deleted, but the session list could not be refreshed (${reason}). Reload the page to see the remaining sessions.`;

const renamedSessionListRefreshFailed = (reason: string) =>
  `The session was renamed, but the session list could not be refreshed (${reason}). Reload the page to see the new title.`;

const replacementLoadFailed = (reason: string) =>
  `The session was deleted, but the next session could not be opened (${reason}). Send a message to start a fresh session.`;

export function useWorkspace(callbacks: UseWorkspaceCallbacks) {
  const [configLoad, setConfigLoad] = useState<ConfigLoad>({ config: null, error: null });
  const config = configLoad.config;
  const [sessionError, setSessionError] = useState<string | null>(null);
  const { sessions, refreshSessions } = useSessionList();
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [refreshingModels, setRefreshingModels] = useState<boolean>(false);
  const [contextWindow, setContextWindow] = useState<number>(DEFAULT_CONTEXT_WINDOW);
  const [contextWindowDefault, setContextWindowDefault] = useState<boolean>(true);
  const [savingCtxWindow, setSavingCtxWindow] = useState<boolean>(false);
  const [pending, setPending] = useState(1);
  const [activations] = useState(createRequestSequence);
  const busy = pending > 0;

  const callbacksRef = useRef(callbacks);
  callbacksRef.current = callbacks;

  const sessionIdRef = useRef<string | null>(null);
  sessionIdRef.current = sessionId;

  const contextWindowRef = useRef(DEFAULT_CONTEXT_WINDOW);
  contextWindowRef.current = contextWindow;

  const contextWindowDefaultRef = useRef(true);
  contextWindowDefaultRef.current = contextWindowDefault;

  const configRef = useRef<Config | null>(null);
  configRef.current = config;

  const initializedRef = useRef(false);
  const openSessionRef = useRef<(id: string) => Promise<void>>(async () => undefined);
  const startNewSessionRef = useRef<(preferredModel?: string) => Promise<void>>(
    async () => undefined,
  );
  const refreshSessionsRef = useRef(refreshSessions);
  refreshSessionsRef.current = refreshSessions;

  const beginWork = useCallback(() => setPending((count) => count + 1), []);
  const endWork = useCallback(() => setPending((count) => Math.max(0, count - 1)), []);

  const applyContextWindow = useCallback((update: ContextWindowUpdate) => {
    contextWindowRef.current = update.contextWindow;
    contextWindowDefaultRef.current = update.isDefault;
    setContextWindow(update.contextWindow);
    setContextWindowDefault(update.isDefault);
  }, []);

  const { sessionModel, sessionModelRef, applyModel, changeModel } = useSessionModel({
    sessionIdRef,
    config,
    applyContextWindow,
    refreshSessions,
    onError: callbacks.onWorkspaceError,
  });

  const applyDetail = useCallback(
    (detail: SessionDetail) => {
      sessionIdRef.current = detail.id;
      setSessionId(detail.id);
      applyModel(detail.model);
      applyContextWindow(deriveContextWindow(detail));
      persistActiveSessionId(detail.id);
      setSessionError(null);
    },
    [applyContextWindow, applyModel],
  );

  const clearActiveSession = useCallback(() => {
    sessionIdRef.current = null;
    setSessionId(null);
    clearActiveSessionId();
    callbacksRef.current.onSessionReset();
  }, []);

  const activeModelTarget = useCallback(
    () => ({
      sessionId: sessionIdRef.current,
      model: sessionModelRef.current || configRef.current?.default_model || '',
    }),
    [sessionModelRef],
  );

  const closeMobileSidebar = useCallback(() => {
    if (isMobileViewport(window.innerWidth)) {
      callbacksRef.current.onMobileCloseSidebar();
    }
  }, []);

  const openSession = useCallback(
    async (id: string) => {
      const ticket = activations.next();
      beginWork();
      try {
        const detail = await getSession(id);
        if (!activations.isCurrent(ticket)) return;
        applyDetail(detail);
        callbacksRef.current.onSessionLoaded(detail);
        closeMobileSidebar();
      } catch (err) {
        if (activations.isCurrent(ticket)) throw err;
      } finally {
        endWork();
      }
    },
    [activations, applyDetail, beginWork, closeMobileSidebar, endWork],
  );

  const startNewSession = useCallback(
    async (preferredModel?: string) => {
      const ticket = activations.next();
      beginWork();
      try {
        const created = await createSession(preferredModel);
        if (!activations.isCurrent(ticket)) {
          void refreshSessions();
          return;
        }
        applyDetail(created);
        callbacksRef.current.onSessionReset();
        await refreshSessions();
        if (!activations.isCurrent(ticket)) return;
        closeMobileSidebar();
      } catch (err) {
        if (activations.isCurrent(ticket)) throw err;
      } finally {
        endWork();
      }
    },
    [activations, applyDetail, beginWork, closeMobileSidebar, endWork, refreshSessions],
  );

  const ensureSession = useCallback(async () => {
    const active = sessionIdRef.current;
    if (active) return active;
    const ticket = activations.next();
    beginWork();
    try {
      const created = await createSession(sessionModelRef.current || undefined);
      if (!activations.isCurrent(ticket)) {
        void refreshSessions();
        throw new Error(ACTIVATION_SUPERSEDED);
      }
      applyDetail(created);
      return created.id;
    } finally {
      endWork();
    }
  }, [activations, applyDetail, beginWork, endWork, refreshSessions, sessionModelRef]);

  const renameSession = useCallback(
    async (id: string, title: string) => {
      try {
        await patchSession(id, { title });
      } catch (err) {
        callbacksRef.current.onWorkspaceError(errorMessage(err));
        return;
      }
      const refresh = await refreshSessions();
      if (!refresh.ok) {
        callbacksRef.current.onWorkspaceError(renamedSessionListRefreshFailed(refresh.reason));
      }
    },
    [refreshSessions],
  );

  const replaceActiveSession = useCallback(
    async (remaining: SessionSummary[]) => {
      clearActiveSession();
      try {
        if (remaining.length > 0) {
          await openSession(remaining[0].id);
        } else {
          await startNewSession();
        }
      } catch (err) {
        callbacksRef.current.onWorkspaceError(replacementLoadFailed(errorMessage(err)));
      }
    },
    [clearActiveSession, openSession, startNewSession],
  );

  const deleteSession = useCallback(
    async (id: string) => {
      const ticket = activations.next();
      beginWork();
      try {
        await deleteSessionApi(id);
        const refresh = await refreshSessions();
        if (!activations.isCurrent(ticket)) return;
        const wasActive = sessionIdRef.current === id;
        if (!refresh.ok) {
          if (wasActive) clearActiveSession();
          callbacksRef.current.onWorkspaceError(sessionListRefreshFailed(refresh.reason));
        } else if (wasActive) {
          await replaceActiveSession(refresh.sessions);
        }
      } catch (err) {
        callbacksRef.current.onWorkspaceError(errorMessage(err));
      } finally {
        endWork();
      }
    },
    [
      activations,
      beginWork,
      clearActiveSession,
      endWork,
      refreshSessions,
      replaceActiveSession,
    ],
  );

  const refreshModels = useCallback(async () => {
    setRefreshingModels(true);
    try {
      setConfigLoad(loadedConfig(await fetchConfig(true)));
    } catch (err) {
      callbacksRef.current.onWorkspaceError(errorMessage(err));
    } finally {
      setRefreshingModels(false);
    }
  }, []);

  const saveContextWindow = useCallback(
    async (value: number) => {
      const target = activeModelTarget();
      if (!target.model || !Number.isFinite(value) || value <= 0) return;
      setSavingCtxWindow(true);
      try {
        const updated = await updateModelContextWindow(target.model, Math.round(value));
        if (isSameSessionModel(target, activeModelTarget())) {
          applyContextWindow({
            contextWindow: updated.context_window,
            isDefault: updated.context_window_default,
          });
        }
        setConfigLoad(loadedConfig(await fetchConfig()));
      } catch (err) {
        callbacksRef.current.onWorkspaceError(errorMessage(err));
      } finally {
        setSavingCtxWindow(false);
      }
    },
    [activeModelTarget, applyContextWindow],
  );

  openSessionRef.current = openSession;
  startNewSessionRef.current = startNewSession;

  useEffect(() => {
    if (initializedRef.current) return;
    initializedRef.current = true;
    void (async () => {
      let loadedCfg: Config | null = null;
      try {
        loadedCfg = await fetchConfig();
        setConfigLoad(loadedConfig(loadedCfg));
      } catch (err) {
        setConfigLoad(failedConfig(errorMessage(err)));
      }

      try {
        const refresh = await refreshSessionsRef.current();
        if (!refresh.ok) throw new Error(refresh.reason);
        if (sessionIdRef.current) return;

        const hashId = readHashSessionId();
        const storedId = readLastSessionId();
        const preferred =
          (hashId && refresh.sessions.some((s) => s.id === hashId) ? hashId : null) ||
          (storedId && refresh.sessions.some((s) => s.id === storedId) ? storedId : null) ||
          (refresh.sessions.length > 0 ? refresh.sessions[0].id : null);

        if (preferred) {
          await openSessionRef.current(preferred);
        } else {
          await startNewSessionRef.current(loadedCfg?.default_model || undefined);
        }
      } catch (err) {
        setSessionError(errorMessage(err));
      } finally {
        setPending((count) => Math.max(0, count - 1));
      }
    })();
  }, []);

  const activeModel = sessionModel || config?.default_model || '';
  const modelOptions = config?.models ?? [];

  return {
    config,
    initError: configLoad.error ?? sessionError,
    busy,
    sessions,
    sessionId,
    activeModel,
    modelOptions,
    discoveryErrors: config?.discovery_errors ?? [],
    refreshingModels,
    contextWindow,
    contextWindowDefault,
    savingCtxWindow,
    refreshSessions,
    openSession,
    startNewSession,
    ensureSession,
    renameSession,
    deleteSession,
    refreshModels,
    changeModel,
    saveContextWindow,
    applyContextWindow,
  };
}
