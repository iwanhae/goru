import { RefreshCw } from 'lucide-react';
import type { DiscoveredModel } from '../state/settingsTypes';
import { formatTokensCompact } from '../state/contextMetrics';

export type DiscoverEntry =
  | { status: 'loading' }
  | { status: 'success'; models: DiscoveredModel[] }
  | { status: 'error'; message: string };

interface SettingsModelBrowseProps {
  entry: DiscoverEntry | undefined;
  loading: boolean;
  onSelect: (modelId: string) => void;
  onRefresh: () => void;
}

export function SettingsModelBrowse({
  entry,
  loading,
  onSelect,
  onRefresh,
}: SettingsModelBrowseProps) {
  if (loading || !entry) {
    return (
      <div className="settings-browse">
        <div className="settings-browse-status" role="status">
          <RefreshCw size={13} className="spin" aria-hidden="true" />
          <span>Loading models…</span>
        </div>
      </div>
    );
  }
  if (entry.status === 'error') {
    return (
      <div className="settings-browse">
        <div className="settings-browse-error" role="alert">
          <span>Couldn&apos;t load models: {entry.message}</span>
          <button type="button" className="settings-link-btn" onClick={onRefresh}>
            Retry
          </button>
        </div>
      </div>
    );
  }
  if (entry.status === 'success' && entry.models.length === 0) {
    return (
      <div className="settings-browse">
        <div className="settings-browse-empty">
          <div className="settings-browse-status">
            The provider returned no models. Enter a model ID manually.
          </div>
          <button type="button" className="settings-link-btn" onClick={onRefresh}>
            Refresh
          </button>
        </div>
      </div>
    );
  }
  return (
    <div className="settings-browse">
      {entry.status === 'success' && (
        <>
          <div className="settings-browse-header">
            <span>
              {entry.models.length} {entry.models.length === 1 ? 'model' : 'models'}
            </span>
            <button type="button" className="settings-link-btn" onClick={onRefresh}>
              Refresh
            </button>
          </div>
          <div className="settings-browse-list">
            {entry.models.map((option) => (
              <button
                key={option.id}
                type="button"
                className="row-btn model-option-btn"
                onClick={() => onSelect(option.id)}
              >
                <span className="model-option-main">
                  <span className="model-option-name ellipsis">{option.name || option.id}</span>
                  {option.name && option.name !== option.id && (
                    <span className="model-option-id ellipsis">{option.id}</span>
                  )}
                </span>
                {option.context_window !== undefined && option.context_window > 0 && (
                  <span className="model-option-ctx">
                    {formatTokensCompact(option.context_window)}
                  </span>
                )}
              </button>
            ))}
          </div>
        </>
      )}
    </div>
  );
}
