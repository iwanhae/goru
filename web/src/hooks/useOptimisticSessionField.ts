import { useCallback, useRef, useState, type RefObject } from 'react';
import { errorMessage } from '../state/errors';
import {
  createFieldPatchQueue,
  settleFailedField,
  settlePersistedField,
  settlementEffect,
  type FieldPatch,
  type FieldPatchQueue,
  type FieldSettlement,
  type FieldView,
  type SessionFieldChangeSource,
} from '../state/optimisticField';
import { sessionListRefreshFailed } from '../state/workspace';
import type { SessionListRefresh } from '../state/types';

interface OptimisticSessionFieldOptions<T extends string> {
  sessionIdRef: RefObject<string | null>;
  valueRef?: RefObject<T>;
  initialValue: T;
  normalize: (value: T | undefined) => T;
  persist: (sessionId: string, value: T) => Promise<T>;
  refreshSessions: () => Promise<SessionListRefresh>;
  errorLabel: string;
  onError: (message: string) => void;
  onValueChange?: (value: T, source: SessionFieldChangeSource) => void;
  adoptNormalized?: boolean;
  skipUnchanged?: boolean;
  requireSession?: boolean;
}

export function useOptimisticSessionField<T extends string>(
  options: OptimisticSessionFieldOptions<T>,
) {
  const optionsRef = useRef(options);
  optionsRef.current = options;

  const [value, setValue] = useState<T>(() => options.normalize(options.initialValue));
  const internalValueRef = useRef<T>(value);
  const valueRef = options.valueRef ?? internalValueRef;
  valueRef.current = value;
  const persistedRef = useRef<T>(value);

  const show = useCallback((next: T, source: SessionFieldChangeSource) => {
    const normalized = optionsRef.current.normalize(next);
    valueRef.current = normalized;
    setValue(normalized);
    optionsRef.current.onValueChange?.(normalized, source);
  }, [valueRef]);

  const applySettlement = useCallback(
    (settlement: FieldSettlement<T>) => {
      const effect = settlementEffect(settlement);
      if (effect.persisted !== undefined) persistedRef.current = effect.persisted;
      if (effect.shown !== undefined) {
        show(effect.shown, 'settlement');
      } else if (effect.notifyUnchanged) {
        optionsRef.current.onValueChange?.(valueRef.current, 'settlement');
      }
    },
    [show, valueRef],
  );

  const isLatestRef = useRef<(patch: FieldPatch<T>) => boolean>(() => false);
  const currentView = (): FieldView<T> => ({
    shown: { sessionId: optionsRef.current.sessionIdRef.current, value: valueRef.current },
    persisted: persistedRef.current,
  });

  const [queue] = useState<FieldPatchQueue<T>>(() => {
    const created = createFieldPatchQueue<T>(
      async (patch) => {
        const current = optionsRef.current;
        const persistedValue = await current.persist(patch.sessionId, patch.value);
        const settlement = settlePersistedField(
          currentView(),
          patch,
          persistedValue,
          isLatestRef.current(patch),
          current.adoptNormalized ?? false,
        );
        applySettlement(settlement);
        const refresh = await current.refreshSessions();
        if (!refresh.ok) {
          current.onError(
            sessionListRefreshFailed('updated', current.errorLabel, refresh.reason),
          );
        }
      },
      (patch, reason) => {
        applySettlement(settleFailedField(currentView(), patch));
        optionsRef.current.onError(errorMessage(reason));
      },
    );
    isLatestRef.current = created.isLatest;
    return created;
  });

  const applyPersisted = useCallback(
    (next: T | undefined) => {
      const normalized = optionsRef.current.normalize(next);
      persistedRef.current = normalized;
      show(normalized, 'persisted');
    },
    [show],
  );

  const change = useCallback(
    (next: T) => {
      const current = optionsRef.current;
      const normalized = current.normalize(next);
      if (current.skipUnchanged && normalized === valueRef.current) return;
      const sessionId = current.sessionIdRef.current;
      if (current.requireSession && !sessionId) return;
      show(normalized, 'local');
      if (sessionId) queue.enqueue(sessionId, normalized);
    },
    [queue, show, valueRef],
  );

  const isPending = useCallback(
    (sessionId: string | null) => sessionId !== null && queue.isPending(sessionId),
    [queue],
  );

  return { value, valueRef, applyPersisted, change, isPending };
}
