import { ConfirmDialog, type ConfirmAction } from './ConfirmDialog';
import { Notice } from './SettingsForm';

export interface ResourceBanner {
  message: string;
  hint?: string;
}

export interface ResourceDeleteDialogModel {
  title: string;
  message: string;
}

interface SettingsResourceBannerProps {
  banner: ResourceBanner | null;
}

export function SettingsResourceBanner({ banner }: SettingsResourceBannerProps) {
  if (!banner) return null;
  return (
    <div className="settings-banner-stack">
      <Notice tone="success">{banner.message}</Notice>
      {banner.hint && <Notice tone="info">{banner.hint}</Notice>}
    </div>
  );
}

interface SettingsDeleteDialogProps {
  dialog: ResourceDeleteDialogModel | null;
  actions: ConfirmAction[];
  pending: boolean;
  error: string | null;
  onClose: () => void;
}

export function SettingsDeleteDialog({
  dialog,
  actions,
  pending,
  error,
  onClose,
}: SettingsDeleteDialogProps) {
  if (!dialog) return null;
  return (
    <ConfirmDialog
      title={dialog.title}
      message={dialog.message}
      actions={actions}
      pending={pending}
      error={error}
      onClose={onClose}
    />
  );
}
