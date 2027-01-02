import { useCallback, useRef, useState, type RefObject } from 'react';
import {
  EMPTY_CONTEXT_WINDOW_STATE,
  applyContextWindowUpdate,
  type ContextWindowState,
} from '../state/contextMetrics';
import {
  INITIAL_DETAIL_FRESHNESS,
  beginContextSave,
  captureDetailRevision,
  endContextSave,
  freshFieldsForDetail,
  recordDetailContextUpdate,
  recordLocalContextUpdate,
  recordModelChange,
  recordShellChange,
  type DetailFreshness,
  type DetailRevision,
  type FreshDetailFields,
} from '../state/detailFreshness';
import type { SessionFieldChangeSource } from '../state/optimisticField';
import {
  sameSessionTarget,
  sessionTargetFor,
  type SessionTarget,
} from '../state/sessionTarget';
import type { Config, ContextWindowUpdate, SessionDetail } from '../state/types';

interface UseWorkspaceContextOptions {
  sessionIdRef: RefObject<string | null>;
  sessionModelRef: RefObject<string>;
  configRef: RefObject<Config | null>;
  isModelPending: (sessionId: string | null) => boolean;
  isShellPending: (sessionId: string | null) => boolean;
}

export function useWorkspaceContext(options: UseWorkspaceContextOptions) {
  const { sessionIdRef, sessionModelRef, configRef, isModelPending, isShellPending } = options;
  const [contextState, setContextState] = useState<ContextWindowState>(EMPTY_CONTEXT_WINDOW_STATE);
  const freshnessRef = useRef<DetailFreshness>(INITIAL_DETAIL_FRESHNESS);

  const currentTarget = useCallback(
    () => sessionTargetFor(sessionIdRef.current, sessionModelRef.current, configRef.current),
    [configRef, sessionModelRef, sessionIdRef],
  );

  const applyLocalContextUpdate = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget, activeTarget: SessionTarget) => {
      const recorded = recordLocalContextUpdate(
        freshnessRef.current,
        update,
        target,
        activeTarget,
      );
      freshnessRef.current = recorded.freshness;
      if (!recorded.apply) return;
      setContextState((current) =>
        applyContextWindowUpdate(current, { update, target }, activeTarget),
      );
    },
    [],
  );

  const applyDetailContextUpdate = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget, activeTarget: SessionTarget) => {
      const recorded = recordDetailContextUpdate(
        freshnessRef.current,
        update,
        target,
        activeTarget,
      );
      freshnessRef.current = recorded.freshness;
      if (!recorded.apply) return;
      setContextState((current) =>
        applyContextWindowUpdate(current, { update, target }, activeTarget),
      );
    },
    [],
  );

  const applyConfigContext = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget) => {
      applyLocalContextUpdate(update, target, currentTarget());
    },
    [applyLocalContextUpdate, currentTarget],
  );

  const applyModelContextWindow = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget, source: SessionFieldChangeSource) => {
      if (source === 'persisted') return;
      freshnessRef.current = recordModelChange(
        freshnessRef.current,
        target.sessionId,
        source,
      );
      applyLocalContextUpdate(update, target, currentTarget());
    },
    [applyLocalContextUpdate, currentTarget],
  );

  const markShellChange = useCallback(
    (source: SessionFieldChangeSource, sessionId: string | null) => {
      freshnessRef.current = recordShellChange(freshnessRef.current, sessionId, source);
    },
    [],
  );

  const beginContextSaveState = useCallback((target: SessionTarget) => {
    freshnessRef.current = beginContextSave(freshnessRef.current, target);
  }, []);

  const endContextSaveState = useCallback((target: SessionTarget) => {
    freshnessRef.current = endContextSave(freshnessRef.current, target);
  }, []);

  const applySavedContextWindow = useCallback(
    (update: ContextWindowUpdate, target: SessionTarget) => {
      applyLocalContextUpdate(update, target, currentTarget());
    },
    [applyLocalContextUpdate, currentTarget],
  );

  const applyDetailContextWindow = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget) => {
      applyDetailContextUpdate(update, target, currentTarget());
    },
    [applyDetailContextUpdate, currentTarget],
  );

  const applyUsageContextWindow = useCallback(
    (update: ContextWindowUpdate, sessionId?: string | null) => {
      if (sessionId && sessionId !== sessionIdRef.current) return;
      const activeTarget = currentTarget();
      const target = { sessionId: activeTarget.sessionId, model: activeTarget.model };
      const recorded = recordLocalContextUpdate(
        freshnessRef.current,
        update,
        target,
        activeTarget,
      );
      freshnessRef.current = recorded.freshness;
      if (!recorded.apply) return;
      setContextState((current) => {
        const merged =
          current.update && current.update.contextWindow === update.contextWindow
            ? { ...update, isDefault: current.update.isDefault }
            : update;
        return applyContextWindowUpdate(current, { update: merged, target }, activeTarget);
      });
    },
    [currentTarget, sessionIdRef],
  );

  const captureRevision = useCallback(
    (sessionId: string | null) => captureDetailRevision(freshnessRef.current, sessionId),
    [],
  );

  const freshFieldsFor = useCallback(
    (detail: SessionDetail, captured: DetailRevision): FreshDetailFields =>
      freshFieldsForDetail(freshnessRef.current, detail.id, captured, {
        model: isModelPending(detail.id),
        shell: isShellPending(detail.id),
      }),
    [isModelPending, isShellPending],
  );

  const activeContext =
    contextState.update &&
    contextState.target &&
    sameSessionTarget(contextState.target, currentTarget())
      ? contextState.update
      : null;

  return {
    contextWindow: activeContext?.contextWindow ?? null,
    contextWindowDefault: activeContext?.isDefault ?? false,
    currentTarget,
    applyConfigContext,
    applyModelContextWindow,
    markShellChange,
    beginContextSave: beginContextSaveState,
    endContextSave: endContextSaveState,
    applySavedContextWindow,
    applyDetailContextWindow,
    applyUsageContextWindow,
    captureDetailRevision: captureRevision,
    freshFieldsFor,
  };
}
