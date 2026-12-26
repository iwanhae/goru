import { useCallback, useEffect, useRef, useState } from 'react';
import {
  createSession,
  deleteSession as deleteSessionApi,
  fetchConfig,
  getSession,
  listSessions,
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

type SessionListRefresh =
  | { ok: true; sessions: SessionSummary[] }
  | { ok: false; reason: string };

const ACTIVATION_SUPERSEDED =
  'The active session changed while a new one was being created. Send the message again.';

const loadedConfig = (config: Config): ConfigLoad => ({ config, error: null });
const failedConfig = (error: string): ConfigLoad => ({ config: null, error });

const sessionListRefreshFailed = (reason: string) =>
  `The session was deleted, but the session list could not be refreshed (${reason}). Reload the page to see the remaining sessions.`;

export function useWorkspace(callbacks: UseWorkspaceCallbacks) {
  const [configLoad, setConfigLoad] = useState<ConfigLoad>({ config: null, error: null });
  const config = configLoad.config;
  const [sessionError, setSessionError] = useState<string | null>(null);
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [sessionModel, setSessionModel] = useState<string>('');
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

  const sessionModelRef = useRef('');
  sessionModelRef.current = sessionModel;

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

  const beginWork = useCallback(() => setPending((count) => count + 1), []);
  const endWork = useCallback(() => setPending((count) => Math.max(0, count - 1)), []);

  const applyContextWindow = useCallback((update: ContextWindowUpdate) => {
    contextWindowRef.current = update.contextWindow;
    contextWindowDefaultRef.current = update.isDefault;
    setContextWindow(update.contextWindow);
    setContextWindowDefault(update.isDefault);
  }, []);

  const applyDetail = useCallback(
    (detail: SessionDetail) => {
      sessionIdRef.current = detail.id;
      sessionModelRef.current = detail.model || '';
      setSessionId(detail.id);
      setSessionModel(detail.model || '');
      applyContextWindow(deriveContextWindow(detail));
      persistActiveSessionId(detail.id);
      setSessionError(null);
    },
    [applyContextWindow],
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
    [],
  );

  const closeMobileSidebar = useCallback(() => {
    if (isMobileViewport(window.innerWidth)) {
      callbacksRef.current.onMobileCloseSidebar();
    }
  }, []);

  const refreshSessions = useCallback(async (): Promise<SessionListRefresh> => {
    try {
      const list = await listSessions();
      setSessions(list);
      return { ok: true, sessions: list };
    } catch (err) {
      return { ok: false, reason: errorMessage(err) };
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
        if (!activations.isCurrent(ticket)) return;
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
      if (!activations.isCurrent(ticket)) throw new Error(ACTIVATION_SUPERSEDED);
      applyDetail(created);
      return created.id;
    } finally {
      endWork();
    }
  }, [activations, applyDetail, beginWork, endWork]);

  const renameSession = useCallback(
    async (id: string, title: string) => {
      try {
        await patchSession(id, { title });
        await refreshSessions();
      } catch (err) {
        callbacksRef.current.onWorkspaceError(errorMessage(err));
      }
    },
    [refreshSessions],
  );

  const deleteSession = useCallback(
    async (id: string) => {
      const ticket = activations.next();
      beginWork();
      try {
        await deleteSessionApi(id);
        const refresh = await refreshSessions();
        if (sessionIdRef.current !== id || !activations.isCurrent(ticket)) return;
        if (!refresh.ok) {
          clearActiveSession();
          callbacksRef.current.onWorkspaceError(sessionListRefreshFailed(refresh.reason));
          return;
        }
        if (refresh.sessions.length > 0) {
          await openSession(refresh.sessions[0].id);
        } else {
          await startNewSession();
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
      openSession,
      refreshSessions,
      startNewSession,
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

  const changeModel = useCallback(
    async (nextModel: string) => {
      const sid = sessionIdRef.current;
      const previousModel = sessionModelRef.current;
      const previousWindow: ContextWindowUpdate = {
        contextWindow: contextWindowRef.current,
        isDefault: contextWindowDefaultRef.current,
      };
      const option = configRef.current?.models?.find((m) => m.id === nextModel);
      sessionModelRef.current = nextModel;
      setSessionModel(nextModel);
      applyContextWindow(deriveContextWindow(option));
      if (!sid) return;
      try {
        await patchSession(sid, { model: nextModel });
        await refreshSessions();
      } catch (err) {
        if (isSameSessionModel({ sessionId: sid, model: nextModel }, activeModelTarget())) {
          sessionModelRef.current = previousModel;
          setSessionModel(previousModel);
          applyContextWindow(previousWindow);
        }
        callbacksRef.current.onWorkspaceError(errorMessage(err));
      }
    },
    [activeModelTarget, applyContextWindow, refreshSessions],
  );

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
        const list = await listSessions();
        setSessions(list);
        if (sessionIdRef.current) return;

        const hashId = readHashSessionId();
        const storedId = readLastSessionId();
        const preferred =
          (hashId && list.some((s) => s.id === hashId) ? hashId : null) ||
          (storedId && list.some((s) => s.id === storedId) ? storedId : null) ||
          (list.length > 0 ? list[0].id : null);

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
