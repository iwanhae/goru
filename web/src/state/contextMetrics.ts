import type { ContextWindowUpdate } from './types.ts';

export const DEFAULT_CONTEXT_WINDOW: ContextWindowUpdate = { contextWindow: 128000, isDefault: true };

interface ContextWindowSource {
  context_window: number;
  context_window_default?: boolean;
}

export function deriveContextWindow(source: ContextWindowSource | undefined): ContextWindowUpdate {
  return source
    ? { contextWindow: source.context_window, isDefault: Boolean(source.context_window_default) }
    : DEFAULT_CONTEXT_WINDOW;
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
