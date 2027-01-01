import { useCallback, useRef, useState } from 'react';
import {
  createSession,
  deleteSession as deleteSessionApi,
  getSession,
  patchSession,
} from '../api/client';
import { errorMessage } from '../state/errors';
import {
  clearActiveSessionId,
  persistActiveSessionId,
} from '../state/storage';
import {
  EMPTY_CONTEXT_WINDOW_STATE,
  applyContextWindowUpdate,
  deriveContextWindow,
  sameContextWindowTarget,
  type ContextWindowState,
  type ContextWindowTarget,
} from '../state/contextMetrics';
import type { SessionFieldTarget } from '../state/optimisticField';
import {
  activeModelTargetFor,
  createRequestSequence,
  effectiveSessionModel,
  ensureActivation,
  initErrorMessage,
  isMobileViewport,
  replacementLoadFailed,
  runActivation,
  deletionRemovedActive,
  sessionListRefreshFailed,
  settleDeletion,
} from '../state/workspace';
import type {
  ActiveDetailOrigin,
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
import { useWorkspaceBootstrap } from './useWorkspaceBootstrap';
import { useWorkspaceConfig } from './useWorkspaceConfig';

export function useWorkspace(callbacks: UseWorkspaceCallbacks) {
  const [sessionError, setSessionError] = useState<string | null>(null);
  const { sessions, refreshSessions } = useSessionList();
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [activeDetail, setActiveDetail] = useState<SessionDetail | null>(null);
  const [contextState, setContextState] = useState<ContextWindowState>(EMPTY_CONTEXT_WINDOW_STATE);
  const [pending, setPending] = useState(0);
  const [activations] = useState(createRequestSequence);

  const callbacksRef = useRef(callbacks);
  callbacksRef.current = callbacks;
  const sessionIdRef = useRef<string | null>(null);
  sessionIdRef.current = sessionId;
  const sessionModelRef = useRef('');

  const applyConfigContext = useCallback(
    (update: ContextWindowUpdate | null, target: ContextWindowTarget) => {
      setContextState((current) =>
        applyContextWindowUpdate(current, update, 'config', target, target),
      );
    },
    [],
  );
  const {
    config,
    configRef,
    configLoad,
    configRequests,
    applyReadyConfig,
    failInitialConfig,
    refreshConfig,
    refreshModels,
    refreshingModels,
  } = useWorkspaceConfig({
    sessionIdRef,
    sessionModelRef,
    applyContext: applyConfigContext,
    onError: (message) => callbacksRef.current.onWorkspaceError(message),
  });

  const busy = pending > 0 || configLoad.status === 'pending';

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

  const applyModelContextWindow = useCallback(
    (update: ContextWindowUpdate | null, model: string) => {
      applyConfigContext(update, { sessionId: sessionIdRef.current, model });
    },
    [applyConfigContext],
  );

  const { sessionModel, applyModel, changeModel } = useSessionModel({
    sessionIdRef,
    sessionModelRef,
    config,
    applyContextWindow: applyModelContextWindow,
    refreshSessions,
    onError: callbacks.onWorkspaceError,
  });
  const { sessionShell, shellLabel, shellOptions, applyShell, changeShell } = useSessionShell({
    sessionIdRef,
    config,
    refreshSessions,
    onError: callbacks.onWorkspaceError,
  });

  const applyActiveDetail = useCallback(
    (detail: SessionDetail, origin: ActiveDetailOrigin) => {
      if ((origin === 'poll' || origin === 'snapshot') && detail.id !== sessionIdRef.current) {
        return;
      }
      sessionIdRef.current = detail.id;
      setSessionId(detail.id);
      setActiveDetail(detail);
      applyModel(detail.model);
      applyShell(detail.shell);
      const model = effectiveSessionModel(detail.model ?? '', configRef.current?.default_model);
      const target = { sessionId: detail.id, model };
      const contextUpdate = deriveContextWindow(detail);
      setContextState((current) =>
        applyContextWindowUpdate(current, contextUpdate, 'detail', target, target),
      );
      persistActiveSessionId(detail.id);
      setSessionError(null);
      if (origin === 'open') callbacksRef.current.onSessionLoaded(detail);
      else if (origin === 'new') callbacksRef.current.onSessionReset();
      else if (origin === 'poll') callbacksRef.current.onSessionSynced(detail);
    },
    [applyModel, applyShell, configRef],
  );

  const clearActiveSession = useCallback(() => {
    sessionIdRef.current = null;
    setSessionId(null);
    setActiveDetail(null);
    clearActiveSessionId();
    callbacksRef.current.onSessionReset();
  }, []);

  const activeModelTarget = useCallback(
    () => activeModelTargetFor(sessionIdRef.current, sessionModelRef.current, configRef.current),
    [configRef, sessionModelRef],
  );

  const applySettingsContextWindow = useCallback(
    (update: ContextWindowUpdate, target: SessionFieldTarget<string>) => {
      const activeTarget = {
        sessionId: sessionIdRef.current,
        model: effectiveSessionModel(sessionModelRef.current, configRef.current?.default_model),
      };
      const targetWindow = { sessionId: target.sessionId, model: target.value };
      setContextState((current) =>
        applyContextWindowUpdate(current, update, 'settings', targetWindow, activeTarget),
      );
    },
    [configRef, sessionModelRef],
  );

  const applyUsageContextWindow = useCallback(
    (update: ContextWindowUpdate) => {
      const target = {
        sessionId: sessionIdRef.current,
        model: effectiveSessionModel(sessionModelRef.current, configRef.current?.default_model),
      };
      setContextState((current) =>
        applyContextWindowUpdate(current, update, 'usage', target, target),
      );
    },
    [configRef, sessionModelRef],
  );

  const { savingCtxWindow, saveContextWindow } = useContextWindowSave({
    configRequests,
    activeModelTarget,
    applyContextWindow: applySettingsContextWindow,
    applyConfig: applyReadyConfig,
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
          applyActiveDetail(detail, 'open');
          closeMobileSidebar();
        });
      } finally {
        endWork();
      }
    },
    [activations, applyActiveDetail, beginWork, closeMobileSidebar, endWork],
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
          (detail) => applyActiveDetail(detail, 'new'),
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
      applyActiveDetail,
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
        (detail) => applyActiveDetail(detail, 'create'),
        () => {
          void refreshAfterCreate();
        },
      );
      return created.id;
    } finally {
      endWork();
    }
  }, [activations, applyActiveDetail, beginWork, endWork, refreshAfterCreate, sessionModelRef]);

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

  useWorkspaceBootstrap({
    beginWork,
    endWork,
    applyConfig: applyReadyConfig,
    failConfig: failInitialConfig,
    refreshSessions,
    openSession,
    startNewSession,
    setSessionError,
    hasActiveSession: () => sessionIdRef.current !== null,
  });

  const activeModel = effectiveSessionModel(sessionModel, config?.default_model);
  const activeContextTarget = { sessionId, model: activeModel };
  const activeContext =
    contextState.update &&
    sameContextWindowTarget(contextState.target, activeContextTarget)
      ? contextState.update
      : null;
  const activeSummary =
    activeDetail && activeDetail.id === sessionId
      ? activeDetail
      : sessions.find((session) => session.id === sessionId);

  return {
    config,
    initError: initErrorMessage(configLoad, sessionError),
    busy,
    sessions,
    sessionId,
    activeDetail,
    activeSummary,
    activeModel,
    modelOptions: config?.models ?? [],
    sessionShell,
    shellLabel,
    shellOptions,
    discoveryErrors: config?.discovery_errors ?? [],
    refreshingModels,
    contextWindow: activeContext?.contextWindow ?? null,
    contextWindowDefault: activeContext?.isDefault ?? false,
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
    applyActiveDetail,
    applyUsageContextWindow,
  };
}
