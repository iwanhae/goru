import type { DeleteBlocker } from './settingsDrafts.ts';

export interface ResourceBanner {
  message: string;
  hint?: string;
}

export interface ResourceDeleteDialogModel {
  title: string;
  message: string;
}

interface ResourceDeleteDialogState<T> {
  kind: 'blocker' | 'confirm';
  target: T;
  blocker: DeleteBlocker | null;
  warning: string | null;
}

export interface ResourceListState<T> {
  banner: ResourceBanner | null;
  deleteDialog: ResourceDeleteDialogState<T> | null;
  deleting: boolean;
  deleteError: string | null;
  focusListTick: number;
}

export function createResourceListState<T>(): ResourceListState<T> {
  return {
    banner: null,
    deleteDialog: null,
    deleting: false,
    deleteError: null,
    focusListTick: 0,
  };
}

export function resetResourceListOnLoad<T>(
  state: ResourceListState<T>,
  previousGeneration: number,
  loadGeneration: number,
): ResourceListState<T> {
  if (previousGeneration === loadGeneration) return state;
  return createResourceListState<T>();
}
