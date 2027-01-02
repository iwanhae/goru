import type { ContextWindowUpdate } from './types.ts';
import type { SettingsSnapshot } from './settingsTypes.ts';

export function modelContextUpdate(
  snapshot: SettingsSnapshot,
  model: string,
  fallback: number,
): ContextWindowUpdate {
  const entry = snapshot.models.find((item) => item.alias === model);
  if (!entry) return { contextWindow: fallback, isDefault: false };
  return { contextWindow: entry.effective_context_window, isDefault: entry.context_window === 0 };
}
