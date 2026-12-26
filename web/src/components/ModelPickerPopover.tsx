import { useEffect, useMemo, useRef, useState } from 'react';
import { Check, ChevronDown, RefreshCw } from 'lucide-react';
import { formatTokensCompact } from '../state/timeline';
import type { ModelOption } from '../state/types';

export interface ModelPickerProps {
  models: ModelOption[];
  activeModel: string;
  refreshing: boolean;
  onChange: (modelId: string) => void;
  onRefresh: () => void;
}

interface ModelPickerPopoverProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  placement: 'above' | 'below';
  disabled: boolean;
  model: ModelPickerProps;
}

export function ModelPickerPopover({
  open,
  onOpenChange,
  placement,
  disabled,
  model,
}: ModelPickerPopoverProps) {
  const [query, setQuery] = useState('');
  const anchorRef = useRef<HTMLDivElement | null>(null);
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  useEffect(() => {
    if (!open) return;

    const handleMouseDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (anchorRef.current && !anchorRef.current.contains(target)) {
        onOpenChangeRef.current(false);
      }
    };

    const handleKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        onOpenChangeRef.current(false);
      }
    };

    document.addEventListener('mousedown', handleMouseDown);
    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('mousedown', handleMouseDown);
      document.removeEventListener('keydown', handleKeyDown, true);
    };
  }, [open]);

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
        type="button"
        className={`composer-pill${open ? ' open' : ''}`}
        disabled={disabled}
        aria-haspopup="listbox"
        aria-expanded={open}
        title={`Model: ${model.activeModel || 'None'}`}
        onClick={() => {
          if (!open) setQuery('');
          onOpenChange(!open);
        }}
      >
        <span className="composer-pill-label">{activeModelLabel}</span>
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
              className="ghost-icon-btn sm"
              disabled={model.refreshing || disabled}
              title="Refresh models (/v1/models & config.json)"
              onClick={model.onRefresh}
            >
              <RefreshCw size={13} className={model.refreshing ? 'spin' : undefined} />
            </button>
          </div>

          {model.models.length > 6 && (
            <input
              type="text"
              className="popover-search"
              placeholder="Filter models..."
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              autoFocus
            />
          )}

          <div className="model-popover-list" role="listbox">
            {filteredModels.length === 0 ? (
              <div className="popover-empty">
                {model.models.length === 0 ? 'No models found' : 'No matching models'}
              </div>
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
                        className={`model-option-btn${selected ? ' selected' : ''}`}
                        onClick={() => {
                          model.onChange(m.id);
                          onOpenChange(false);
                        }}
                      >
                        <span className="model-option-main">
                          <span className="model-option-name">{m.name}</span>
                          {m.name !== m.id && <span className="model-option-id">{m.id}</span>}
                        </span>
                        {m.context_window && m.context_window > 0 && (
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
        </div>
      )}
    </div>
  );
}
