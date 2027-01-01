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
  revisions: Record<string, DetailRevision>;
  pendingSave: SessionTarget | null;
}

export const INITIAL_DETAIL_FRESHNESS: DetailFreshness = {
  revisions: {},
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

function bumpDetailRevision(
  current: DetailRevision,
  ...fields: Array<keyof DetailRevision>
): DetailRevision {
  const next = { ...current };
  for (const field of fields) next[field] += 1;
  return next;
}

function revisionFor(state: DetailFreshness, sessionId: string | null): DetailRevision {
  if (sessionId === null) return INITIAL_DETAIL_REVISION;
  return state.revisions[sessionId] ?? INITIAL_DETAIL_REVISION;
}

function updateRevision(
  state: DetailFreshness,
  sessionId: string | null,
  ...fields: Array<keyof DetailRevision>
): DetailFreshness {
  if (sessionId === null) return state;
  const current = revisionFor(state, sessionId);
  return {
    ...state,
    revisions: {
      ...state.revisions,
      [sessionId]: bumpDetailRevision(current, ...fields),
    },
  };
}

export function captureDetailRevision(
  state: DetailFreshness,
  sessionId: string | null,
): DetailRevision {
  return { ...revisionFor(state, sessionId) };
}

export function recordModelChange(
  state: DetailFreshness,
  sessionId: string | null,
  source: SessionFieldChangeSource,
): DetailFreshness {
  if (source === 'persisted') return state;
  return updateRevision(state, sessionId, 'model');
}

export function recordShellChange(
  state: DetailFreshness,
  sessionId: string | null,
  source: SessionFieldChangeSource,
): DetailFreshness {
  if (source === 'persisted') return state;
  return updateRevision(state, sessionId, 'shell');
}

export function beginContextSave(
  state: DetailFreshness,
  target: SessionTarget,
): DetailFreshness {
  return {
    ...updateRevision(state, target.sessionId, 'context'),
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
    freshness: updateRevision(state, target.sessionId, 'context'),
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

export function freshFieldsForDetail(
  state: DetailFreshness,
  detailId: string,
  captured: DetailRevision,
  pending: DetailPending,
): FreshDetailFields {
  const current = revisionFor(state, detailId);
  const model = !pending.model && captured.model === current.model;
  const shell = !pending.shell && captured.shell === current.shell;
  const context =
    model &&
    !(state.pendingSave !== null && state.pendingSave.sessionId === detailId) &&
    captured.context === current.context;
  return { model, shell, context };
}
