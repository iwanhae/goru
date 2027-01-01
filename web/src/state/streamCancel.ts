import { errorMessage } from './errors.ts';

interface CancelTrackerHooks {
  cancelSession(sessionId: string): Promise<boolean>;
  reportError(text: string): void;
  currentSession(): string | null;
  activeWork(): boolean;
  activeRunId(): string | null;
  hasPendingPost(sessionId: string): boolean;
  settleUnposted(target: string | null): void;
  clearQueuedInputs(sessionId: string): void;
  markCancelAfterPost(sessionId: string): void;
}

interface CancelTracker {
  clear(): void;
  onRun(activeRunId: string | null): void;
  swallowAgentError(text: string, runId?: string | null): boolean;
  cancel(sessionId: string | null): Promise<void>;
}

interface CancelState {
  sessionId: string;
  runId: string | null;
  accepted: boolean;
  pending: number;
  swallowed: string | null;
}

export function createCancelTracker(hooks: CancelTrackerHooks): CancelTracker {
  let state: CancelState | null = null;

  const clear = () => {
    state = null;
  };

  const onRun = (activeRunId: string | null) => {
    const current = state;
    if (!current) return;
    if (activeRunId === null) {
      if (current.accepted && current.pending === 0) state = null;
      return;
    }
    if (current.runId === null) current.runId = activeRunId;
    else if (current.runId !== activeRunId) state = null;
  };

  const swallowAgentError = (text: string, runId?: string | null): boolean => {
    const current = state;
    if (!current || current.sessionId !== hooks.currentSession()) return false;
    if (current.runId !== null && runId && current.runId !== runId) return false;
    if (current.runId === null && runId) current.runId = runId;
    if (!current.accepted) current.swallowed = current.swallowed ?? text;
    return true;
  };

  const cancel = async (sessionIdToCancel: string | null): Promise<void> => {
    hooks.settleUnposted(sessionIdToCancel);
    if (!sessionIdToCancel) return;
    const currentSession = hooks.currentSession();
    if (currentSession !== null && currentSession !== sessionIdToCancel) return;
    if (!hooks.activeWork() && !hooks.hasPendingPost(sessionIdToCancel)) return;
    const targetRunId = hooks.activeRunId();
    let current = state;
    if (
      !current ||
      current.sessionId !== sessionIdToCancel ||
      (current.accepted && current.runId !== targetRunId) ||
      (current.runId !== null && targetRunId !== null && current.runId !== targetRunId)
    ) {
      current = {
        sessionId: sessionIdToCancel,
        runId: targetRunId,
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
    if (state !== captured) return;
    const nowCurrent = hooks.currentSession();
    if (nowCurrent !== null && nowCurrent !== sessionIdToCancel) return;
    captured.pending -= 1;
    if (accepted) {
      captured.accepted = true;
      captured.swallowed = null;
      hooks.clearQueuedInputs(sessionIdToCancel);
      if (captured.pending === 0 && !hooks.activeWork() && !hooks.hasPendingPost(sessionIdToCancel)) {
        state = null;
      }
      return;
    }
    if (failure === undefined && hooks.hasPendingPost(sessionIdToCancel)) {
      hooks.markCancelAfterPost(sessionIdToCancel);
    }
    if (captured.pending > 0) return;
    const swallowed = captured.swallowed;
    state = null;
    if (nowCurrent === null || nowCurrent === sessionIdToCancel) {
      if (swallowed !== null) hooks.reportError(swallowed);
      else if (failure !== undefined) hooks.reportError(failure);
    }
  };

  return { clear, onRun, swallowAgentError, cancel };
}
