import { useCallback, useEffect, useRef, useState } from 'react';
import {
  createSession,
  deleteSession as deleteSessionApi,
  fetchConfig,
  getSession,
  patchSession,
} from '../api/client';
import { errorMessage } from '../state/errors';
import {
  clearActiveSessionId,
  persistActiveSessionId,
  readHashSessionId,
  readLastSessionId,
} from '../state/storage';
import { DEFAULT_CONTEXT_WINDOW, deriveContextWindow } from '../state/contextMetrics';
import {
  activeModelTargetFor,
  applyIfNewest,
  contextWindowFromConfig,
  createRequestSequence,
  effectiveSessionModel,
  ensureActivation,
  initErrorMessage,
  isMobileViewport,
  pickInitialSession,
  replacementLoadFailed,
  runActivation,
  deletionRemovedActive,
  sessionListRefreshFailed,
  settleDeletion,
} from '../state/workspace';
import type {
  Config,
  ConfigLoad,
  ContextWindowUpdate,
  SessionDetail,
  SessionListRefresh,
  SessionSummary,
  UseWorkspaceCallbacks,
} from '../state/types';
import { useContextWindowSave } from './useContextWindowSave';
import { useSessionList } from './useSessionList';
import { useSessionModel } from './useSessionModel';
import { useSessionShell } from './useSessionShell';

export function useWorkspace(callbacks: UseWorkspaceCallbacks) {
  const [configLoad, setConfigLoad] = useState<ConfigLoad>({ status: 'pending' });
  const [sessionError, setSessionError] = useState<string | null>(null);
  const { sessions, refreshSessions } = useSessionList();
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [refreshingModels, setRefreshingModels] = useState<boolean>(false);
  const [ctxWindow, applyContextWindow] = useState<ContextWindowUpdate>(DEFAULT_CONTEXT_WINDOW);
  const [pending, setPending] = useState(0);
  const [activations] = useState(createRequestSequence);
  const [configRequests] = useState(createRequestSequence);
  const refreshingModelsRef = useRef(0);
  const config = configLoad.status === 'ready' ? configLoad.config : null;
  const busy = pending > 0 || configLoad.status === 'pending';

  const callbacksRef = useRef(callbacks);
  callbacksRef.current = callbacks;

  const sessionIdRef = useRef<string | null>(null);
  sessionIdRef.current = sessionId;

  const initializedRef = useRef(false);
  const openSessionRef = useRef<(id: string) => Promise<void>>(async () => undefined);
  const startNewSessionRef = useRef<(preferredModel?: string) => Promise<void>>(
    async () => undefined,
  );
  const refreshSessionsRef = useRef(refreshSessions);
  refreshSessionsRef.current = refreshSessions;

  const reportRefreshFailure = useCallback(
    (action: string, visibleAfterReload: string, refresh: SessionListRefresh) => {
      if (!refresh.ok) {
        callbacksRef.current.onWorkspaceError(
          sessionListRefreshFailed(action, visibleAfterReload, refresh.reason),
        );
      }
    },
    [],
  );

  const refreshAfterCreate = useCallback(async () => {
    const refresh = await refreshSessions();
    reportRefreshFailure('created', 'the new session', refresh);
  }, [refreshSessions, reportRefreshFailure]);

  const beginWork = useCallback(() => setPending((count) => count + 1), []);
  const endWork = useCallback(() => setPending((count) => Math.max(0, count - 1)), []);

  const { sessionModel, sessionModelRef, applyModel, changeModel } = useSessionModel({
    sessionIdRef,
    config,
    applyContextWindow,
    refreshSessions,
    onError: callbacks.onWorkspaceError,
  });
  const { sessionShell, shellLabel, shellOptions, applyShell, changeShell } = useSessionShell({
    sessionIdRef,
    config,
    refreshSessions,
    onError: callbacks.onWorkspaceError,
  });

  const applyDetail = useCallback(
    (detail: SessionDetail) => {
      sessionIdRef.current = detail.id;
      setSessionId(detail.id);
      applyModel(detail.model);
      applyShell(detail.shell);
      applyContextWindow(deriveContextWindow(detail));
      persistActiveSessionId(detail.id);
      setSessionError(null);
    },
    [applyContextWindow, applyModel, applyShell],
  );

  const clearActiveSession = useCallback(() => {
    sessionIdRef.current = null;
    setSessionId(null);
    clearActiveSessionId();
    callbacksRef.current.onSessionReset();
  }, []);

  const activeModelTarget = useCallback(
    () => activeModelTargetFor(sessionIdRef.current, sessionModelRef.current, config),
    [config, sessionModelRef],
  );

  const { savingCtxWindow, saveContextWindow } = useContextWindowSave({
    configRequests,
    activeModelTarget,
    applyContextWindow,
    applyConfig: (nextConfig) => setConfigLoad({ status: 'ready', config: nextConfig }),
    onError: (message) => callbacksRef.current.onWorkspaceError(message),
  });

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
          await refreshAfterCreate();
          return;
        }
        await runActivation(activations, ticket, refreshSessions, (refresh) => {
          reportRefreshFailure('created', 'the new session', refresh);
          closeMobileSidebar();
        });
      } finally {
        endWork();
      }
    },
    [
      activations,
      applyDetail,
      beginWork,
      closeMobileSidebar,
      endWork,
      refreshAfterCreate,
      refreshSessions,
      reportRefreshFailure,
    ],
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
          void refreshAfterCreate();
        },
      );
      return created.id;
    } finally {
      endWork();
    }
  }, [activations, applyDetail, beginWork, endWork, refreshAfterCreate, sessionModelRef]);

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
        callbacksRef.current.onWorkspaceError(
          sessionListRefreshFailed('renamed', 'the new title', refresh.reason),
        );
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
          settleDeletion(refresh, deletionRemovedActive(sessions, refresh, sessionIdRef.current, id), {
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
    [activations, beginWork, clearActiveSession, endWork, refreshSessions, replaceActiveSession, sessions],
  );

  const refreshConfig = useCallback(
    async ({ refreshModels: force = false }: { refreshModels?: boolean } = {}) => {
      const ticket = configRequests.next();
      if (force) {
        refreshingModelsRef.current += 1;
        setRefreshingModels(true);
      }
      try {
        const nextConfig = await fetchConfig(force);
        await applyIfNewest(configRequests, ticket, nextConfig, (config) => {
          setConfigLoad({ status: 'ready', config });
          const contextUpdate = contextWindowFromConfig(config, sessionModelRef.current);
          if (contextUpdate) applyContextWindow(contextUpdate);
        });
      } catch (err) {
        if (configRequests.isCurrent(ticket)) {
          callbacksRef.current.onWorkspaceError(errorMessage(err));
        }
      } finally {
        if (force) {
          refreshingModelsRef.current = Math.max(0, refreshingModelsRef.current - 1);
          if (refreshingModelsRef.current === 0) setRefreshingModels(false);
        }
      }
    },
    [configRequests, sessionModelRef, applyContextWindow],
  );

  const refreshModels = useCallback(
    () => refreshConfig({ refreshModels: true }),
    [refreshConfig],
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
  const activeModel = effectiveSessionModel(sessionModel, config?.default_model);
  const modelOptions = config?.models ?? [];

  return {
    config,
    initError: initErrorMessage(configLoad, sessionError),
    busy,
    sessions,
    sessionId,
    activeModel,
    modelOptions,
    sessionShell,
    shellLabel,
    shellOptions,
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
    refreshConfig,
    refreshModels,
    changeModel,
    changeShell,
    saveContextWindow,
    applyContextWindow,
  };
}
