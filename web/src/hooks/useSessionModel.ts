import { useRef, type RefObject } from 'react';
import { patchSession } from '../api/client';
import { deriveContextWindow } from '../state/contextMetrics';
import { sessionTargetFor, type SessionTarget } from '../state/sessionTarget';
import type { SessionFieldChangeSource } from '../state/optimisticField';
import type { Config, ContextWindowUpdate, SessionListRefresh } from '../state/types';
import { useOptimisticSessionField } from './useOptimisticSessionField';

interface UseSessionModelOptions {
  sessionIdRef: RefObject<string | null>;
  sessionModelRef: RefObject<string>;
  config: Config | null;
  applyContextWindow: (
    update: ContextWindowUpdate | null,
    target: SessionTarget,
    source: SessionFieldChangeSource,
  ) => void;
  refreshSessions: () => Promise<SessionListRefresh>;
  onError: (message: string) => void;
}

export function useSessionModel({
  sessionIdRef,
  sessionModelRef,
  config,
  applyContextWindow,
  refreshSessions,
  onError,
}: UseSessionModelOptions) {
  const configRef = useRef(config);
  configRef.current = config;

  const contextFor = (sessionId: string | null, model: string) => {
    const target = sessionTargetFor(sessionId, model, configRef.current);
    const option = configRef.current?.models?.find((candidate) => candidate.id === target.model);
    return { target, update: deriveContextWindow(option) };
  };

  const field = useOptimisticSessionField<string>({
    sessionIdRef,
    valueRef: sessionModelRef,
    initialValue: '',
    normalize: (value) => value || '',
    persist: async (sessionId, model) => {
      const summary = await patchSession(sessionId, { model });
      return summary.model || '';
    },
    refreshSessions,
    errorLabel: 'the new model',
    onError,
    onValueChange: (model, source, sessionId) => {
      const context = contextFor(sessionId, model);
      applyContextWindow(context.update, context.target, source);
    },
  });

  return {
    sessionModel: field.value,
    applyModel: field.applyPersisted,
    changeModel: field.change,
    isModelPending: field.isPending,
  };
}
