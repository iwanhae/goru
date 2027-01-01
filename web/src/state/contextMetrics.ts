import type { ContextWindowUpdate } from './types.ts';

export type ContextWindowOrigin = 'detail' | 'config' | 'settings' | 'usage';

export interface ContextWindowTarget {
  sessionId: string | null;
  model: string;
}

export interface ContextWindowState {
  update: ContextWindowUpdate | null;
  origin: ContextWindowOrigin | null;
  target: ContextWindowTarget;
}

export const EMPTY_CONTEXT_WINDOW_STATE: ContextWindowState = {
  update: null,
  origin: null,
  target: { sessionId: null, model: '' },
};

interface ContextWindowSource {
  context_window: number;
  context_window_default?: boolean;
}

export function sameContextWindowTarget(
  a: ContextWindowTarget,
  b: ContextWindowTarget,
): boolean {
  return a.sessionId === b.sessionId && a.model === b.model;
}

export function deriveContextWindow(
  source: ContextWindowSource | undefined,
): ContextWindowUpdate | null {
  if (!source || !Number.isFinite(source.context_window) || source.context_window <= 0) {
    return null;
  }
  return {
    contextWindow: source.context_window,
    isDefault: Boolean(source.context_window_default),
  };
}

export function applyContextWindowUpdate(
  current: ContextWindowState,
  next: ContextWindowUpdate | null,
  origin: ContextWindowOrigin,
  target: ContextWindowTarget,
  activeTarget: ContextWindowTarget,
): ContextWindowState {
  if (!next || !sameContextWindowTarget(target, activeTarget)) return current;
  return { update: next, origin, target };
}

export function formatTokensCompact(n: number): string {
  if (n >= 999_950) {
    const val = Math.round(n / 100_000) / 10;
    return `${Number.isInteger(val) ? val : val.toFixed(1)}M`;
  }
  if (n >= 1000) {
    const val = Math.round(n / 100) / 10;
    return `${Number.isInteger(val) ? val : val.toFixed(1)}k`;
  }
  return String(n);
}
