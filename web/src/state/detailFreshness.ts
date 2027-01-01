import type { SessionFieldChangeSource } from './optimisticField.ts';
import { sameSessionTarget, type SessionTarget } from './sessionTarget.ts';
import type { ContextWindowUpdate } from './types.ts';

export interface DetailRevision {
  model: number;
  shell: number;
  context: number;
}

export const INITIAL_DETAIL_REVISION: DetailRevision = {
  model: 0,
  shell: 0,
  context: 0,
};

export interface DetailFreshness {
  revision: DetailRevision;
  pendingSave: SessionTarget | null;
}

export const INITIAL_DETAIL_FRESHNESS: DetailFreshness = {
  revision: INITIAL_DETAIL_REVISION,
  pendingSave: null,
};

export interface DetailPending {
  model: boolean;
  shell: boolean;
}

export interface FreshDetailFields {
  model: boolean;
  shell: boolean;
  context: boolean;
}

export function bumpDetailRevision(
  current: DetailRevision,
  ...fields: Array<keyof DetailRevision>
): DetailRevision {
  const next = { ...current };
  for (const field of fields) next[field] += 1;
  return next;
}

export function captureDetailRevision(state: DetailFreshness): DetailRevision {
  return { ...state.revision };
}

export function recordModelChange(
  state: DetailFreshness,
  source: SessionFieldChangeSource,
): DetailFreshness {
  if (source === 'persisted') return state;
  return {
    ...state,
    revision: bumpDetailRevision(state.revision, 'model'),
  };
}

export function recordShellChange(
  state: DetailFreshness,
  source: SessionFieldChangeSource,
): DetailFreshness {
  if (source === 'persisted') return state;
  return {
    ...state,
    revision: bumpDetailRevision(state.revision, 'shell'),
  };
}

export function beginContextSave(
  state: DetailFreshness,
  target: SessionTarget,
): DetailFreshness {
  return {
    revision: bumpDetailRevision(state.revision, 'context'),
    pendingSave: target,
  };
}

export function endContextSave(
  state: DetailFreshness,
  target: SessionTarget,
): DetailFreshness {
  if (state.pendingSave !== target) return state;
  return { ...state, pendingSave: null };
}

export interface RecordedContextUpdate {
  freshness: DetailFreshness;
  apply: boolean;
}

function recordContextUpdate(
  state: DetailFreshness,
  update: ContextWindowUpdate | null,
  target: SessionTarget,
  activeTarget: SessionTarget,
  bumpRevision: boolean,
): RecordedContextUpdate {
  if (!update || !sameSessionTarget(target, activeTarget)) {
    return { freshness: state, apply: false };
  }
  if (!bumpRevision) return { freshness: state, apply: true };
  return {
    freshness: {
      ...state,
      revision: bumpDetailRevision(state.revision, 'context'),
    },
    apply: true,
  };
}

export function recordLocalContextUpdate(
  state: DetailFreshness,
  update: ContextWindowUpdate | null,
  target: SessionTarget,
  activeTarget: SessionTarget,
): RecordedContextUpdate {
  return recordContextUpdate(state, update, target, activeTarget, true);
}

export function recordDetailContextUpdate(
  state: DetailFreshness,
  update: ContextWindowUpdate | null,
  target: SessionTarget,
  activeTarget: SessionTarget,
): RecordedContextUpdate {
  return recordContextUpdate(state, update, target, activeTarget, false);
}

export function freshDetailFields(
  captured: DetailRevision,
  current: DetailRevision,
  pending: DetailPending & { context?: boolean },
): FreshDetailFields {
  const model = !pending.model && captured.model === current.model;
  const shell = !pending.shell && captured.shell === current.shell;
  const context =
    model && !pending.context && captured.context === current.context;
  return { model, shell, context };
}

export function freshFieldsForDetail(
  state: DetailFreshness,
  detailId: string,
  captured: DetailRevision,
  pending: DetailPending,
): FreshDetailFields {
  return freshDetailFields(captured, state.revision, {
    model: pending.model,
    shell: pending.shell,
    context: state.pendingSave !== null && state.pendingSave.sessionId === detailId,
  });
}
