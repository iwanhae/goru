import { useCallback, useRef, useState, type RefObject } from 'react';
import { patchSession } from '../api/client';
import { errorMessage } from '../state/errors';
import { deriveContextWindow } from '../state/contextMetrics';
import {
  createModelPickQueue,
  effectiveSessionModel,
  sessionListRefreshFailed,
  settleFailedPick,
  settlePersistedPick,
  type ModelPick,
  type ModelSettlement,
  type ModelView,
} from '../state/workspace';
import type { Config, ContextWindowUpdate, SessionListRefresh } from '../state/types';

interface UseSessionModelOptions {
  sessionIdRef: RefObject<string | null>;
  config: Config | null;
  applyContextWindow: (update: ContextWindowUpdate) => void;
  refreshSessions: () => Promise<SessionListRefresh>;
  onError: (message: string) => void;
}

interface ModelPickHandlers {
  persist: (pick: ModelPick) => Promise<void>;
  fail: (pick: ModelPick, reason: unknown) => void;
}

const noPickHandlers: ModelPickHandlers = {
  persist: async () => undefined,
  fail: () => undefined,
};

export function useSessionModel({
  sessionIdRef,
  config,
  applyContextWindow,
  refreshSessions,
  onError,
}: UseSessionModelOptions) {
  const [sessionModel, setSessionModel] = useState('');
  const sessionModelRef = useRef('');
  sessionModelRef.current = sessionModel;
  const persistedModelRef = useRef('');
  const handlersRef = useRef<ModelPickHandlers>(noPickHandlers);
  const [picks] = useState(() =>
    createModelPickQueue(
      (pick) => handlersRef.current.persist(pick),
      (pick, reason) => handlersRef.current.fail(pick, reason),
    ),
  );

  const optionFor = useCallback(
    (model: string) => config?.models?.find((m) => m.id === model),
    [config],
  );

  const showModel = useCallback((model: string) => {
    sessionModelRef.current = model;
    setSessionModel(model);
  }, []);

  const applyModel = useCallback(
    (model: string | undefined) => {
      persistedModelRef.current = model || '';
      showModel(model || '');
    },
    [showModel],
  );

  const currentView = (): ModelView => ({
    shown: { sessionId: sessionIdRef.current, model: sessionModelRef.current },
    persistedModel: persistedModelRef.current,
  });

  const applySettlement = ({ persistedModel, shownModel }: ModelSettlement) => {
    if (persistedModel !== null) persistedModelRef.current = persistedModel;
    if (shownModel === null) return;
    const effectiveModel = effectiveSessionModel(shownModel, config?.default_model);
    applyContextWindow(deriveContextWindow(optionFor(effectiveModel)));
    showModel(shownModel);
  };

  handlersRef.current = {
    persist: async (pick) => {
      const summary = await patchSession(pick.sessionId, { model: pick.model });
      const settlement = settlePersistedPick(
        currentView(),
        pick,
        summary.model || '',
        picks.isLatest(pick),
      );
      applySettlement(settlement);
      const refresh = await refreshSessions();
      if (!refresh.ok) {
        onError(sessionListRefreshFailed('updated', 'the new model', refresh.reason));
      }
    },
    fail: (pick, reason) => {
      applySettlement(settleFailedPick(currentView(), pick));
      onError(errorMessage(reason));
    },
  };

  const changeModel = useCallback(
    (nextModel: string) => {
      applyContextWindow(deriveContextWindow(optionFor(nextModel)));
      showModel(nextModel);
      const sessionId = sessionIdRef.current;
      if (sessionId) picks.enqueue(sessionId, nextModel);
    },
    [applyContextWindow, optionFor, picks, sessionIdRef, showModel],
  );

  return { sessionModel, sessionModelRef, applyModel, changeModel };
}
