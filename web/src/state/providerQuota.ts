import { errorMessage } from './errors.ts';
import type { ProviderQuota, ProviderQuotaState, ProviderQuotaWindow } from './types.ts';

export interface ProviderQuotaControllerDeps {
  fetchQuotas(refresh: boolean, signal?: AbortSignal): Promise<ProviderQuota[]>;
  commit(state: ProviderQuotaState): void;
}

export interface ProviderQuotaController {
  getState(): ProviderQuotaState;
  refresh(force: boolean): Promise<void>;
  dispose(): void;
}

export const INITIAL_PROVIDER_QUOTA_STATE: ProviderQuotaState = {
  status: 'idle',
  providers: [],
};

export function mergeProviderQuotas(
  previous: ProviderQuota[],
  next: ProviderQuota[],
): ProviderQuota[] {
  return next.map((provider) => {
    if ((provider.windows?.length ?? 0) > 0 || !provider.error) return provider;
    const prior = previous.find((entry) => entry.provider === provider.provider);
    if (!prior?.windows?.length) return provider;
    return { ...provider, windows: prior.windows };
  });
}

export function createProviderQuotaController(
  deps: ProviderQuotaControllerDeps,
): ProviderQuotaController {
  let state = INITIAL_PROVIDER_QUOTA_STATE;
  let running: Promise<void> | null = null;
  let pendingForce = false;
  let disposed = false;
  let abort: AbortController | null = null;

  const commit = (next: ProviderQuotaState) => {
    state = next;
    deps.commit(next);
  };

  const runOnce = async (force: boolean) => {
    const controller = new AbortController();
    abort = controller;
    commit({ status: 'loading', providers: state.providers });
    try {
      const providers = await deps.fetchQuotas(force, controller.signal);
      if (disposed || controller.signal.aborted) return;
      commit({ status: 'ready', providers: mergeProviderQuotas(state.providers, providers) });
    } catch (err) {
      if (disposed || controller.signal.aborted) return;
      commit({ status: 'error', providers: state.providers, error: errorMessage(err) });
    } finally {
      if (abort === controller) abort = null;
    }
  };

  const refresh = (force: boolean): Promise<void> => {
    if (disposed) return Promise.resolve();
    if (running) {
      if (force) pendingForce = true;
      return running;
    }
    running = (async () => {
      let nextForce = force;
      try {
        while (!disposed) {
          await runOnce(nextForce);
          if (!pendingForce) break;
          pendingForce = false;
          nextForce = true;
        }
      } finally {
        running = null;
      }
    })();
    return running;
  };

  const dispose = () => {
    disposed = true;
    abort?.abort();
    abort = null;
  };

  return {
    getState: () => state,
    refresh,
    dispose,
  };
}

export function clampQuotaPercent(value: number): number {
  if (!Number.isFinite(value)) return 0;
  return Math.min(100, Math.max(0, Math.round(value)));
}

export function quotaWindowLimited(window: ProviderQuotaWindow): boolean {
  return Boolean(window.limited) || clampQuotaPercent(window.used_pct) >= 100;
}

export function formatQuotaResetTime(resetsAt?: string): string {
  if (!resetsAt) return '';
  const date = new Date(resetsAt);
  if (Number.isNaN(date.getTime())) return '';
  const pad = (value: number) => String(value).padStart(2, '0');
  const day = `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())}`;
  const time = `${pad(date.getUTCHours())}:${pad(date.getUTCMinutes())}`;
  return `Resets ${day} ${time} UTC`;
}

export function quotaWindowDescription(
  provider: string,
  window: ProviderQuotaWindow,
): string {
  const pct = clampQuotaPercent(window.used_pct);
  const parts = [`${provider} ${window.label}: ${pct}% used`];
  if (quotaWindowLimited(window)) parts.push('limited');
  const reset = formatQuotaResetTime(window.resets_at);
  if (reset) parts.push(reset);
  return parts.join(', ');
}
