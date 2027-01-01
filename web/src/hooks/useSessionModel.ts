import { useRef, type RefObject } from 'react';
import { patchSession } from '../api/client';
import { deriveContextWindow } from '../state/contextMetrics';
import { effectiveSessionModel } from '../state/workspace';
import type { Config, ContextWindowUpdate, SessionListRefresh } from '../state/types';
import { useOptimisticSessionField } from './useOptimisticSessionField';

interface UseSessionModelOptions {
  sessionIdRef: RefObject<string | null>;
  sessionModelRef: RefObject<string>;
  config: Config | null;
  applyContextWindow: (update: ContextWindowUpdate | null, model: string) => void;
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

  const optionFor = (model: string) =>
    configRef.current?.models?.find((candidate) => candidate.id === model);

  const contextFor = (model: string) => {
    const effectiveModel = effectiveSessionModel(model, configRef.current?.default_model);
    return { model: effectiveModel, update: deriveContextWindow(optionFor(effectiveModel)) };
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
    onValueChange: (model) => {
      const context = contextFor(model);
      applyContextWindow(context.update, context.model);
    },
  });

  return {
    sessionModel: field.value,
    applyModel: field.applyPersisted,
    changeModel: field.change,
  };
}
