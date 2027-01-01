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

interface AcceptedMutation {
  seq: number;
  kind: SettingsChangeKind;
}

interface SettingsStoreState {
  snapshot: SettingsSnapshot | null;
  stale: boolean;
  drafts: SettingsDraftState | null;
  acceptedMutations: AcceptedMutation[];
  lastMutationSeq: number;
  loadGeneration: number;
}

export const INITIAL_SETTINGS_STORE: SettingsStoreState = {
  snapshot: null,
  stale: false,
  drafts: null,
  acceptedMutations: [],
  lastMutationSeq: 0,
  loadGeneration: 0,
};

type SettingsStoreAction =
  | { type: 'loadAccepted'; snapshot: SettingsSnapshot }
  | { type: 'mutationAccepted'; snapshot: SettingsSnapshot; kind: SettingsChangeKind }
  | { type: 'pruneAcceptedMutations'; throughSeq: number }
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
        loadGeneration: state.loadGeneration + 1,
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
      const seq = state.lastMutationSeq + 1;
      return {
        ...state,
        snapshot: action.snapshot,
        stale: false,
        drafts,
        lastMutationSeq: seq,
        acceptedMutations: [
          ...state.acceptedMutations,
          { seq, kind: action.kind },
        ],
      };
    }
    case 'pruneAcceptedMutations': {
      const remaining = state.acceptedMutations.filter(
        (mutation) => mutation.seq > action.throughSeq,
      );
      if (remaining.length === state.acceptedMutations.length) return state;
      return { ...state, acceptedMutations: remaining };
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

export function drainAcceptedMutations(
  mutations: readonly AcceptedMutation[],
  lastSeenSeq: number,
  notify: (kind: SettingsChangeKind) => void,
): number {
  let seq = lastSeenSeq;
  for (const mutation of mutations) {
    if (mutation.seq <= seq) continue;
    seq = mutation.seq;
    notify(mutation.kind);
  }
  return seq;
}
