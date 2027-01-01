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

export interface DetailPending {
  model: boolean;
  shell: boolean;
  context: boolean;
}

export interface FreshDetailFields {
  model: boolean;
  shell: boolean;
  context: boolean;
}

export function captureDetailRevision(current: DetailRevision): DetailRevision {
  return { ...current };
}

export function bumpDetailRevision(
  current: DetailRevision,
  ...fields: Array<keyof DetailRevision>
): DetailRevision {
  const next = { ...current };
  for (const field of fields) next[field] += 1;
  return next;
}

export function freshDetailFields(
  captured: DetailRevision,
  current: DetailRevision,
  pending: DetailPending,
): FreshDetailFields {
  const model = !pending.model && captured.model === current.model;
  const shell = !pending.shell && captured.shell === current.shell;
  const context = model && !pending.context && captured.context === current.context;
  return { model, shell, context };
}
