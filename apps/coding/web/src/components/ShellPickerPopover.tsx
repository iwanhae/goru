import { useRef } from 'react';
import { Check, ChevronDown } from 'lucide-react';
import type { ShellOption } from '../state/types';
import { usePopoverDismiss } from './usePopoverDismiss';

export interface ShellPickerProps {
  options: ShellOption[];
  value: string;
  label: string;
  disabled: boolean;
  onChange: (shell: string) => void;
}

interface ShellPickerPopoverProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  placement: 'above' | 'below';
  disabled: boolean;
  shell: ShellPickerProps;
}

export function ShellPickerPopover({
  open,
  onOpenChange,
  placement,
  disabled,
  shell,
}: ShellPickerPopoverProps) {
  const anchorRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const close = usePopoverDismiss({ open, anchorRef, triggerRef, onOpenChange });
  const locked = disabled || shell.disabled;

  return (
    <div className="popover-anchor" ref={anchorRef}>
      <button
        ref={triggerRef}
        type="button"
        className={`composer-pill${open ? ' open' : ''}`}
        disabled={locked}
        aria-haspopup="dialog"
        aria-expanded={open}
        title={`Shell: ${shell.label}`}
        onClick={() => {
          if (locked) return;
          onOpenChange(!open);
        }}
      >
        <span className="ellipsis">{shell.label}</span>
        <ChevronDown size={14} />
      </button>

      {open && (
        <div
          className={`composer-popover ${placement}`}
          role="dialog"
          aria-label="Select shell"
        >
          <div className="popover-header">
            <span>Shell</span>
          </div>

          <div className="model-popover-list" role="listbox">
            {shell.options.map((option) => {
              const selected = option.value === shell.value;
              return (
                <button
                  key={option.value}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  disabled={locked}
                  className={`row-btn model-option-btn${selected ? ' selected' : ''}`}
                  onClick={() => {
                    if (locked) return;
                    shell.onChange(option.value);
                    close();
                  }}
                >
                  <span className="model-option-main">
                    <span className="model-option-name ellipsis">{option.label}</span>
                  </span>
                  <span className="model-option-check">{selected && <Check size={14} />}</span>
                </button>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
