import { useCallback, useRef, useState, type RefObject } from 'react';
import { fetchConfig } from '../api/client';
import { errorMessage } from '../state/errors';
import type { ContextWindowTarget } from '../state/contextMetrics';
import {
  applyIfNewest,
  contextWindowFromConfig,
  createRequestSequence,
  effectiveSessionModel,
} from '../state/workspace';
import type { Config, ConfigLoad, ContextWindowUpdate } from '../state/types';

interface UseWorkspaceConfigOptions {
  sessionIdRef: RefObject<string | null>;
  sessionModelRef: RefObject<string>;
  applyContext: (update: ContextWindowUpdate | null, target: ContextWindowTarget) => void;
  onError: (message: string) => void;
}

export function useWorkspaceConfig(options: UseWorkspaceConfigOptions) {
  const [configLoad, setConfigLoad] = useState<ConfigLoad>({ status: 'pending' });
  const [refreshingModels, setRefreshingModels] = useState<boolean>(false);
  const [configRequests] = useState(createRequestSequence);
  const refreshingModelsRef = useRef(0);
  const optionsRef = useRef(options);
  optionsRef.current = options;
  const config = configLoad.status === 'ready' ? configLoad.config : null;
  const configRef = useRef<Config | null>(null);
  configRef.current = config;

  const applyReadyConfig = useCallback((nextConfig: Config) => {
    const current = optionsRef.current;
    configRef.current = nextConfig;
    setConfigLoad({ status: 'ready', config: nextConfig });
    const target = {
      sessionId: current.sessionIdRef.current,
      model: effectiveSessionModel(
        current.sessionModelRef.current,
        nextConfig.default_model,
      ),
    };
    current.applyContext(contextWindowFromConfig(nextConfig, current.sessionModelRef.current), target);
  }, []);

  const failInitialConfig = useCallback((error: string) => {
    setConfigLoad({ status: 'failed', error });
  }, []);

  const refreshConfig = useCallback(
    async ({ refreshModels: force = false }: { refreshModels?: boolean } = {}) => {
      const ticket = configRequests.next();
      if (force) {
        refreshingModelsRef.current += 1;
        setRefreshingModels(true);
      }
      try {
        const nextConfig = await fetchConfig(force);
        await applyIfNewest(configRequests, ticket, nextConfig, (next) => {
          applyReadyConfig(next);
        });
      } catch (err) {
        if (configRequests.isCurrent(ticket)) {
          optionsRef.current.onError(errorMessage(err));
        }
      } finally {
        if (force) {
          refreshingModelsRef.current = Math.max(0, refreshingModelsRef.current - 1);
          if (refreshingModelsRef.current === 0) setRefreshingModels(false);
        }
      }
    },
    [configRequests, applyReadyConfig],
  );

  const refreshModels = useCallback(
    () => refreshConfig({ refreshModels: true }),
    [refreshConfig],
  );

  return {
    config,
    configRef,
    configLoad,
    configRequests,
    applyReadyConfig,
    failInitialConfig,
    refreshConfig,
    refreshModels,
    refreshingModels,
  };
}
