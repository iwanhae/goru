import type {
  Config,
  ConfigLoad,
  ContextWindowUpdate,
  GlobalExpandState,
  SessionDetail,
  SessionListRefresh,
  SessionSummary,
  ShellOption,
  WorkspaceAlert,
} from './types.ts';

const MOBILE_BREAKPOINT_PX = 720;

export function isMobileViewport(width: number): boolean {
  return width <= MOBILE_BREAKPOINT_PX;
}

export function toggleGlobalExpand(state: GlobalExpandState): GlobalExpandState {
  return { version: state.version + 1, open: !state.open };
}

interface RequestSequence {
  next(): number;
  isCurrent(ticket: number): boolean;
  claimNewest(ticket: number): boolean;
}

export function createRequestSequence(): RequestSequence {
  let latest = 0;
  let lastApplied = 0;
  return {
    next: () => {
      latest += 1;
      return latest;
    },
    isCurrent: (ticket) => ticket === latest,
    claimNewest: (ticket) => {
      if (ticket <= lastApplied) return false;
      lastApplied = ticket;
      return true;
    },
  };
}

const ACTIVATION_SUPERSEDED =
  'The active session changed while a new one was being created. Send the message again.';

export function sessionListRefreshFailed(
  action: string,
  visibleAfterReload: string,
  reason: string,
): string {
  return `The session was ${action}, but the session list could not be refreshed (${reason}). Reload the page to see ${visibleAfterReload}.`;
}

export function replacementLoadFailed(reason: string): string {
  return `The session was deleted, but the next session could not be opened (${reason}). Send a message to start a fresh session.`;
}

type ActivationResult<T> =
  | { status: 'applied'; value: T }
  | { status: 'superseded' };

type ActivationApply<T> = (value: T) => void | Promise<void>;

async function applyIfCurrent<T>(
  sequence: RequestSequence,
  ticket: number,
  value: T,
  apply: ActivationApply<T>,
): Promise<ActivationResult<T>> {
  if (!sequence.isCurrent(ticket)) return { status: 'superseded' };
  await apply(value);
  return { status: 'applied', value };
}

export async function applyIfNewest<T>(
  sequence: RequestSequence,
  ticket: number,
  value: T,
  apply: ActivationApply<T>,
): Promise<ActivationResult<T>> {
  if (!sequence.claimNewest(ticket)) return { status: 'superseded' };
  await apply(value);
  return { status: 'applied', value };
}

export async function runActivation<T>(
  sequence: RequestSequence,
  ticket: number,
  work: () => Promise<T>,
  apply: ActivationApply<T>,
): Promise<ActivationResult<T>> {
  let value: T;
  try {
    value = await work();
  } catch (err) {
    if (sequence.isCurrent(ticket)) throw err;
    return { status: 'superseded' };
  }
  return applyIfCurrent(sequence, ticket, value, apply);
}

export async function ensureActivation<T>(
  sequence: RequestSequence,
  ticket: number,
  work: () => Promise<T>,
  apply: ActivationApply<T>,
  onSuperseded: () => void,
): Promise<T> {
  const result = await runActivation(sequence, ticket, work, apply);
  if (result.status === 'superseded') {
    onSuperseded();
    throw new Error(ACTIVATION_SUPERSEDED);
  }
  return result.value;
}

export function pickInitialSession(
  sessions: SessionSummary[],
  hashId: string | null,
  storedId: string | null,
): string | null {
  for (const id of [hashId, storedId]) {
    if (id && sessions.some((session) => session.id === id)) return id;
  }
  return sessions.length > 0 ? sessions[0].id : null;
}

export function initErrorMessage(load: ConfigLoad, sessionError: string | null): string | null {
  return load.status === 'failed' ? load.error : sessionError;
}

export interface RenameTarget {
  id: string;
  title?: string;
}

export type RenameCommit =
  | { status: 'ignored' }
  | { status: 'dismissed' }
  | { status: 'committed'; title: string };

export function renameCommit(
  editingId: string | null,
  editingTitle: string,
  sess: RenameTarget,
): RenameCommit {
  if (editingId !== sess.id) return { status: 'ignored' };
  const trimmed = editingTitle.trim();
  if (!trimmed || trimmed === (sess.title ?? '')) return { status: 'dismissed' };
  return { status: 'committed', title: trimmed };
}

interface DeletionEffects {
  clearActiveSession: () => void;
  report: (message: string) => void;
  replaceActiveSession: (sessions: SessionSummary[]) => Promise<void>;
}

export function sessionInTree(
  sessions: SessionSummary[],
  candidateId: string | null,
  rootId: string,
): boolean {
  if (!candidateId) return false;
  const byId = new Map(sessions.map((session) => [session.id, session]));
  const seen = new Set<string>();
  let current: string | undefined = candidateId;
  while (current && !seen.has(current)) {
    if (current === rootId) return true;
    seen.add(current);
    current = byId.get(current)?.parent_id;
  }
  return false;
}

export function activeSessionDeleted(
  refresh: SessionListRefresh,
  activeId: string | null,
  deletedId: string,
  activeInDeletedTree = false,
): boolean {
  if (!refresh.ok) return activeId === deletedId || activeInDeletedTree;
  return activeId !== null && !refresh.sessions.some((session) => session.id === activeId);
}

