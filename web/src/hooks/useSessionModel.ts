import { useCallback, useRef, useState, type RefObject } from 'react';
import { patchSession } from '../api/client';
import { errorMessage } from '../state/errors';
import {
  createModelPickQueue,
  deriveContextWindow,
  type ModelPick,
} from '../state/workspace';
import type { Config, ContextWindowUpdate } from '../state/types';
import type { SessionListRefresh } from './useSessionList';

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

  handlersRef.current = {
    persist: async (pick) => {
      const summary = await patchSession(pick.sessionId, { model: pick.model });
      if (sessionIdRef.current === pick.sessionId) {
        persistedModelRef.current = summary.model || '';
      }
      await refreshSessions();
    },
    fail: (pick, reason) => {
      const showingPick =
        sessionIdRef.current === pick.sessionId && sessionModelRef.current === pick.model;
      if (showingPick) {
        applyContextWindow(deriveContextWindow(optionFor(persistedModelRef.current)));
        showModel(persistedModelRef.current);
      }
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
