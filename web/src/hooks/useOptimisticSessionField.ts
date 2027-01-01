import { useCallback, useRef, useState, type RefObject } from 'react';
import { errorMessage } from '../state/errors';
import {
  applyPersistedSessionField,
  createFieldPatchQueue,
  createSessionFieldStore,
  sessionFieldView,
  setSessionFieldShown,
  settleFailedSessionField,
  settlePersistedSessionField,
  type FieldPatch,
  type FieldPatchQueue,
  type SessionFieldChangeSource,
  type SessionFieldSettlement,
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
  onValueChange?: (value: T, source: SessionFieldChangeSource, sessionId: string | null) => void;
  adoptNormalized?: boolean;
  skipUnchanged?: boolean;
  requireSession?: boolean;
}

export function useOptimisticSessionField<T extends string>(
  options: OptimisticSessionFieldOptions<T>,
) {
  const optionsRef = useRef(options);
  optionsRef.current = options;
  const [store] = useState(() =>
    createSessionFieldStore<T>(options.normalize(options.initialValue)),
  );
  const [, setVersion] = useState(0);
  const forceRender = useCallback(() => setVersion((current) => current + 1), []);
  const activeSessionId = options.sessionIdRef.current;
  const value = sessionFieldView(store, activeSessionId).shown.value;
  const internalValueRef = useRef<T>(value);
  const valueRef = options.valueRef ?? internalValueRef;
  valueRef.current = value;

  const syncActiveShown = useCallback(
    (sessionId: string | null, shown: T) => {
      if (sessionId !== optionsRef.current.sessionIdRef.current) return;
      valueRef.current = shown;
      forceRender();
    },
    [forceRender, valueRef],
  );

  const show = useCallback(
    (sessionId: string | null, next: T, source: SessionFieldChangeSource) => {
      const current = optionsRef.current;
      const normalized = current.normalize(next);
      setSessionFieldShown(store, sessionId, normalized);
      syncActiveShown(sessionId, normalized);
      current.onValueChange?.(normalized, source, sessionId);
    },
    [store, syncActiveShown],
  );

  const applySettlement = useCallback(
    (sessionId: string, result: SessionFieldSettlement<T>) => {
      const current = optionsRef.current;
      if (sessionId === current.sessionIdRef.current) {
        valueRef.current = result.shown;
        forceRender();
      }
      if (result.effect.shown !== undefined || result.effect.notifyUnchanged) {
        current.onValueChange?.(result.shown, 'settlement', sessionId);
      }
    },
    [forceRender, valueRef],
  );

  const isLatestRef = useRef<(patch: FieldPatch<T>) => boolean>(() => false);
  const [queue] = useState<FieldPatchQueue<T>>(() => {
    const created = createFieldPatchQueue<T>(
      async (patch) => {
        const current = optionsRef.current;
        const persistedValue = current.normalize(
          await current.persist(patch.sessionId, patch.value),
        );
        const result = settlePersistedSessionField(
          store,
          patch,
          persistedValue,
          isLatestRef.current(patch),
          current.adoptNormalized ?? false,
        );
        applySettlement(patch.sessionId, result);
        const refresh = await current.refreshSessions();
        if (!refresh.ok) {
          current.onError(
            sessionListRefreshFailed('updated', current.errorLabel, refresh.reason),
          );
        }
      },
      (patch, reason) => {
        const result = settleFailedSessionField(store, patch);
        applySettlement(patch.sessionId, result);
        optionsRef.current.onError(errorMessage(reason));
      },
    );
    isLatestRef.current = created.isLatest;
    return created;
  });

  const applyPersisted = useCallback(
    (next: T | undefined, sessionIdArg?: string | null) => {
      const current = optionsRef.current;
      const sessionId =
        sessionIdArg === undefined ? current.sessionIdRef.current : sessionIdArg;
      if (sessionId !== null && queue.isPending(sessionId)) return;
      const normalized = current.normalize(next);
      applyPersistedSessionField(store, sessionId, normalized);
      syncActiveShown(sessionId, normalized);
      current.onValueChange?.(normalized, 'persisted', sessionId);
    },
    [queue, store, syncActiveShown],
  );

  const change = useCallback(
    (next: T) => {
      const current = optionsRef.current;
      const normalized = current.normalize(next);
      const sessionId = current.sessionIdRef.current;
      const currentShown = sessionFieldView(store, sessionId).shown.value;
      if (current.skipUnchanged && normalized === currentShown) return;
      if (current.requireSession && !sessionId) return;
      show(sessionId, normalized, 'local');
      if (sessionId) queue.enqueue(sessionId, normalized);
    },
    [queue, show, store],
  );

  const isPending = useCallback(
    (sessionId: string | null) => sessionId !== null && queue.isPending(sessionId),
    [queue],
  );

  return { value, valueRef, applyPersisted, change, isPending };
}
