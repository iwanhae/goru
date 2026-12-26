import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
  type RefObject,
} from 'react';
import {
  AlertTriangle,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronsDownUp,
  ChevronsUpDown,
  Minimize2,
  RefreshCw,
  Square,
} from 'lucide-react';
import { StatusBar } from './StatusBar';
import type { ModelOption, RunStatus } from '../types';

const CONTEXT_PRESETS = [32000, 64000, 128000, 200000, 1000000];

export function formatTokensCompact(n: number): string {
  if (n >= 1_000_000) {
    const val = n / 1_000_000;
    return `${Number.isInteger(val) ? val : val.toFixed(1)}M`;
  }
  if (n >= 1000) {
    const val = n / 1000;
    return `${Number.isInteger(val) ? val : val.toFixed(1)}k`;
  }
  return String(n);
}

interface ComposerProps {
  variant: 'centered' | 'docked';
  input: string;
  onInputChange: (value: string) => void;
  onSubmit: () => void;
  onCancel: () => void;
  streaming: boolean;
  textareaRef: RefObject<HTMLTextAreaElement | null>;
  models: ModelOption[];
  activeModel: string;
  refreshingModels: boolean;
  onModelChange: (modelId: string) => void;
  onRefreshModels: () => void;
  contextTokens: number;
  contextWindow: number;
  contextWindowDefault: boolean;
  savingCtxWindow: boolean;
  onSaveContextWindow: (value: number) => void;
  onCompact: () => void;
  canCompact: boolean;
  hasToolItems: boolean;
  toolsExpanded: boolean;
  onToggleAllTools: () => void;
  runStatus: RunStatus | null;
}

