import {
  createSettingsDrafts,
  reduceSettingsDrafts,
  syncDraftsForMutation,
} from './settingsDraftStore.ts';
import type {
  SettingsDraftAction,
  SettingsDraftState,
} from './settingsDrafts.ts';
import type {
  SettingsChangeKind,
  SettingsSnapshot,
} from './settingsTypes.ts';

export interface AcceptedMutation {
  seq: number;
  kind: SettingsChangeKind;
}

export interface SettingsStoreState {
  snapshot: SettingsSnapshot | null;
  stale: boolean;
  drafts: SettingsDraftState | null;
  acceptedMutation: AcceptedMutation | null;
}

export const INITIAL_SETTINGS_STORE: SettingsStoreState = {
  snapshot: null,
  stale: false,
  drafts: null,
  acceptedMutation: null,
};

export type SettingsStoreAction =
  | { type: 'loadAccepted'; snapshot: SettingsSnapshot }
  | { type: 'mutationAccepted'; snapshot: SettingsSnapshot; kind: SettingsChangeKind }
  | { type: 'revisionConflict' }
  | { type: 'draft'; action: SettingsDraftAction };

function acceptsSnapshot(
  current: SettingsSnapshot | null,
  next: SettingsSnapshot,
): boolean {
  return current === null || next.revision >= current.revision;
}

export function settingsStoreReducer(
  state: SettingsStoreState,
  action: SettingsStoreAction,
): SettingsStoreState {
  switch (action.type) {
    case 'loadAccepted': {
      if (!acceptsSnapshot(state.snapshot, action.snapshot)) return state;
      return {
        ...state,
        snapshot: action.snapshot,
        stale: false,
        drafts: createSettingsDrafts(action.snapshot),
      };
    }
    case 'mutationAccepted': {
      if (!acceptsSnapshot(state.snapshot, action.snapshot)) return state;
      const drafts =
        state.drafts && state.snapshot
          ? syncDraftsForMutation(
              state.drafts,
              state.snapshot,
              action.snapshot,
              action.kind,
            )
          : createSettingsDrafts(action.snapshot);
      return {
        ...state,
        snapshot: action.snapshot,
        stale: false,
        drafts,
        acceptedMutation: {
          seq: (state.acceptedMutation?.seq ?? 0) + 1,
          kind: action.kind,
        },
      };
    }
    case 'revisionConflict':
      return state.stale ? state : { ...state, stale: true };
    case 'draft': {
      if (!state.snapshot || !state.drafts) return state;
      const drafts = reduceSettingsDrafts(state.drafts, state.snapshot, action.action);
      return drafts === state.drafts ? state : { ...state, drafts };
    }
  }
}
