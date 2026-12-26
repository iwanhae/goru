import { DEFAULT_CONTEXT_WINDOW } from './timeline.ts';
import type { ContextWindowUpdate } from './types.ts';

export interface RequestSequence {
  next(): number;
  isCurrent(ticket: number): boolean;
}

export function createRequestSequence(): RequestSequence {
  let latest = 0;
  return {
    next: () => {
      latest += 1;
      return latest;
    },
    isCurrent: (ticket) => ticket === latest,
  };
}

export interface ContextWindowSource {
  context_window?: number;
  context_window_default?: boolean;
}

export function deriveContextWindow(
  source: ContextWindowSource | null | undefined,
): ContextWindowUpdate {
  if (source && typeof source.context_window === 'number' && source.context_window > 0) {
    return {
      contextWindow: source.context_window,
      isDefault: Boolean(source.context_window_default),
    };
  }
  return { contextWindow: DEFAULT_CONTEXT_WINDOW, isDefault: true };
}

export interface SessionModelTarget {
  sessionId: string | null;
  model: string;
}

export function isSameSessionModel(a: SessionModelTarget, b: SessionModelTarget): boolean {
  return a.sessionId === b.sessionId && a.model === b.model;
}
