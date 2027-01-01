import { useState, type FormEvent, type KeyboardEvent, type RefObject } from 'react';
import { ArrowUp, ChevronsDownUp, ChevronsUpDown, Square } from 'lucide-react';
import { ContextMeterPopover, type ContextMeterProps } from './ContextMeterPopover';
import { ModelPickerPopover, type ModelPickerProps } from './ModelPickerPopover';
import { ShellPickerPopover, type ShellPickerProps } from './ShellPickerPopover';
import { StatusBar } from './StatusBar';
import type { RunStatus } from '../state/types';

const TEXTAREA_MAX_HEIGHT_PX = 240;
const SUBAGENT_NOTICE = 'Subagent session; resume via send from the parent.';

type PopoverName = 'model' | 'shell' | 'context';

function sizeTextarea(el: HTMLTextAreaElement): void {
  el.style.height = 'auto';
  el.style.height = `${Math.min(el.scrollHeight, TEXTAREA_MAX_HEIGHT_PX)}px`;
}

interface ComposerDraftProps {
  input: string;
  onInputChange: (value: string) => void;
  onSubmit: () => void;
  onCancel: () => void;
  textareaRef: RefObject<HTMLTextAreaElement | null>;
}

interface ComposerToolsProps {
  hasToolItems: boolean;
  expanded: boolean;
  onToggleAll: () => void;
}

interface ComposerProps {
  variant: 'centered' | 'docked';
  draft: ComposerDraftProps;
  model: ModelPickerProps;
  shell: ShellPickerProps;
  context: ContextMeterProps;
  tools: ComposerToolsProps;
  streaming: boolean;
  locked: boolean;
  readOnly: boolean;
  runStatus: RunStatus | null;
  onOpenSettings: () => void;
}

export function Composer({
  variant,
  draft,
  model,
  shell,
  context,
  tools,
  streaming,
  locked,
  readOnly,
  runStatus,
  onOpenSettings,
}: ComposerProps) {
  const [openPopover, setOpenPopover] = useState<PopoverName | null>(null);

  const popoverPlacement = variant === 'docked' ? 'above' : 'below';
  const hasInput = draft.input.trim().length > 0;
  const setPopoverOpen = (name: PopoverName) => (next: boolean) =>
    setOpenPopover((prev) => (next ? name : prev === name ? null : prev));

  const handleFormSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (locked || !hasInput) return;
    draft.onSubmit();
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      if (e.nativeEvent.isComposing || e.keyCode === 229) {
        return;
      }
      e.preventDefault();
      if (!locked && hasInput) {
        draft.onSubmit();
      }
    }
  };

  return (
    <div className="composer-shell">
      {runStatus && <StatusBar status={runStatus} />}
      {readOnly && (
        <div className="composer-notice" role="status">
          {SUBAGENT_NOTICE}
        </div>
      )}

      <form className="composer-island" onSubmit={handleFormSubmit}>
        <textarea
          ref={draft.textareaRef}
          className="composer-textarea"
          rows={1}
          value={draft.input}
          disabled={locked}
          aria-label="Message"
          placeholder={
            readOnly ? 'Read-only subagent session' : 'Ask goru to inspect, edit, or run something...'
          }
          onChange={(e) => {
            draft.onInputChange(e.target.value);
            sizeTextarea(e.target);
          }}
          onKeyDown={handleKeyDown}
        />

        <div className="composer-toolbar">
          <div className="composer-toolbar-left">
            <ModelPickerPopover
              open={openPopover === 'model'}
              onOpenChange={setPopoverOpen('model')}
              placement={popoverPlacement}
              disabled={locked}
              model={model}
              onOpenSettings={onOpenSettings}
            />

            <ShellPickerPopover
              open={openPopover === 'shell'}
              onOpenChange={setPopoverOpen('shell')}
              placement={popoverPlacement}
              disabled={locked}
              shell={shell}
            />

            <ContextMeterPopover
              open={openPopover === 'context'}
              onOpenChange={setPopoverOpen('context')}
              placement={popoverPlacement}
              disabled={locked}
              context={context}
            />
          </div>

          <div className="composer-toolbar-right">
            {tools.hasToolItems && (
              <button
                type="button"
                className="icon-btn ghost-icon-btn"
                onClick={tools.onToggleAll}
                title={
                  tools.expanded ? 'Collapse all tools (Ctrl+O)' : 'Expand all tools (Ctrl+O)'
                }
                aria-label={tools.expanded ? 'Collapse all tools' : 'Expand all tools'}
              >
                {tools.expanded ? <ChevronsDownUp size={16} /> : <ChevronsUpDown size={16} />}
              </button>
            )}

            {(!streaming || hasInput) && (
              <button
                type="submit"
                className={`icon-btn composer-send-btn${hasInput && !locked ? ' active' : ''}`}
                disabled={!hasInput || locked}
                title={streaming ? 'Queue message (Enter)' : 'Send (Enter)'}
                aria-label={streaming ? 'Queue message' : 'Send message'}
              >
                <ArrowUp size={16} strokeWidth={2.25} />
              </button>
            )}
            {streaming && (
              <button
                type="button"
                className="icon-btn composer-stop-btn"
                onClick={draft.onCancel}
                title="Stop (Esc)"
                aria-label="Stop generation"
              >
                <Square size={12} fill="currentColor" />
              </button>
            )}
          </div>
        </div>
      </form>
    </div>
  );
}
