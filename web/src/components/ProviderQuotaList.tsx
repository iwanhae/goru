import { AlertTriangle, RefreshCw } from 'lucide-react';
import {
  clampQuotaPercent,
  formatQuotaResetTime,
  quotaWindowDescription,
  quotaWindowLimited,
} from '../state/providerQuota';
import type { ProviderQuotaState } from '../state/types';

export interface ProviderQuotaListProps {
  quota: ProviderQuotaState;
  onRefresh: () => void;
}

export function ProviderQuotaList({ quota, onRefresh }: ProviderQuotaListProps) {
  const visible =
    quota.status === 'loading' || quota.status === 'error' || quota.providers.length > 0;
  if (!visible) return null;

  return (
    <section className="provider-quotas" aria-label="Provider usage">
      <div className="provider-quotas-header">
        <span>Usage</span>
        <button
          type="button"
          className="icon-btn ghost-icon-btn sm"
          disabled={quota.status === 'loading'}
          aria-label="Refresh provider usage"
          title="Refresh provider usage"
          onClick={onRefresh}
        >
          <RefreshCw size={13} className={quota.status === 'loading' ? 'spin' : undefined} />
        </button>
      </div>

      {quota.status === 'loading' && quota.providers.length === 0 && (
        <div className="quota-loading" role="status">
          Loading usage...
        </div>
      )}

      {quota.error && (
        <div className="quota-list-error">
          <AlertTriangle size={12} />
          <span>{quota.error}</span>
        </div>
      )}

      {quota.providers.map((provider) => (
        <div key={provider.provider} className="quota-provider">
          <div className="quota-provider-name">{provider.provider}</div>
          {(provider.windows ?? []).map((window) => {
            const pct = clampQuotaPercent(window.used_pct);
            const limited = quotaWindowLimited(window);
            const reset = formatQuotaResetTime(window.resets_at);
            const description = quotaWindowDescription(provider.provider, window);
            return (
              <div key={window.key} className="quota-window">
                <div className="quota-window-row">
                  <span className="quota-window-label">{window.label}</span>
                  <div
                    className="quota-track"
                    role="progressbar"
                    aria-label={`${provider.provider} ${window.label}`}
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={pct}
                    aria-valuetext={description}
                    title={description}
                  >
                    <div
                      className={`quota-fill${limited ? ' limited' : ''}`}
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                  <span className={`quota-window-pct${limited ? ' limited' : ''}`}>{pct}%</span>
                  {limited && <span className="quota-limited-tag">Limited</span>}
                </div>
                {reset && <div className="quota-window-reset">{reset}</div>}
              </div>
            );
          })}
          {provider.error && (
            <div className="quota-provider-error">
              <AlertTriangle size={12} />
              <span>{provider.error.message}</span>
            </div>
          )}
        </div>
      ))}
    </section>
  );
}
