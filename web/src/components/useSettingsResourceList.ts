import { useEffect, useRef, useState } from 'react';
import { deleteBlockerAction } from '../state/settingsDelete';
import {
  createResourceListState,
  resetResourceListOnLoad,
  type ResourceDeleteDialogModel,
  type ResourceListState,
} from '../state/settingsResource';
import type { DeleteBlocker } from '../state/settingsDrafts';
import type {
  SettingsMutationResult,
  SettingsSection,
} from '../state/settingsTypes';
import type { ConfirmAction } from './ConfirmDialog';
import { useSettingsContext } from './SettingsContext';

interface SettingsResourceListOptions<T> {
  editorOpen: boolean;
  noun: string;
  fallbackMessage: string;
  getKey: (target: T) => string;
  blockerFor: (target: T) => DeleteBlocker | null;
  warningFor: (target: T) => string | null;
  deleteResource: (target: T, revision: number) => Promise<SettingsMutationResult>;
  onNavigate: (section: SettingsSection) => void;
}

function capitalized(value: string): string {
  return value.length === 0 ? value : value[0].toUpperCase() + value.slice(1);
}

export function useSettingsResourceList<T>(options: SettingsResourceListOptions<T>) {
  const { snapshot, pending, stale, loadGeneration } = useSettingsContext();
  const [state, setState] = useState<ResourceListState<T>>(() =>
    createResourceListState<T>(),
  );
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const prevEditorOpenRef = useRef(options.editorOpen);
  const lastLoadGenerationRef = useRef(loadGeneration);

  useEffect(() => {
    const previous = lastLoadGenerationRef.current;
    if (previous === loadGeneration) return;
    lastLoadGenerationRef.current = loadGeneration;
    setState((current) => resetResourceListOnLoad(current, previous, loadGeneration));
  }, [loadGeneration]);

  useEffect(() => {
    const previous = prevEditorOpenRef.current;
    prevEditorOpenRef.current = options.editorOpen;
    if (!options.editorOpen && (previous || state.focusListTick > 0)) {
      headingRef.current?.focus();
    }
  }, [options.editorOpen, state.focusListTick]);

  const showBanner = (next: ResourceListState<T>['banner']) =>
    setState((current) => ({ ...current, banner: next }));
  const clearBanner = () =>
    setState((current) =>
      current.banner === null ? current : { ...current, banner: null },
    );

  const askDelete = (target: T) => {
    const blocker = options.blockerFor(target);
    setState((current) => ({
      ...current,
      deleteError: null,
      deleteDialog: blocker
        ? { kind: 'blocker', target, blocker, warning: null }
        : {
            kind: 'confirm',
            target,
            blocker: null,
            warning: options.warningFor(target),
          },
    }));
  };

  const confirmDelete = async (target: T) => {
    if (state.deleting || pending || stale) return;
    setState((current) => ({ ...current, deleting: true, deleteError: null }));
    const outcome = await options.deleteResource(target, snapshot.revision);
    if (outcome.ok) {
      const key = options.getKey(target);
      const message = `${capitalized(options.noun)} "${key}" deleted.`;
      setState((current) => ({
        ...current,
        deleting: false,
        deleteDialog: null,
        deleteError: null,
        banner: { message },
        focusListTick: current.focusListTick + 1,
      }));
      return;
    }
    if (outcome.failure.code === 'revision_conflict') {
      setState((current) => ({
        ...current,
        deleting: false,
        deleteDialog: null,
        deleteError: null,
      }));
      return;
    }
    setState((current) => ({
      ...current,
      deleting: false,
      deleteError: outcome.failure.message,
    }));
  };

  const closeDelete = () => {
    setState((current) => ({
      ...current,
      deleteDialog: null,
      deleteError: null,
    }));
  };

  const deleteDialog = state.deleteDialog;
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
            setState((current) => ({ ...current, deleteDialog: null }));
            options.onNavigate(meta.section);
          },
        };
      });
      actions.push({
        label: 'Close',
        variant: 'primary',
        onClick: () => setState((current) => ({ ...current, deleteDialog: null })),
      });
      return actions;
    }
    const target = deleteDialog.target;
    return [
      {
        label: 'Cancel',
        variant: 'secondary',
        onClick: () => setState((current) => ({ ...current, deleteDialog: null })),
      },
      {
        label: `Delete ${options.noun}`,
        variant: 'danger',
        disabled: stale,
        onClick: () => void confirmDelete(target),
      },
    ];
  };

  return {
    banner: state.banner,
    showBanner,
    clearBanner,
    headingRef,
    askDelete,
    deleteDialog: deleteDialogModel,
    deleteActions,
    deletePending: deleteDialog
      ? deleteDialog.kind === 'confirm'
        ? state.deleting || pending
        : pending
      : false,
    deleteError: deleteDialog?.kind === 'confirm' ? state.deleteError : null,
    closeDelete,
  };
}
