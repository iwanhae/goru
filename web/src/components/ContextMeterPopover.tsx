import { useEffect, useRef, useState } from 'react';
import { AlertTriangle, Minimize2 } from 'lucide-react';
import { DEFAULT_CONTEXT_WINDOW, formatTokensCompact } from '../state/contextMetrics';
import { usePopoverDismiss } from './usePopoverDismiss';

const CONTEXT_PRESETS = [32000, 64000, 128000, 200000, 1000000];
const DEFAULT_WINDOW_LABEL = formatTokensCompact(DEFAULT_CONTEXT_WINDOW.contextWindow);

export interface ContextMeterProps {
  tokens: number;
  window: number;
  isDefault: boolean;
  saving: boolean;
  canCompact: boolean;
  onSaveWindow: (value: number) => void;
  onCompact: () => void;
}

interface ContextMeterPopoverProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  placement: 'above' | 'below';
  disabled: boolean;
  context: ContextMeterProps;
}

export function ContextMeterPopover({
  open,
  onOpenChange,
  placement,
  disabled,
  context,
}: ContextMeterPopoverProps) {
  const [ctxInput, setCtxInput] = useState(() => String(context.window));
  const anchorRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const close = usePopoverDismiss({ open, anchorRef, triggerRef, onOpenChange });
  const locked = disabled || context.saving;

  const saveCustomWindow = () => {
    if (locked) return;
    const n = Number(ctxInput);
    if (Number.isFinite(n) && n > 0) {
      context.onSaveWindow(n);
      close();
    }
  };

  useEffect(() => {
    setCtxInput(String(context.window));
  }, [context.window]);

  const pct =
    context.window > 0 && context.tokens > 0
      ? Math.min(999, Math.round((context.tokens / context.window) * 100))
      : 0;

  return (
    <div className="popover-anchor" ref={anchorRef}>
      <button
        ref={triggerRef}
        type="button"
        className={`composer-pill ctx-pill${context.isDefault ? ' is-default' : ''}${open ? ' open' : ''}`}
        aria-haspopup="dialog"
        aria-expanded={open}
        disabled={disabled}
        title={
          context.isDefault
            ? `Using default ${DEFAULT_WINDOW_LABEL} context window — click to configure or compact`
            : `Context: ${context.tokens.toLocaleString()} / ${context.window.toLocaleString()} tokens`
        }
        onClick={() => {
          if (disabled) return;
          setCtxInput(String(context.window));
          onOpenChange(!open);
        }}
      >
        {context.isDefault && <AlertTriangle size={12} />}
        <span>
          {formatTokensCompact(context.tokens)} / {formatTokensCompact(context.window)}
        </span>
        {pct > 0 && <span className="ctx-pct">{pct}%</span>}
      </button>

      {open && (
        <div
          className={`composer-popover ${placement}`}
          role="dialog"
          aria-label="Context window and compaction"
        >
          <div className="popover-header">
            <span>Context Window</span>
          </div>

          <div className="ctx-popover-body">
            <div className="ctx-popover-stats">
              <span>{context.tokens.toLocaleString()} used</span>
              <span>{context.window.toLocaleString()} max</span>
            </div>

            {context.isDefault && (
              <div className="ctx-popover-warn">
                Default {DEFAULT_WINDOW_LABEL} is active. Set an explicit value for accurate
                auto-compaction.
              </div>
            )}

            <div className="ctx-presets">
              {CONTEXT_PRESETS.map((preset) => (
                <button
                  key={preset}
                  type="button"
                  className={`ctx-preset-btn${context.window === preset && !context.isDefault ? ' active' : ''}`}
                  disabled={locked}
                  onClick={() => {
                    if (locked) return;
                    setCtxInput(String(preset));
                    context.onSaveWindow(preset);
                    close();
                  }}
                >
                  {formatTokensCompact(preset)}
                </button>
              ))}
            </div>

            <div className="ctx-custom-form">
              <input
                type="number"
                className="popover-input ctx-custom-input"
                min={1}
                step={1}
                value={ctxInput}
                disabled={locked}
                onChange={(e) => setCtxInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key !== 'Enter') return;
                  e.preventDefault();
                  saveCustomWindow();
                }}
                placeholder="e.g. 65536"
                aria-label="Custom context window size"
              />
              <button
                type="button"
                className="ctx-save-btn"
                disabled={locked}
                onClick={saveCustomWindow}
              >
                Save
              </button>
            </div>

            <div className="popover-divider" />

            <button
              type="button"
              className="row-btn popover-action-btn"
              disabled={disabled || !context.canCompact}
              onClick={() => {
                if (disabled || !context.canCompact) return;
                close();
                context.onCompact();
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
  );
}
