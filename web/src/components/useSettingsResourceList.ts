import { useEffect, useRef, useState } from 'react';
import { deleteBlockerAction } from '../state/settingsDelete';
import type { DeleteBlocker } from '../state/settingsDrafts';
import type {
  SettingsMutationResult,
  SettingsSection,
} from '../state/settingsTypes';
import type { ConfirmAction } from './ConfirmDialog';
import type {
  ResourceBanner,
  ResourceDeleteDialogModel,
} from './SettingsResourceSurface';

interface SettingsResourceListOptions<T> {
  revision: number;
  pending: boolean;
  stale: boolean;
  editorOpen: boolean;
  noun: string;
  fallbackMessage: string;
  getKey: (target: T) => string;
  blockerFor: (target: T) => DeleteBlocker | null;
  warningFor: (target: T) => string | null;
  deleteResource: (target: T, revision: number) => Promise<SettingsMutationResult>;
  onNavigate: (section: SettingsSection) => void;
}

interface DeleteDialogState<T> {
  kind: 'blocker' | 'confirm';
  target: T;
  blocker: DeleteBlocker | null;
  warning: string | null;
}

function capitalized(value: string): string {
  return value.length === 0 ? value : value[0].toUpperCase() + value.slice(1);
}

export function useSettingsResourceList<T>(options: SettingsResourceListOptions<T>) {
  const [banner, setBanner] = useState<ResourceBanner | null>(null);
  const [deleteDialog, setDeleteDialog] = useState<DeleteDialogState<T> | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [focusListTick, setFocusListTick] = useState(0);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const prevEditorOpenRef = useRef(options.editorOpen);

  useEffect(() => {
    const previous = prevEditorOpenRef.current;
    prevEditorOpenRef.current = options.editorOpen;
    if (!options.editorOpen && (previous || focusListTick > 0)) {
      headingRef.current?.focus();
    }
  }, [options.editorOpen, focusListTick]);

  const showBanner = (next: ResourceBanner) => setBanner(next);
  const clearBanner = () => setBanner(null);

  const askDelete = (target: T) => {
    setDeleteError(null);
    const blocker = options.blockerFor(target);
    if (blocker) {
      setDeleteDialog({ kind: 'blocker', target, blocker, warning: null });
      return;
    }
    setDeleteDialog({
      kind: 'confirm',
      target,
      blocker: null,
      warning: options.warningFor(target),
    });
  };

  const confirmDelete = async (target: T) => {
    if (deleting || options.pending || options.stale) return;
    setDeleting(true);
    setDeleteError(null);
    const outcome = await options.deleteResource(target, options.revision);
    setDeleting(false);
    if (outcome.ok) {
      const key = options.getKey(target);
      setDeleteDialog(null);
      setBanner({ message: `${capitalized(options.noun)} "${key}" deleted.` });
      setFocusListTick((tick) => tick + 1);
      return;
    }
    if (outcome.failure.code === 'revision_conflict') {
      setDeleteDialog(null);
      setDeleteError(null);
      return;
    }
    setDeleteError(outcome.failure.message);
  };

  const closeDelete = () => {
    setDeleteDialog(null);
    setDeleteError(null);
  };

  const deleteDialogModel: ResourceDeleteDialogModel | null = deleteDialog
    ? deleteDialog.kind === 'blocker' && deleteDialog.blocker
      ? { title: deleteDialog.blocker.title, message: deleteDialog.blocker.message }
      : {
          title: `Delete ${options.noun} "${options.getKey(deleteDialog.target)}"?`,
          message: deleteDialog.warning ?? options.fallbackMessage,
        }
    : null;

  const deleteActions = (): ConfirmAction[] => {
    if (!deleteDialog) return [];
    if (deleteDialog.kind === 'blocker' && deleteDialog.blocker) {
      const actions: ConfirmAction[] = deleteDialog.blocker.actions.map((action) => {
        const meta = deleteBlockerAction(action);
        return {
          label: meta.label,
          variant: 'secondary',
          onClick: () => {
            setDeleteDialog(null);
            options.onNavigate(meta.section);
          },
        };
      });
      actions.push({
        label: 'Close',
        variant: 'primary',
        onClick: () => setDeleteDialog(null),
      });
      return actions;
    }
    const target = deleteDialog.target;
    return [
      { label: 'Cancel', variant: 'secondary', onClick: () => setDeleteDialog(null) },
      {
        label: `Delete ${options.noun}`,
        variant: 'danger',
        disabled: options.stale,
        onClick: () => void confirmDelete(target),
      },
    ];
  };

  return {
    banner,
    showBanner,
    clearBanner,
    headingRef,
    askDelete,
    deleteDialog: deleteDialogModel,
    deleteActions,
    deletePending: deleteDialog
      ? deleteDialog.kind === 'confirm'
        ? deleting || options.pending
        : options.pending
      : false,
    deleteError: deleteDialog?.kind === 'confirm' ? deleteError : null,
    closeDelete,
  };
}
