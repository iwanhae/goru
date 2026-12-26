import { useEffect, useRef, useState } from 'react';
import { AlertTriangle, Minimize2 } from 'lucide-react';
import { formatTokensCompact } from '../state/timeline';

const CONTEXT_PRESETS = [32000, 64000, 128000, 200000, 1000000];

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
  streaming: boolean;
  context: ContextMeterProps;
}

export function ContextMeterPopover({
  open,
  onOpenChange,
  placement,
  streaming,
  context,
}: ContextMeterPopoverProps) {
  const [ctxInput, setCtxInput] = useState(() => String(context.window));
  const anchorRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  const close = () => {
    triggerRef.current?.focus();
    onOpenChange(false);
  };

  const saveCustomWindow = () => {
    const n = Number(ctxInput);
    if (Number.isFinite(n) && n > 0) {
      context.onSaveWindow(n);
      close();
    }
  };

  useEffect(() => {
    setCtxInput(String(context.window));
  }, [context.window]);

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
        triggerRef.current?.focus();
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
        title={
          context.isDefault
            ? 'Using default 128k context window — click to configure or compact'
            : `Context: ${context.tokens.toLocaleString()} / ${context.window.toLocaleString()} tokens`
        }
        onClick={() => {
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
                Default 128k is active. Set an explicit value for accurate auto-compaction.
              </div>
            )}

            <div className="ctx-presets">
              {CONTEXT_PRESETS.map((preset) => (
                <button
                  key={preset}
                  type="button"
                  className={`ctx-preset-btn${context.window === preset && !context.isDefault ? ' active' : ''}`}
                  disabled={context.saving}
                  onClick={() => {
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
                min={1}
                step={1}
                value={ctxInput}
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
                disabled={context.saving}
                onClick={saveCustomWindow}
              >
                Save
              </button>
            </div>

            <div className="popover-divider" />

            <button
              type="button"
              className="popover-action-btn"
              disabled={streaming || !context.canCompact}
              onClick={() => {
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