export function deletionRemovedActive(
  sessionsBefore: SessionSummary[],
  refresh: SessionListRefresh,
  activeId: string | null,
  deletedId: string,
): boolean {
  return activeSessionDeleted(
    refresh,
    activeId,
    deletedId,
    sessionInTree(sessionsBefore, activeId, deletedId),
  );
}

export function mergeSessionSummary(
  listed: SessionSummary | undefined,
  detail: SessionDetail | null,
): SessionSummary | undefined {
  if (!detail) return listed;
  if (!listed) return detail;
  return {
    ...listed,
    title: detail.title || listed.title,
    workdir: detail.workdir ?? listed.workdir,
    model: detail.model ?? listed.model,
    shell: detail.shell || listed.shell,
    parent_id: detail.parent_id ?? listed.parent_id,
    agent: detail.agent ?? listed.agent,
    status: detail.status ?? listed.status,
  };
}

export async function settleDeletion(
  refresh: SessionListRefresh,
  wasActive: boolean,
  effects: DeletionEffects,
): Promise<void> {
  if (!refresh.ok) {
    if (wasActive) effects.clearActiveSession();
    effects.report(sessionListRefreshFailed('deleted', 'the remaining sessions', refresh.reason));
    return;
  }
  if (wasActive) await effects.replaceActiveSession(refresh.sessions);
}

interface SessionModelTarget {
  sessionId: string | null;
  model: string;
}

export function isSameSessionModel(a: SessionModelTarget, b: SessionModelTarget): boolean {
  return a.sessionId === b.sessionId && a.model === b.model;
}

export function effectiveSessionModel(
  shownModel: string,
  defaultModel: string | null | undefined,
): string {
  return shownModel || defaultModel || '';
}

export function contextWindowFromConfig(
  config: Config | null,
  shownModel: string,
): ContextWindowUpdate | null {
  if (!config) return null;
  const key = effectiveSessionModel(shownModel, config.default_model);
  const option = config.models?.find((item) => item.id === key);
  return option
    ? { contextWindow: option.context_window, isDefault: Boolean(option.context_window_default) }
    : null;
}

export function activeModelTargetFor(
  sessionId: string | null,
  shownModel: string,
  config: Config | null,
): SessionModelTarget {
  return { sessionId, model: shownModel || config?.default_model || '' };
}

export function shellDisplayLabel(
  shell: string,
  defaultShell: string | null | undefined,
): string {
  if (shell && shell !== 'auto') return shell;
  return defaultShell ? `Auto (${defaultShell})` : 'Auto';
}

export function shellOptions(
  available: string[],
  current: string,
  defaultShell: string | null | undefined,
): ShellOption[] {
  const selected = current || 'auto';
  const ids = available.filter((id) => id !== 'auto');
  if (selected !== 'auto' && !ids.includes(selected)) ids.push(selected);
  return [
    { value: 'auto', label: shellDisplayLabel('auto', defaultShell) },
    ...ids.map((id) => ({ value: id, label: id })),
  ];
}

function shouldFollowPersistedModel(shown: SessionModelTarget, pick: SessionModelTarget): boolean {
  return shown.sessionId === pick.sessionId && shown.model !== pick.model;
}

export function reportedWorkspaceAlert(
  current: WorkspaceAlert | null,
  message: string,
): WorkspaceAlert {
  return { id: (current?.id ?? 0) + 1, message };
}

export interface ModelPick {
  sessionId: string;
  model: string;
  ticket: number;
}

interface ModelPickQueue {
  enqueue(sessionId: string, model: string): void;
  isLatest(pick: ModelPick): boolean;
}

export function createModelPickQueue(
  persist: (pick: ModelPick) => Promise<unknown>,
  onFailed: (pick: ModelPick, reason: unknown) => void,
): ModelPickQueue {
  let chain: Promise<void> = Promise.resolve();
  let ticket = 0;
  const latest = new Map<string, number>();
  const isLatest = (pick: ModelPick) => latest.get(pick.sessionId) === pick.ticket;
  return {
    isLatest,
    enqueue(sessionId, model) {
      ticket += 1;
      const pick: ModelPick = { sessionId, model, ticket };
      latest.set(sessionId, ticket);
      chain = chain.then(async () => {
        if (!isLatest(pick)) return;
        try {
          await persist(pick);
        } catch (err) {
          if (isLatest(pick)) onFailed(pick, err);
        }
      });
    },
  };
}

export interface ModelView {
  shown: SessionModelTarget;
  persistedModel: string;
}

export interface ModelSettlement {
  persistedModel: string | null;
  shownModel: string | null;
}

const noModelChange: ModelSettlement = { persistedModel: null, shownModel: null };

export function settlePersistedPick(
  view: ModelView,
  pick: ModelPick,
  persistedModel: string,
  latest: boolean,
): ModelSettlement {
  if (view.shown.sessionId !== pick.sessionId) return noModelChange;
  const follow = latest && shouldFollowPersistedModel(view.shown, pick);
  return { persistedModel, shownModel: follow ? persistedModel : null };
}

export function settleFailedPick(view: ModelView, pick: ModelPick): ModelSettlement {
  if (!isSameSessionModel(view.shown, pick)) return noModelChange;
  return { persistedModel: null, shownModel: view.persistedModel };
}
