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
import {
  createRequestSequence,
  DEFAULT_CONTEXT_WINDOW,
  deriveContextWindow,
  ensureActivation,
  initErrorMessage,
  isMobileViewport,
  isSameSessionModel,
  pickInitialSession,
  runActivation,
  settleDeletion,
} from '../state/workspace';
import type {
  Config,
  ConfigLoad,
  ContextWindowUpdate,
  SessionDetail,
  SessionSummary,
} from '../state/types';
import { useSessionList } from './useSessionList';
import { useSessionModel } from './useSessionModel';

interface UseWorkspaceCallbacks {
  onSessionLoaded: (detail: SessionDetail) => void;
  onSessionReset: () => void;
  onWorkspaceError: (message: string) => void;
  onMobileCloseSidebar: () => void;
}

const renamedSessionListRefreshFailed = (reason: string) =>
  `The session was renamed, but the session list could not be refreshed (${reason}). Reload the page to see the new title.`;

const replacementLoadFailed = (reason: string) =>
  `The session was deleted, but the next session could not be opened (${reason}). Send a message to start a fresh session.`;

export function useWorkspace(callbacks: UseWorkspaceCallbacks) {
  const [configLoad, setConfigLoad] = useState<ConfigLoad>({ status: 'pending' });
  const [sessionError, setSessionError] = useState<string | null>(null);
  const { sessions, refreshSessions } = useSessionList();
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [refreshingModels, setRefreshingModels] = useState<boolean>(false);
  const [ctxWindow, applyContextWindow] = useState<ContextWindowUpdate>(DEFAULT_CONTEXT_WINDOW);
  const [savingCtxWindow, setSavingCtxWindow] = useState<boolean>(false);
  const [pending, setPending] = useState(0);
  const [activations] = useState(createRequestSequence);
  const config = configLoad.status === 'ready' ? configLoad.config : null;
  const busy = pending > 0 || configLoad.status === 'pending';

  const callbacksRef = useRef(callbacks);
  callbacksRef.current = callbacks;

  const sessionIdRef = useRef<string | null>(null);
  sessionIdRef.current = sessionId;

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
        await runActivation(activations, ticket, () => getSession(id), (detail) => {
          applyDetail(detail);
          callbacksRef.current.onSessionLoaded(detail);
          closeMobileSidebar();
        });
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
        const created = await runActivation(
          activations,
          ticket,
          () => createSession(preferredModel),
          (detail) => {
            applyDetail(detail);
            callbacksRef.current.onSessionReset();
          },
        );
        if (created.status === 'superseded') {
          void refreshSessions();
          return;
        }
        await runActivation(activations, ticket, refreshSessions, closeMobileSidebar);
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
      const created = await ensureActivation(
        activations,
        ticket,
        () => createSession(sessionModelRef.current || undefined),
        applyDetail,
        () => {
          void refreshSessions();
        },
      );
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
        await runActivation(activations, ticket, refreshSessions, (refresh) =>
          settleDeletion(refresh, sessionIdRef.current === id, {
            clearActiveSession,
            report: (message) => callbacksRef.current.onWorkspaceError(message),
            replaceActiveSession,
          }),
        );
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
      setConfigLoad({ status: 'ready', config: await fetchConfig(true) });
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
          applyContextWindow(deriveContextWindow(updated));
        }
        setConfigLoad({ status: 'ready', config: await fetchConfig() });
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
      setPending((count) => count + 1);
      let loadedCfg: Config | null = null;
      try {
        loadedCfg = await fetchConfig();
        setConfigLoad({ status: 'ready', config: loadedCfg });
      } catch (err) {
        setConfigLoad({ status: 'failed', error: errorMessage(err) });
      }

      try {
        const refresh = await refreshSessionsRef.current();
        if (!refresh.ok) throw new Error(refresh.reason);
        if (sessionIdRef.current) return;

        const preferred = pickInitialSession(
          refresh.sessions,
          readHashSessionId(),
          readLastSessionId(),
        );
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

  const { contextWindow, isDefault: contextWindowDefault } = ctxWindow;
  const activeModel = sessionModel || config?.default_model || '';
  const modelOptions = config?.models ?? [];

  return {
    config,
    initError: initErrorMessage(configLoad, sessionError),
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
