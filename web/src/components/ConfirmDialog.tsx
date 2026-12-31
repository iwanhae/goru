import { useEffect, useRef, type ReactNode } from 'react';
import { AlertTriangle } from 'lucide-react';

export type ConfirmActionVariant = 'primary' | 'danger' | 'secondary';

export interface ConfirmAction {
  label: string;
  onClick: () => void;
  variant?: ConfirmActionVariant;
  disabled?: boolean;
}

interface ConfirmDialogProps {
  title: string;
  message: ReactNode;
  actions: ConfirmAction[];
  pending?: boolean;
  error?: string | null;
  onClose: () => void;
}

function actionClass(variant: ConfirmActionVariant | undefined): string {
  if (variant === 'primary') return 'settings-btn settings-btn-primary';
  if (variant === 'danger') return 'settings-btn settings-btn-danger';
  return 'settings-btn settings-btn-secondary';
}

export function ConfirmDialog({
  title,
  message,
  actions,
  pending,
  error,
  onClose,
}: ConfirmDialogProps) {
  const dialogRef = useRef<HTMLDialogElement | null>(null);

  useEffect(() => {
    const dialog = dialogRef.current;
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    if (dialog && !dialog.open) dialog.showModal();
    return () => {
      if (dialog?.open) dialog.close();
      previous?.focus();
    };
  }, []);

  const requestClose = () => {
    if (!pending) onClose();
  };

  return (
    <dialog
      ref={dialogRef}
      className="confirm-dialog"
      aria-labelledby="confirm-dialog-title"
      onCancel={(event) => {
        event.preventDefault();
        requestClose();
      }}
      onClick={(event) => {
        if (event.target === event.currentTarget) requestClose();
      }}
    >
      <div className="confirm-shell">
        <h2 id="confirm-dialog-title" className="confirm-title">
          {title}
        </h2>
        <div className="confirm-message">{message}</div>
        {error && (
          <div className="settings-notice danger" role="alert">
            <AlertTriangle size={14} className="settings-notice-icon" />
            <div className="settings-notice-content">{error}</div>
          </div>
        )}
        <div className="confirm-actions">
          {actions.map((action) => (
            <button
              key={action.label}
              type="button"
              className={actionClass(action.variant)}
              disabled={pending || action.disabled}
              onClick={() => {
                if (pending || action.disabled) return;
                action.onClick();
              }}
            >
              {action.label}
            </button>
          ))}
        </div>
      </div>
    </dialog>
  );
}
