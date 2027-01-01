import type { SettingsChangeKind } from './settingsTypes.ts';

export interface SettingsInvalidation {
  refreshConfig: boolean;
  refreshModels: boolean;
  refreshQuotas: boolean;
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
