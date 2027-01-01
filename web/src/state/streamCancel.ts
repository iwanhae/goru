import { errorMessage } from './errors.ts';
import { appendErrorMessage } from './timeline.ts';
import type { TimelineState } from './types.ts';

interface PendingSubmissionView {
  sessionId: string | null;
  turnId: string;
  posted: boolean;
}

interface CancelTrackerHooks {
  cancelSession(sessionId: string): Promise<boolean>;
  currentTimeline(): TimelineState;
  commit(state: TimelineState): void;
  currentSession(): string | null;
  activeWork(): boolean;
  activeTurnId(): string | null;
  queuedTurnId(): string | null;
  pendingSubmission(): PendingSubmissionView | null;
  settlePendingSubmission(): void;
  markCancelAfterPost(): void;
}

interface CancelTracker {
  clear(): void;
  bindTurn(sessionId: string, turnId: string): void;
  swallow(text: string, turnId?: string | null): boolean;
  completeTurn(turnId: string): void;
  cancel(sessionId: string | null): Promise<void>;
}

interface CancelState {
  sessionId: string;
  turnId: string | null;
  accepted: boolean;
  pending: number;
  swallowed: string | null;
}

export function createCancelTracker(hooks: CancelTrackerHooks): CancelTracker {
  let state: CancelState | null = null;

  const clear = () => {
    state = null;
  };

  const bindTurn = (sessionId: string, turnId: string) => {
    if (state && state.sessionId === sessionId && state.turnId === null) {
      state.turnId = turnId;
    }
  };

  const swallow = (text: string, turnId?: string | null): boolean => {
    const current = state;
    if (!current || current.sessionId !== hooks.currentSession()) return false;
    if (current.turnId && turnId && current.turnId !== turnId) return false;
    if (turnId && !current.turnId) current.turnId = turnId;
    if (!current.accepted) current.swallowed = current.swallowed ?? text;
    return true;
  };

  const completeTurn = (turnId: string) => {
    if (
      state &&
      state.accepted &&
      state.pending === 0 &&
      (state.turnId === turnId || state.turnId === null)
    ) {
      state = null;
    }
  };

  const cancel = async (sessionIdToCancel: string | null): Promise<void> => {
    const submission = hooks.pendingSubmission();
    if (submission && !submission.posted) {
      hooks.settlePendingSubmission();
      if (sessionIdToCancel) {
        try {
          await hooks.cancelSession(sessionIdToCancel);
        } catch {
          return;
        }
      }
      return;
    }
    if (!sessionIdToCancel || hooks.currentSession() !== sessionIdToCancel) return;
    if (!hooks.activeWork() && (!submission || submission.sessionId !== sessionIdToCancel)) {
      return;
    }
    const targetTurnId =
      hooks.activeTurnId() ??
      hooks.queuedTurnId() ??
      (submission?.turnId || null);
    let current = state;
    if (
      !current ||
      current.sessionId !== sessionIdToCancel ||
      (current.accepted && !submission) ||
      (current.turnId !== null && targetTurnId !== null && current.turnId !== targetTurnId)
    ) {
      current = {
        sessionId: sessionIdToCancel,
        turnId: targetTurnId,
        accepted: false,
        pending: 0,
        swallowed: null,
      };
      state = current;
    }
    current.pending += 1;
    const captured = current;
    let accepted = false;
    let failure: string | undefined;
    try {
      accepted = await hooks.cancelSession(sessionIdToCancel);
    } catch (err) {
      failure = errorMessage(err);
    }
    if (state !== captured || hooks.currentSession() !== sessionIdToCancel) return;
    captured.pending -= 1;
    if (accepted) {
      captured.accepted = true;
      captured.swallowed = null;
      return;
    }
    if (captured.accepted) return;
    if (
      failure === undefined &&
      submission &&
      submission.sessionId === sessionIdToCancel &&
      submission.turnId === ''
    ) {
      hooks.markCancelAfterPost();
    }
    if (captured.pending > 0) return;
    const swallowed = captured.swallowed;
    state = null;
    if (swallowed !== null) {
      hooks.commit(appendErrorMessage(hooks.currentTimeline(), swallowed));
    } else if (failure !== undefined) {
      hooks.commit(appendErrorMessage(hooks.currentTimeline(), failure));
    }
  };

  return { clear, bindTurn, swallow, completeTurn, cancel };
}
