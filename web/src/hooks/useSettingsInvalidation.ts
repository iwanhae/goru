import { useCallback, useRef } from 'react';
import { settingsInvalidation } from '../state/settingsInvalidation';
import type { SettingsChangeKind } from '../state/settingsTypes';

interface UseSettingsInvalidationOptions {
  refreshConfig: (options?: { refreshModels?: boolean }) => Promise<void>;
  refreshQuotas: (force?: boolean) => Promise<void> | void;
}

export function useSettingsInvalidation({
  refreshConfig,
  refreshQuotas,
}: UseSettingsInvalidationOptions): (kind: SettingsChangeKind) => void {
  const optionsRef = useRef({ refreshConfig, refreshQuotas });
  optionsRef.current = { refreshConfig, refreshQuotas };
  return useCallback((kind: SettingsChangeKind) => {
    const plan = settingsInvalidation(kind);
    const current = optionsRef.current;
    if (plan.refreshConfig) {
      void current.refreshConfig({ refreshModels: plan.refreshModels });
    }
    if (plan.refreshQuotas) {
      void current.refreshQuotas(true);
    }
  }, []);
}
