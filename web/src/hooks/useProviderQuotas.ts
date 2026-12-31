import { useCallback, useEffect, useRef, useState } from 'react';
import { fetchProviderQuotas } from '../api/client';
import {
  INITIAL_PROVIDER_QUOTA_STATE,
  createProviderQuotaController,
  type ProviderQuotaController,
} from '../state/providerQuota';
import type { ProviderQuotaState } from '../state/types';

export function useProviderQuotas() {
  const [state, setState] = useState<ProviderQuotaState>(INITIAL_PROVIDER_QUOTA_STATE);
  const controllerRef = useRef<ProviderQuotaController | null>(null);

  useEffect(() => {
    const controller = createProviderQuotaController({
      fetchQuotas: fetchProviderQuotas,
      commit: setState,
    });
    controllerRef.current = controller;
    return () => {
      controllerRef.current = null;
      controller.dispose();
    };
  }, []);

  const refresh = useCallback(
    (force = false) => controllerRef.current?.refresh(force) ?? Promise.resolve(),
    [],
  );

  return { state, refresh };
}
