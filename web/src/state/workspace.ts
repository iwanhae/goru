import { deriveContextWindow } from './contextMetrics.ts';
import type { SessionFieldTarget } from './optimisticField.ts';
import type {
  Config,
  ConfigLoad,
  ContextWindowUpdate,
  SessionListRefresh,
  SessionSummary,
  ShellOption,
  ToolExpansionState,
  WorkspaceAlert,
} from './types.ts';

const MOBILE_BREAKPOINT_PX = 720;

export function isMobileViewport(width: number): boolean {
  return width <= MOBILE_BREAKPOINT_PX;
}

export const INITIAL_TOOL_EXPANSION: ToolExpansionState = { baselineOpen: false, overrides: {} };

export function toolIsExpanded(state: ToolExpansionState, id: string): boolean {
  return Object.prototype.hasOwnProperty.call(state.overrides, id)
    ? state.overrides[id]
    : state.baselineOpen;
}

export function toggleAllTools(state: ToolExpansionState): ToolExpansionState {
  return { baselineOpen: !state.baselineOpen, overrides: {} };
}

export function setToolExpanded(
  state: ToolExpansionState,
  id: string,
  open: boolean,
): ToolExpansionState {
  if (toolIsExpanded(state, id) === open) return state;
  const overrides = { ...state.overrides };
  if (open === state.baselineOpen) delete overrides[id];
  else overrides[id] = open;
  return { baselineOpen: state.baselineOpen, overrides };
}

export type SessionLockReason = 'idle' | 'busy' | 'read-only' | 'busy-read-only';

export interface SessionLock {
  reason: SessionLockReason;
  sessionActionsLocked: boolean;
  chatLocked: boolean;
  readOnly: boolean;
  settingsMutable: boolean;
}

export function sessionLock(streaming: boolean, busy: boolean, readOnly: boolean): SessionLock {
  const busyBlocked = streaming || busy;
  const reason: SessionLockReason = busyBlocked
    ? readOnly
      ? 'busy-read-only'
      : 'busy'
    : readOnly
      ? 'read-only'
      : 'idle';
  return {
    reason,
    sessionActionsLocked: busyBlocked,
    chatLocked: busyBlocked || readOnly,
    readOnly,
    settingsMutable: !streaming,
  };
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
  return deriveContextWindow(option);
}

export function activeModelTargetFor(
  sessionId: string | null,
  shownModel: string,
  config: Config | null,
): SessionFieldTarget<string> {
  return {
    sessionId,
    value: shownModel || config?.default_model || '',
  };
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

export function reportedWorkspaceAlert(
  current: WorkspaceAlert | null,
  message: string,
): WorkspaceAlert {
  return { id: (current?.id ?? 0) + 1, message };
}
