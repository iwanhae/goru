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
import { deriveContextWindow } from '../state/contextMetrics';
import type { DetailRevision } from '../state/detailFreshness';
import type { SessionFieldChangeSource } from '../state/optimisticField';
import { sessionTargetFor, type SessionTarget } from '../state/sessionTarget';
import {
  createRequestSequence,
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
import { useWorkspaceContext } from './useWorkspaceContext';

export function useWorkspace(callbacks: UseWorkspaceCallbacks) {
  const [sessionError, setSessionError] = useState<string | null>(null);
  const { sessions, refreshSessions } = useSessionList();
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [activeDetail, setActiveDetail] = useState<SessionDetail | null>(null);
  const [pending, setPending] = useState(0);
  const [activations] = useState(createRequestSequence);

  const callbacksRef = useRef(callbacks);
  callbacksRef.current = callbacks;
  const sessionIdRef = useRef<string | null>(null);
  sessionIdRef.current = sessionId;
  const sessionModelRef = useRef('');
  const contextRef = useRef<ReturnType<typeof useWorkspaceContext> | null>(null);

  const applyConfigContext = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget) => {
      contextRef.current?.applyConfigContext(update, target);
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
    (update: ContextWindowUpdate | null, target: SessionTarget, source: SessionFieldChangeSource) => {
      contextRef.current?.applyModelContextWindow(update, target, source);
    },
    [],
  );

  const { sessionModel, applyModel, changeModel, isModelPending } = useSessionModel({
    sessionIdRef,
    sessionModelRef,
    config,
    applyContextWindow: applyModelContextWindow,
    refreshSessions,
    onError: callbacks.onWorkspaceError,
  });
  const { sessionShell, shellLabel, shellOptions, applyShell, changeShell, isShellPending } =
    useSessionShell({
      sessionIdRef,
      config,
      refreshSessions,
      onError: callbacks.onWorkspaceError,
      onValueChange: (_value, source, sessionId) => {
        contextRef.current?.markShellChange(source, sessionId);
      },
    });

  const workspaceContext = useWorkspaceContext({
    sessionIdRef,
    sessionModelRef,
    configRef,
    isModelPending,
    isShellPending,
  });
  contextRef.current = workspaceContext;
  const {
    currentTarget,
    applySavedContextWindow,
    beginContextSave,
    endContextSave,
    captureDetailRevision: captureWorkspaceRevision,
    freshFieldsFor,
    applyDetailContextWindow,
    applyUsageContextWindow,
    contextWindow,
    contextWindowDefault,
  } = workspaceContext;

  const applyActiveDetail = useCallback(
    (detail: SessionDetail, origin: ActiveDetailOrigin, revision: DetailRevision) => {
      if ((origin === 'poll' || origin === 'snapshot') && detail.id !== sessionIdRef.current) {
        return;
      }
      const fresh = freshFieldsFor(detail, revision);
      sessionIdRef.current = detail.id;
      setSessionId(detail.id);
      setActiveDetail(detail);
      if (fresh.model) applyModel(detail.model, detail.id);
      if (fresh.shell) applyShell(detail.shell, detail.id);
      if (fresh.context) {
        applyDetailContextWindow(
          deriveContextWindow(detail),
          sessionTargetFor(detail.id, detail.model ?? '', configRef.current),
        );
      }
      persistActiveSessionId(detail.id);
      setSessionError(null);
      if (origin === 'open') callbacksRef.current.onSessionLoaded(detail);
      else if (origin === 'new') callbacksRef.current.onSessionReset();
      else if (origin === 'poll') callbacksRef.current.onSessionSynced(detail);
    },
    [applyDetailContextWindow, applyModel, applyShell, configRef, freshFieldsFor],
  );

  const clearActiveSession = useCallback(() => {
    sessionIdRef.current = null;
    setSessionId(null);
    setActiveDetail(null);
    clearActiveSessionId();
    callbacksRef.current.onSessionReset();
  }, []);

  const { savingCtxWindow, saveContextWindow } = useContextWindowSave({
    configRequests,
    activeModelTarget: currentTarget,
    applyContextWindow: applySavedContextWindow,
    applyConfig: applyReadyConfig,
    onSaveStart: beginContextSave,
    onSaveEnd: endContextSave,
    onError: (message) => callbacksRef.current.onWorkspaceError(message),
  });

  const closeMobileSidebar = useCallback(() => {
    if (isMobileViewport(window.innerWidth)) {
      callbacksRef.current.onMobileCloseSidebar();
    }
  }, []);

  const fetchWithRevision = useCallback(
    async (work: () => Promise<SessionDetail>, sessionIdForRevision: string | null) => {
      const revision = captureWorkspaceRevision(sessionIdForRevision);
      const detail = await work();
      return { detail, revision };
    },
    [captureWorkspaceRevision],
  );

  const openSession = useCallback(
    async (id: string) => {
      const ticket = activations.next();
      beginWork();
      try {
        await runActivation(
          activations,
          ticket,
          () => fetchWithRevision(() => getSession(id), id),
          ({ detail, revision }) => {
            applyActiveDetail(detail, 'open', revision);
            closeMobileSidebar();
          },
        );
      } finally {
        endWork();
      }
    },
    [activations, applyActiveDetail, beginWork, closeMobileSidebar, endWork, fetchWithRevision],
  );

  const startNewSession = useCallback(
    async (preferredModel?: string) => {
      const ticket = activations.next();
      beginWork();
      try {
        const created = await runActivation(
          activations,
          ticket,
          () => fetchWithRevision(() => createSession(preferredModel), null),
          ({ detail, revision }) => applyActiveDetail(detail, 'new', revision),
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
      fetchWithRevision,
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
        () => fetchWithRevision(() => createSession(sessionModelRef.current || undefined), null),
        ({ detail, revision }) => applyActiveDetail(detail, 'create', revision),
        () => {
          void refreshAfterCreate();
        },
      );
      return created.detail.id;
    } finally {
      endWork();
    }
  }, [activations, applyActiveDetail, beginWork, endWork, fetchWithRevision, refreshAfterCreate, sessionModelRef]);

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

  const activeModel = sessionTargetFor(sessionId, sessionModel, config).model;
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
    applyActiveDetail,
    applyUsageContextWindow,
    captureDetailRevision: captureWorkspaceRevision,
  };
}
