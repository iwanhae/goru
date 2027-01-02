import { useMemo, useRef, useState } from 'react';
import { AlertTriangle, Check, ChevronDown, RefreshCw } from 'lucide-react';
import { formatTokensCompact } from '../state/contextMetrics';
import type { DiscoveryError, ModelOption, ProviderQuotaState } from '../state/types';
import { ProviderQuotaList } from './ProviderQuotaList';
import { usePopoverDismiss } from './usePopoverDismiss';

export interface ModelQuotaProps {
  state: ProviderQuotaState;
  onOpen: () => void;
  onRefresh: () => void;
}

export interface ModelPickerProps {
  models: ModelOption[];
  activeModel: string;
  refreshing: boolean;
  onChange: (modelId: string) => void;
  onRefresh: () => void;
  discoveryErrors: DiscoveryError[];
  quota: ModelQuotaProps;
}

interface ModelPickerPopoverProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  placement: 'above' | 'below';
  disabled: boolean;
  model: ModelPickerProps;
  onOpenSettings: () => void;
}

export function ModelPickerPopover({
  open,
  onOpenChange,
  placement,
  disabled,
  model,
  onOpenSettings,
}: ModelPickerPopoverProps) {
  const [query, setQuery] = useState('');
  const anchorRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const close = usePopoverDismiss({ open, anchorRef, triggerRef, onOpenChange });
  const openSettings = () => {
    close();
    onOpenSettings();
  };
  const noModels = model.models.length === 0;

  const activeModelOption = useMemo(
    () => model.models.find((m) => m.id === model.activeModel),
    [model.models, model.activeModel],
  );

  const activeModelLabel = activeModelOption?.name || model.activeModel || 'Select model';

  const filteredModels = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return model.models;
    return model.models.filter(
      (m) =>
        m.name.toLowerCase().includes(q) ||
        m.id.toLowerCase().includes(q) ||
        m.provider.toLowerCase().includes(q),
    );
  }, [model.models, query]);

  const groupedModels = useMemo(() => {
    const groups = new Map<string, ModelOption[]>();
    for (const m of filteredModels) {
      const key = m.provider || 'default';
      const list = groups.get(key);
      if (list) {
        list.push(m);
      } else {
        groups.set(key, [m]);
      }
    }
    return Array.from(groups.entries());
  }, [filteredModels]);

  return (
    <div className="popover-anchor" ref={anchorRef}>
      <button
        ref={triggerRef}
        type="button"
        className={`composer-pill${open ? ' open' : ''}`}
        disabled={disabled}
        aria-haspopup="dialog"
        aria-expanded={open}
        title={`Model: ${model.activeModel || 'None'}`}
        onClick={() => {
          if (!open) {
            setQuery('');
            model.quota.onOpen();
          }
          onOpenChange(!open);
        }}
      >
        <span className="ellipsis">{activeModelLabel}</span>
        <ChevronDown size={14} />
      </button>

      {open && (
        <div
          className={`composer-popover ${placement}`}
          role="dialog"
          aria-label="Select model"
        >
          <div className="popover-header">
            <span>Model</span>
            <button
              type="button"
              className="icon-btn ghost-icon-btn sm"
              disabled={model.refreshing || disabled}
              title="Refresh models (/v1/models & config.json)"
              onClick={model.onRefresh}
            >
              <RefreshCw size={13} className={model.refreshing ? 'spin' : undefined} />
            </button>
          </div>

          <ProviderQuotaList quota={model.quota.state} onRefresh={model.quota.onRefresh} />

          {model.models.length > 6 && (
            <input
              type="text"
              className="popover-input popover-search"
              placeholder="Filter models..."
              aria-label="Filter models"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key !== 'Enter') return;
                e.preventDefault();
                const first = filteredModels[0];
                if (first) {
                  model.onChange(first.id);
                  close();
                }
              }}
              autoFocus
            />
          )}

          {model.discoveryErrors.length > 0 && (
            <div className="model-popover-errors" role="alert">
              {model.discoveryErrors.map((failure) => (
                <div key={failure.provider} className="model-popover-error">
                  <AlertTriangle size={12} />
                  <span>
                    <strong>{failure.provider}</strong>: {failure.error}
                  </span>
                </div>
              ))}
            </div>
          )}

          {noModels && model.discoveryErrors.length === 0 && (
            <div className="model-popover-onboarding">
              <p className="model-popover-onboarding-text">
                No models available. Add or configure a provider in Settings.
              </p>
              <button
                type="button"
                className="settings-btn settings-btn-secondary"
                onClick={openSettings}
              >
                Open provider settings
              </button>
            </div>
          )}
          {noModels && model.discoveryErrors.length > 0 && (
            <div className="model-popover-onboarding">
              <button
                type="button"
                className="settings-btn settings-btn-secondary"
                onClick={openSettings}
              >
                Fix provider settings
              </button>
            </div>
          )}
          {!noModels && model.discoveryErrors.length > 0 && (
            <div className="model-popover-actions">
              <button type="button" className="settings-link-btn" onClick={openSettings}>
                Manage providers
              </button>
            </div>
          )}

          {!noModels && (
            <div className="model-popover-list" role="listbox">
              {filteredModels.length === 0 ? (
                <div className="popover-empty">No matching models</div>
              ) : (
                groupedModels.map(([provider, group]) => (
                  <div key={provider}>
                    {groupedModels.length > 1 && (
                      <div className="model-group-label">{provider}</div>
                    )}
                    {group.map((m) => {
                      const selected = m.id === model.activeModel;
                      return (
                        <button
                          key={m.id}
                          type="button"
                          role="option"
                          aria-selected={selected}
                          className={`row-btn model-option-btn${selected ? ' selected' : ''}`}
                          onClick={() => {
                            model.onChange(m.id);
                            close();
                          }}
                        >
                          <span className="model-option-main">
                            <span className="model-option-name ellipsis">{m.name}</span>
                            {m.name !== m.id && (
                              <span className="model-option-id ellipsis">{m.id}</span>
                            )}
                          </span>
                          {m.context_window > 0 && (
                            <span className="model-option-ctx">
                              {formatTokensCompact(m.context_window)}
                            </span>
                          )}
                          <span className="model-option-check">
                            {selected && <Check size={14} />}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                ))
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
