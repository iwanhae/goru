export interface SessionFieldTarget<T extends string = string> {
  sessionId: string | null;
  value: T;
}

export function sameSessionFieldTarget<T extends string>(
  a: SessionFieldTarget<T>,
  b: SessionFieldTarget<T>,
): boolean {
  return a.sessionId === b.sessionId && a.value === b.value;
}

export interface FieldPatch<T extends string> {
  sessionId: string;
  value: T;
}

export interface FieldPatchQueue<T extends string> {
  enqueue(sessionId: string, value: T): void;
  isLatest(patch: FieldPatch<T>): boolean;
  isPending(sessionId: string): boolean;
}

export type SessionFieldChangeSource = 'local' | 'persisted' | 'settlement';

export function createFieldPatchQueue<T extends string>(
  persist: (patch: FieldPatch<T>) => Promise<unknown>,
  onFailed: (patch: FieldPatch<T>, reason: unknown) => void,
): FieldPatchQueue<T> {
  let chain: Promise<void> = Promise.resolve();
  const latest = new Map<string, FieldPatch<T>>();
  const pending = new Map<string, number>();
  const isLatest = (patch: FieldPatch<T>) => latest.get(patch.sessionId) === patch;
  return {
    isLatest,
    isPending: (sessionId) => (pending.get(sessionId) ?? 0) > 0,
    enqueue(sessionId, value) {
      const patch: FieldPatch<T> = { sessionId, value };
      latest.set(sessionId, patch);
      pending.set(sessionId, (pending.get(sessionId) ?? 0) + 1);
      chain = chain.then(async () => {
        try {
          if (!isLatest(patch)) return;
          try {
            await persist(patch);
          } catch (reason) {
            if (isLatest(patch)) onFailed(patch, reason);
          }
        } finally {
          const remaining = (pending.get(sessionId) ?? 1) - 1;
          if (remaining > 0) pending.set(sessionId, remaining);
          else pending.delete(sessionId);
        }
      });
    },
  };
}

export interface FieldView<T extends string> {
  shown: SessionFieldTarget<T>;
  persisted: T;
}

export interface FieldSettlement<T extends string> {
  persisted?: T;
  shown?: T;
}

export interface SettlementEffect<T extends string> {
  persisted?: T;
  shown?: T;
  notifyUnchanged: boolean;
}

export function settlementEffect<T extends string>(
  settlement: FieldSettlement<T>,
): SettlementEffect<T> {
  if (settlement.shown !== undefined) {
    return { persisted: settlement.persisted, shown: settlement.shown, notifyUnchanged: false };
  }
  if (settlement.persisted !== undefined) {
    return { persisted: settlement.persisted, notifyUnchanged: true };
  }
  return { notifyUnchanged: false };
}

export function settlePersistedField<T extends string>(
  view: FieldView<T>,
  patch: FieldPatch<T>,
  persistedValue: T,
  latest: boolean,
  adoptNormalized = false,
): FieldSettlement<T> {
  if (view.shown.sessionId !== patch.sessionId) return {};
  const settlement: FieldSettlement<T> = { persisted: persistedValue };
  if (latest && (adoptNormalized || view.shown.value !== patch.value)) {
    settlement.shown = persistedValue;
  }
  return settlement;
}

export function settleFailedField<T extends string>(
  view: FieldView<T>,
  patch: FieldPatch<T>,
): FieldSettlement<T> {
  if (!sameSessionFieldTarget(view.shown, { sessionId: patch.sessionId, value: patch.value })) {
    return {};
  }
  return { shown: view.persisted };
}
