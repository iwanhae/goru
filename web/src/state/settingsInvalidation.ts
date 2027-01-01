import type { SettingsChangeKind } from './settingsTypes.ts';

interface SettingsInvalidation {
  refreshConfig: boolean;
  refreshModels: boolean;
  refreshQuotas: boolean;
}

interface SettingsInvalidationHandlers {
  refreshConfig: (options?: { refreshModels?: boolean }) => Promise<void> | void;
  refreshQuotas: (force?: boolean) => Promise<void> | void;
}

const INVALIDATION_BY_KIND: Record<SettingsChangeKind, SettingsInvalidation> = {
  provider: { refreshConfig: true, refreshModels: true, refreshQuotas: true },
  model: { refreshConfig: true, refreshModels: true, refreshQuotas: false },
  agent: { refreshConfig: true, refreshModels: false, refreshQuotas: false },
  tools: { refreshConfig: false, refreshModels: false, refreshQuotas: false },
  server: { refreshConfig: false, refreshModels: false, refreshQuotas: false },
};

export function settingsInvalidation(kind: SettingsChangeKind): SettingsInvalidation {
  return INVALIDATION_BY_KIND[kind];
}

export function runSettingsInvalidation(
  plan: SettingsInvalidation,
  handlers: SettingsInvalidationHandlers,
): void {
  if (plan.refreshConfig) {
    void handlers.refreshConfig({ refreshModels: plan.refreshModels });
  }
  if (plan.refreshQuotas) {
    void handlers.refreshQuotas(true);
  }
}
