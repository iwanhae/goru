import { RefreshCw } from 'lucide-react';

export type FormStatus = 'idle' | 'dirty' | 'saving' | 'saved' | 'error';

interface FormFooterProps {
  status: FormStatus;
  error?: string | null;
  dirty: boolean;
  pending: boolean;
  canMutate: boolean;
  stale: boolean;
  saveLabel: string;
  onDiscard: () => void;
}

export function FormFooter({
  status,
  error,
  dirty,
  pending,
  canMutate,
  stale,
  saveLabel,
  onDiscard,
}: FormFooterProps) {
  const statusText =
    status === 'saving'
      ? 'Saving…'
      : status === 'error'
        ? error || 'Save failed'
        : status === 'saved'
          ? 'Saved'
          : status === 'dirty'
            ? 'Unsaved changes'
            : '';
  return (
    <footer className="settings-footer">
      <div className={`settings-footer-status ${status}`} role="status">
        {status === 'saving' && <RefreshCw size={12} className="spin" aria-hidden="true" />}
        {statusText}
      </div>
      <div className="settings-footer-actions">
        <button
          type="button"
          className="settings-btn settings-btn-secondary"
          disabled={!dirty || pending}
          onClick={onDiscard}
        >
          Discard changes
        </button>
        <button
          type="submit"
          className="settings-btn settings-btn-primary"
          disabled={!dirty || pending || !canMutate || stale}
        >
          {saveLabel}
        </button>
      </div>
    </footer>
  );
}

export function focusFirstInvalidField(
  errors: Record<string, string>,
  ids: Record<string, string>,
): void {
  for (const name of Object.keys(errors)) {
    const id = ids[name];
    if (!id) continue;
    const element = document.getElementById(id);
    if (element instanceof HTMLElement) {
      element.focus();
      return;
    }
  }
}
