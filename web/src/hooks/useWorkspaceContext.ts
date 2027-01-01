import { useCallback, useRef, useState, type RefObject } from 'react';
import {
  EMPTY_CONTEXT_WINDOW_STATE,
  applyContextWindowUpdate,
  type ContextWindowState,
} from '../state/contextMetrics';
import {
  INITIAL_DETAIL_REVISION,
  bumpDetailRevision,
  captureDetailRevision,
  freshDetailFields,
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
  const revisionRef = useRef<DetailRevision>(INITIAL_DETAIL_REVISION);
  const pendingSaveRef = useRef<SessionTarget | null>(null);

  const currentTarget = useCallback(
    () => sessionTargetFor(sessionIdRef.current, sessionModelRef.current, configRef.current),
    [configRef, sessionModelRef, sessionIdRef],
  );

  const applyIncoming = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget, activeTarget: SessionTarget) => {
      setContextState((current) =>
        applyContextWindowUpdate(current, { update, target }, activeTarget),
      );
    },
    [],
  );

  const applyConfigContext = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget) => {
      applyIncoming(update, target, currentTarget());
    },
    [applyIncoming, currentTarget],
  );

  const applyModelContextWindow = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget, source: SessionFieldChangeSource) => {
      if (source === 'persisted') return;
      revisionRef.current = bumpDetailRevision(revisionRef.current, 'model', 'context');
      applyIncoming(update, target, currentTarget());
    },
    [applyIncoming, currentTarget],
  );

  const markShellChange = useCallback((source: SessionFieldChangeSource) => {
    if (source === 'persisted') return;
    revisionRef.current = bumpDetailRevision(revisionRef.current, 'shell');
  }, []);

  const beginContextSave = useCallback((target: SessionTarget) => {
    revisionRef.current = bumpDetailRevision(revisionRef.current, 'context');
    pendingSaveRef.current = target;
  }, []);

  const endContextSave = useCallback((target: SessionTarget) => {
    if (pendingSaveRef.current === target) pendingSaveRef.current = null;
  }, []);

  const applySavedContextWindow = useCallback(
    (update: ContextWindowUpdate, target: SessionTarget) => {
      revisionRef.current = bumpDetailRevision(revisionRef.current, 'context');
      applyIncoming(update, target, currentTarget());
    },
    [applyIncoming, currentTarget],
  );

  const applyDetailContextWindow = useCallback(
    (update: ContextWindowUpdate | null, target: SessionTarget) => {
      applyIncoming(update, target, currentTarget());
    },
    [applyIncoming, currentTarget],
  );

  const applyUsageContextWindow = useCallback(
    (update: ContextWindowUpdate, sessionId?: string | null) => {
      if (sessionId && sessionId !== sessionIdRef.current) return;
      const activeTarget = currentTarget();
      const target = { sessionId: activeTarget.sessionId, model: activeTarget.model };
      applyIncoming(update, target, activeTarget);
    },
    [applyIncoming, currentTarget, sessionIdRef],
  );

  const captureRevision = useCallback(
    () => captureDetailRevision(revisionRef.current),
    [],
  );

  const freshFieldsFor = useCallback(
    (detail: SessionDetail, captured: DetailRevision): FreshDetailFields =>
      freshDetailFields(captured, revisionRef.current, {
        model: isModelPending(detail.id),
        shell: isShellPending(detail.id),
        context:
          pendingSaveRef.current !== null && pendingSaveRef.current.sessionId === detail.id,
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
    beginContextSave,
    endContextSave,
    applySavedContextWindow,
    applyDetailContextWindow,
    applyUsageContextWindow,
    captureDetailRevision: captureRevision,
    freshFieldsFor,
  };
}