export function Composer({
  variant,
  input,
  onInputChange,
  onSubmit,
  onCancel,
  streaming,
  textareaRef,
  models,
  activeModel,
  refreshingModels,
  onModelChange,
  onRefreshModels,
  contextTokens,
  contextWindow,
  contextWindowDefault,
  savingCtxWindow,
  onSaveContextWindow,
  onCompact,
  canCompact,
  hasToolItems,
  toolsExpanded,
  onToggleAllTools,
  runStatus,
}: ComposerProps) {
  const [modelOpen, setModelOpen] = useState(false);
  const [modelQuery, setModelQuery] = useState('');
  const [ctxOpen, setCtxOpen] = useState(false);
  const [ctxInput, setCtxInput] = useState(() => String(contextWindow));

  const modelAnchorRef = useRef<HTMLDivElement | null>(null);
  const ctxAnchorRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    setCtxInput(String(contextWindow));
  }, [contextWindow]);

  useEffect(() => {
    if (!modelOpen && !ctxOpen) return;

    const handleMouseDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (modelOpen && modelAnchorRef.current && !modelAnchorRef.current.contains(target)) {
        setModelOpen(false);
      }
      if (ctxOpen && ctxAnchorRef.current && !ctxAnchorRef.current.contains(target)) {
        setCtxOpen(false);
      }
    };

    const handleKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Escape') {
        if (modelOpen || ctxOpen) {
          e.stopPropagation();
          setModelOpen(false);
          setCtxOpen(false);
        }
      }
    };

    document.addEventListener('mousedown', handleMouseDown);
    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('mousedown', handleMouseDown);
      document.removeEventListener('keydown', handleKeyDown, true);
    };
  }, [modelOpen, ctxOpen]);

  const activeModelOption = useMemo(
    () => models.find((m) => m.id === activeModel),
    [models, activeModel],
  );

  const activeModelLabel = activeModelOption?.name || activeModel || 'Select model';

  const filteredModels = useMemo(() => {
    const q = modelQuery.trim().toLowerCase();
    if (!q) return models;
    return models.filter(
      (m) =>
        m.name.toLowerCase().includes(q) ||
        m.id.toLowerCase().includes(q) ||
        m.provider.toLowerCase().includes(q),
    );
  }, [models, modelQuery]);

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

  const popoverPlacement = variant === 'docked' ? 'above' : 'below';
  const hasInput = input.trim().length > 0;
  const pct = contextWindow > 0 && contextTokens > 0
    ? Math.min(999, Math.round((contextTokens / contextWindow) * 100))
    : 0;

  const handleFormSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (streaming || !hasInput) return;
    onSubmit();
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      // Prevent premature send while committing Korean/CJK IME composition.
      if (e.nativeEvent.isComposing || e.keyCode === 229) {
        return;
      }
      e.preventDefault();
      if (!streaming && hasInput) {
        onSubmit();
      }
    }
  };

  return (
    <div className="composer-shell">
      {runStatus && <StatusBar status={runStatus} />}

      <form className="composer-island" onSubmit={handleFormSubmit}>
        <textarea
          ref={textareaRef}
          className="composer-textarea"
          rows={1}
          value={input}
          disabled={streaming}
          placeholder="Ask goru to inspect, edit, or run something..."
          onChange={(e) => {
            onInputChange(e.target.value);
            e.target.style.height = 'auto';
            e.target.style.height = `${Math.min(e.target.scrollHeight, 240)}px`;
          }}
          onKeyDown={handleKeyDown}
        />

        <div className="composer-toolbar">
          <div className="composer-toolbar-left">
            {/* Custom Model Selector */}
            <div className="popover-anchor" ref={modelAnchorRef}>
              <button
                type="button"
                className={`composer-pill${modelOpen ? ' open' : ''}`}
                disabled={streaming}
                aria-haspopup="listbox"
                aria-expanded={modelOpen}
                title={`Model: ${activeModel || 'None'}`}
                onClick={() => {
                  setCtxOpen(false);
                  setModelOpen((prev) => {
                    const next = !prev;
                    if (next) setModelQuery('');
                    return next;
                  });
                }}
              >
                <span className="composer-pill-label">{activeModelLabel}</span>
                <ChevronDown size={14} />
              </button>

              {modelOpen && (
                <div
                  className={`composer-popover ${popoverPlacement}`}
                  role="dialog"
                  aria-label="Select model"
                >
                  <div className="popover-header">
                    <span>Model</span>
                    <button
                      type="button"
                      className="ghost-icon-btn sm"
                      disabled={refreshingModels || streaming}
                      title="Refresh models (/v1/models & config.json)"
                      onClick={onRefreshModels}
                    >
                      <RefreshCw size={13} className={refreshingModels ? 'spin' : undefined} />
                    </button>
                  </div>

                  {models.length > 6 && (
                    <input
                      type="text"
                      className="popover-search"
                      placeholder="Filter models..."
                      value={modelQuery}
                      onChange={(e) => setModelQuery(e.target.value)}
                      autoFocus
                    />
                  )}

                  <div className="model-popover-list" role="listbox">
                    {filteredModels.length === 0 ? (
                      <div className="popover-empty">
                        {models.length === 0 ? 'No models found' : 'No matching models'}
                      </div>
                    ) : (
                      groupedModels.map(([provider, group]) => (
                        <div key={provider}>
                          {groupedModels.length > 1 && (
                            <div className="model-group-label">{provider}</div>
                          )}
                          {group.map((m) => {
                            const selected = m.id === activeModel;
                            return (
                              <button
                                key={m.id}
                                type="button"
                                role="option"
                                aria-selected={selected}
                                className={`model-option-btn${selected ? ' selected' : ''}`}
                                onClick={() => {
                                  onModelChange(m.id);
                                  setModelOpen(false);
                                }}
                              >
                                <span className="model-option-main">
                                  <span className="model-option-name">{m.name}</span>
                                  {m.name !== m.id && (
                                    <span className="model-option-id">{m.id}</span>
                                  )}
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

            {/* Context Meter Popover */}
            <div className="popover-anchor" ref={ctxAnchorRef}>
              <button
                type="button"
                className={`composer-pill ctx-pill${contextWindowDefault ? ' is-default' : ''}${ctxOpen ? ' open' : ''}`}
                aria-haspopup="dialog"
                aria-expanded={ctxOpen}
                title={
                  contextWindowDefault
                    ? 'Using default 128k context window — click to configure or compact'
                    : `Context: ${contextTokens.toLocaleString()} / ${contextWindow.toLocaleString()} tokens`
                }
                onClick={() => {
                  setModelOpen(false);
                  setCtxInput(String(contextWindow));
                  setCtxOpen((prev) => !prev);
                }}
              >
                {contextWindowDefault && <AlertTriangle size={12} />}
                <span>
                  {formatTokensCompact(contextTokens)} / {formatTokensCompact(contextWindow)}
                </span>
                {pct > 0 && <span className="ctx-pct">{pct}%</span>}
              </button>

              {ctxOpen && (
                <div
                  className={`composer-popover ${popoverPlacement}`}
                  role="dialog"
                  aria-label="Context window and compaction"
                >
                  <div className="popover-header">
                    <span>Context Window</span>
                  </div>

                  <div className="ctx-popover-body">
                    <div className="ctx-popover-stats">
                      <span>{contextTokens.toLocaleString()} used</span>
                      <span>{contextWindow.toLocaleString()} max</span>
                    </div>

                    {contextWindowDefault && (
                      <div className="ctx-popover-warn">
                        Default 128k is active. Set an explicit value for accurate auto-compaction.
                      </div>
                    )}

                    <div className="ctx-presets">
                      {CONTEXT_PRESETS.map((preset) => (
                        <button
                          key={preset}
                          type="button"
                          className={`ctx-preset-btn${contextWindow === preset && !contextWindowDefault ? ' active' : ''}`}
                          disabled={savingCtxWindow}
                          onClick={() => {
                            setCtxInput(String(preset));
                            onSaveContextWindow(preset);
                            setCtxOpen(false);
                          }}
                        >
                          {formatTokensCompact(preset)}
                        </button>
                      ))}
                    </div>

                    <form
                      className="ctx-custom-form"
                      onSubmit={(e) => {
                        e.preventDefault();
                        e.stopPropagation();
                        const n = Number(ctxInput);
                        if (Number.isFinite(n) && n > 0) {
                          onSaveContextWindow(n);
                          setCtxOpen(false);
                        }
                      }}
                    >
                      <input
                        type="number"
                        min={1024}
                        step={1024}
                        value={ctxInput}
                        onChange={(e) => setCtxInput(e.target.value)}
                        placeholder="e.g. 65536"
                        aria-label="Custom context window size"
                      />
                      <button type="submit" className="ctx-save-btn" disabled={savingCtxWindow}>
                        Save
                      </button>
                    </form>

                    <div className="popover-divider" />

                    <button
                      type="button"
                      className="popover-action-btn"
                      disabled={streaming || !canCompact}
                      onClick={() => {
                        setCtxOpen(false);
                        onCompact();
                      }}
                    >
                      <Minimize2 size={14} />
                      <span>Compact context</span>
                      <span className="popover-action-hint">/compact</span>
                    </button>
                  </div>
                </div>
              )}
            </div>
          </div>

          <div className="composer-toolbar-right">
            {hasToolItems && (
              <button
                type="button"
                className="ghost-icon-btn"
                onClick={onToggleAllTools}
                title={toolsExpanded ? 'Collapse all tools (Ctrl+O)' : 'Expand all tools (Ctrl+O)'}
                aria-label={toolsExpanded ? 'Collapse all tools' : 'Expand all tools'}
              >
                {toolsExpanded ? <ChevronsDownUp size={16} /> : <ChevronsUpDown size={16} />}
              </button>
            )}

            {streaming ? (
              <button
                type="button"
                className="composer-stop-btn"
                onClick={onCancel}
                title="Stop (Esc)"
                aria-label="Stop generation"
              >
                <Square size={12} fill="currentColor" />
              </button>
            ) : (
              <button
                type="submit"
                className={`composer-send-btn${hasInput ? ' active' : ''}`}
                disabled={!hasInput}
                title="Send (Enter)"
                aria-label="Send message"
              >
                <ArrowUp size={16} strokeWidth={2.25} />
              </button>
            )}
          </div>
        </div>
      </form>
    </div>
  );
}
