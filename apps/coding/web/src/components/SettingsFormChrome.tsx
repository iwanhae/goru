import { useEffect, useRef, type FormEvent, type ReactNode } from 'react';
import { ArrowLeft } from 'lucide-react';
import { ConfirmDialog } from './ConfirmDialog';
import { FormFooter, type FormFooterProps } from './SettingsFooter';

interface SettingsFormFrameProps {
  pending: boolean;
  onSubmit: (event: FormEvent) => void | Promise<void>;
  footer: FormFooterProps;
  children: ReactNode;
}

export function SettingsFormFrame({
  pending,
  onSubmit,
  footer,
  children,
}: SettingsFormFrameProps) {
  return (
    <form className="settings-form" onSubmit={(event) => void onSubmit(event)} noValidate>
      <fieldset className="settings-form-fieldset" disabled={pending}>
        <div className="settings-form-scroll">
          <div className="settings-form-grid">{children}</div>
        </div>
      </fieldset>
      <FormFooter {...footer} />
    </form>
  );
}

interface SettingsBackButtonProps {
  label: string;
  disabled?: boolean;
  onClick: () => void;
}

export function SettingsBackButton({ label, disabled, onClick }: SettingsBackButtonProps) {
  const ref = useRef<HTMLButtonElement | null>(null);
  useEffect(() => {
    ref.current?.focus();
  }, []);
  return (
    <button
      ref={ref}
      type="button"
      className="settings-link-btn"
      disabled={disabled}
      onClick={onClick}
    >
      <ArrowLeft size={14} aria-hidden="true" />
      <span>{label}</span>
    </button>
  );
}

interface SettingsLeaveConfirmProps {
  open: boolean;
  pending: boolean;
  subject: string;
  onKeepEditing: () => void;
  onDiscard: () => void;
}

export function SettingsLeaveConfirm({
  open,
  pending,
  subject,
  onKeepEditing,
  onDiscard,
}: SettingsLeaveConfirmProps) {
  if (!open) return null;
  return (
    <ConfirmDialog
      title="Discard unsaved changes?"
      message={`Leaving this ${subject} form will discard your changes.`}
      pending={pending}
      actions={[
        { label: 'Keep editing', variant: 'secondary', onClick: onKeepEditing },
        { label: 'Discard changes', variant: 'danger', onClick: onDiscard },
      ]}
      onClose={onKeepEditing}
    />
  );
}
