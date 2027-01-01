import { sameSessionTarget, type SessionTarget } from './sessionTarget.ts';
import type { ContextWindowUpdate } from './types.ts';

export interface ContextWindowState {
  update: ContextWindowUpdate | null;
  target: SessionTarget | null;
}

export interface TargetedContextWindowUpdate {
  update: ContextWindowUpdate | null;
  target: SessionTarget;
}

export const EMPTY_CONTEXT_WINDOW_STATE: ContextWindowState = {
  update: null,
  target: null,
};

interface ContextWindowSource {
  context_window: number;
  context_window_default?: boolean;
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
  incoming: TargetedContextWindowUpdate | null,
  activeTarget: SessionTarget,
): ContextWindowState {
  if (!incoming?.update || !sameSessionTarget(incoming.target, activeTarget)) return current;
  return { update: incoming.update, target: incoming.target };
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
