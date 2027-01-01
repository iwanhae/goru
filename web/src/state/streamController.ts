import { errorMessage } from './errors.ts';
import {
  appendTurnInputs,
  applyRecordMessages,
  runStatusFromTurn,
  timelineFromDetail,
} from './recordProjection.ts';
import { INITIAL_DETAIL_REVISION, type DetailRevision } from './detailFreshness.ts';
import { createCancelTracker } from './streamCancel.ts';
import {
  appendErrorMessage,
  createInitialTimelineState,
  finalizeStream,
  reduceAgentEvent,
  setRunStatus,
} from './timeline.ts';
import { failureText } from './timelineItems.ts';
import type { SessionDetail, SessionEvent, StoredMessage, TimelineState, TurnView } from './types.ts';
import type { SendChatContext, StreamController, StreamControllerDeps } from './streamTypes.ts';

export type { SendChatContext, StreamController, StreamControllerDeps } from './streamTypes.ts';
interface Submission {
  sessionId: string | null;
  turnId: string;
  ctx: SendChatContext;
  posted: boolean;
  cancelAfterPost: boolean;
  done: Promise<void>;
  resolve: () => void;
}

interface Subscription {
  sessionId: string;
  revision: DetailRevision;
  close: () => void;
}

interface SnapshotWaiter {
  promise: Promise<void>;
  resolve: () => void;
}
const COMPACT_COMMAND = /^\/compact(?:\s+([\s\S]+))?$/i;
const NOTHING_TO_COMPACT = 'Nothing to compact yet: send a message first.';
function isTerminal(state: string): boolean {
  return state === 'completed' || state === 'failed' || state === 'canceled' || state === 'interrupted';
}

export function createStreamController(deps: StreamControllerDeps): StreamController {
  let timeline = createInitialTimelineState();
  let sessionId: string | null = null;
  let subscription: Subscription | null = null;
  let snapshotWaiter: SnapshotWaiter | null = null;
  let waiter: Submission | null = null;
  let activeTurn: TurnView | null = null;
  const queuedTurns = new Map<string, TurnView>();
  const finishedTurns = new Set<string>();
  let erroredTurnId: string | null = null;

  const now = (): number => deps.now?.() ?? Date.now();

  const commit = (next: TimelineState) => {
    if (next === timeline) return;
    timeline = next;
    deps.commit(next);
  };

  const update = (reduce: (prev: TimelineState) => TimelineState) => commit(reduce(timeline));

  const reportError = (error: string | undefined) => {
    update((prev) => appendErrorMessage(prev, failureText(error)));
  };

  const activeWork = (): boolean => activeTurn !== null || queuedTurns.size > 0;

  const primaryTurn = (): TurnView | undefined =>
    activeTurn ?? queuedTurns.values().next().value;

  const submissionMaxSteps = (turnId?: string): number => {
    if (!waiter || waiter.sessionId !== sessionId) return 0;
    if (turnId && waiter.turnId && waiter.turnId !== turnId) return 0;
    return waiter.ctx.maxSteps;
  };

  const deriveRunStatus = (state: TimelineState): TimelineState => {
    const primary = primaryTurn();
    return setRunStatus(
      state,
      primary ? runStatusFromTurn(primary, now(), submissionMaxSteps(primary.id)) : null,
    );
  };

  const settleWaiter = () => {
    const current = waiter;
    if (!current) return;
    waiter = null;
    void current.ctx.onComplete().catch(() => undefined);
    current.resolve();
  };

  const cancelTracker = createCancelTracker({
    cancelSession: (id) => deps.cancelSession(id),
    reportError: (text) => reportError(text),
    currentSession: () => sessionId,
    activeWork,
    activeTurnId: () => activeTurn?.id ?? null,
    queuedTurnId: () => queuedTurns.values().next().value?.id ?? null,
    pendingSubmission: () =>
      waiter ? { sessionId: waiter.sessionId, turnId: waiter.turnId, posted: waiter.posted } : null,
    settlePendingSubmission: settleWaiter,
    markCancelAfterPost: () => {
      if (waiter) waiter.cancelAfterPost = true;
    },
  });

  const closeStream = () => {
    const current = subscription;
    subscription = null;
    current?.close();
    const ready = snapshotWaiter;
    snapshotWaiter = null;
    ready?.resolve();
  };

  const applyDetail = (detail: SessionDetail) => {
    const primaryId = detail.active_turn?.id ?? detail.queued_turns?.[0]?.id;
    const built = timelineFromDetail(detail, now(), submissionMaxSteps(primaryId));
    activeTurn = built.active ?? null;
    queuedTurns.clear();
    for (const turn of built.queued) queuedTurns.set(turn.id, turn);
    finishedTurns.clear();
    erroredTurnId = null;
    cancelTracker.clear();
    commit(built.state);
  };

  const handleSnapshot = (detail: SessionDetail, revision: DetailRevision) => {
    sessionId = detail.id;
    applyDetail(detail);
    if (waiter && waiter.sessionId === detail.id && waiter.turnId !== '') {
      if (!activeTurn || activeTurn.id !== waiter.turnId) settleWaiter();
    }
    deps.onSnapshotDetail?.(detail, revision);
    const ready = snapshotWaiter;
    snapshotWaiter = null;
    ready?.resolve();
  };

  const handleTurn = (turn: TurnView, messages?: StoredMessage[]) => {
    let next = timeline;
    if (messages && messages.length > 0) next = appendTurnInputs(next, messages);
    if (turn.state === 'queued') {
      queuedTurns.set(turn.id, turn);
      commit(deriveRunStatus(next));
      return;
    }
    if (turn.state === 'running') {
      queuedTurns.delete(turn.id);
      if (activeTurn?.id !== turn.id) erroredTurnId = null;
      activeTurn = turn;
      commit(deriveRunStatus(next));
      return;
    }
    if (!isTerminal(turn.state)) {
      commit(next);
      return;
    }
    queuedTurns.delete(turn.id);
    const wasActive = activeTurn?.id === turn.id;
    if (wasActive) activeTurn = null;
    if ((turn.state === 'failed' || turn.state === 'interrupted') && turn.error) {
      if (cancelTracker.swallow(turn.error, turn.id)) {
        erroredTurnId = turn.id;
      } else if (erroredTurnId !== turn.id) {
        next = appendErrorMessage(next, turn.error);
      }
    }
    if (wasActive) next = finalizeStream(next, now());
    cancelTracker.completeTurn(turn.id);
    commit(deriveRunStatus(next));
    if (waiter && waiter.sessionId === sessionId) {
      if (waiter.turnId === turn.id) settleWaiter();
      else if (waiter.turnId === '') finishedTurns.add(turn.id);
    }
  };

  const handleAgent = (event: SessionEvent & { type: 'agent' }) => {
    const turnId = event.turn?.id;
    const defaultMaxSteps = submissionMaxSteps(turnId);
    if (event.event.type === 'error') {
      const activeId = turnId ?? activeTurn?.id ?? null;
      erroredTurnId = activeId;
      const text = failureText(event.event.error);
      if (cancelTracker.swallow(text, activeId)) {
        commit(finalizeStream(timeline, now()));
        return;
      }
    }
    const result = reduceAgentEvent(timeline, event.event, { now: now(), defaultMaxSteps });
    commit(result.state);
    if (result.contextWindowUpdate) {
      const update = result.contextWindowUpdate;
      if (sessionId) deps.onContextWindow?.(sessionId, update);
      if (waiter && waiter.sessionId === sessionId) waiter.ctx.onContextWindow(update);
    }
  };

  const handleRecords = (event: SessionEvent & { type: 'records' }) => {
    let next = timeline;
    if (event.messages && event.messages.length > 0) {
      next = applyRecordMessages(next, event.messages, now());
    }
    if (event.compaction) {
      next = reduceAgentEvent(
        next,
        { type: 'compaction_end', compaction: event.compaction },
        { now: now(), defaultMaxSteps: submissionMaxSteps() },
      ).state;
    }
    commit(next);
  };

  const handleEvent = (event: SessionEvent, revision: DetailRevision) => {
    switch (event.type) {
      case 'snapshot':
        handleSnapshot(event.session, revision);
        break;
      case 'turn':
        handleTurn(event.turn, event.messages);
        break;
      case 'agent':
        handleAgent(event);
        break;
      case 'records':
        handleRecords(event);
        break;
      default:
        break;
    }
  };

  const openStream = (id: string): Promise<void> => {
    if (subscription?.sessionId === id) {
      return snapshotWaiter?.promise ?? Promise.resolve();
    }
    closeStream();
    sessionId = id;
    const revision = deps.captureDetailRevision?.(id) ?? INITIAL_DETAIL_REVISION;
    const entry: Subscription = { sessionId: id, revision, close: () => undefined };
    subscription = entry;
    let resolveReady: () => void = () => undefined;
    const promise = new Promise<void>((resolve) => {
      resolveReady = resolve;
    });
    snapshotWaiter = { promise, resolve: resolveReady };
    const unsubscribe = deps.subscribeSession(
      id,
      (event) => {
        if (subscription !== entry) return;
        handleEvent(event, entry.revision);
      },
      () => undefined,
    );
    entry.close = unsubscribe;
    return promise;
  };

  const startTurn = async (
    ctx: SendChatContext,
    start: (sessionId: string) => Promise<TurnView>,
    onBeforeStart?: () => void,
  ): Promise<void> => {
    if (activeWork() || waiter) return;
    let resolveDone: () => void = () => undefined;
    const done = new Promise<void>((resolve) => {
      resolveDone = resolve;
    });
    const submission: Submission = {
      sessionId: ctx.sessionId,
      turnId: '',
      ctx,
      posted: false,
      cancelAfterPost: false,
      done,
      resolve: resolveDone,
    };
    waiter = submission;
    cancelTracker.clear();
    erroredTurnId = null;
    try {
      const target =
        submission.sessionId ??
        (await Promise.race([ctx.ensureSession(), done.then(() => null)]));
      if (!target || waiter !== submission) return;
      submission.sessionId = target;
      const opened = openStream(target);
      const ready = await Promise.race([opened.then(() => true), done.then(() => false)]);
      if (!ready || waiter !== submission) return;
      if (activeWork()) {
        settleWaiter();
        return;
      }
      onBeforeStart?.();
      submission.posted = true;
      const [turn] = await Promise.race([
        start(target).then((accepted) => [accepted] as const),
        done.then(() => [null] as const),
      ]);
      if (!turn || waiter !== submission) return;
      submission.turnId = turn.id;
      cancelTracker.bindTurn(target, turn.id);
      if (finishedTurns.delete(turn.id) || isTerminal(turn.state)) {
        cancelTracker.completeTurn(turn.id);
        settleWaiter();
        return;
      }
      if (submission.cancelAfterPost) {
        submission.cancelAfterPost = false;
        void cancelTracker.cancel(target);
      }
      await done;
    } catch (err) {
      if (waiter !== submission) return;
      const text = errorMessage(err);
      if (cancelTracker.swallow(text, submission.turnId || null)) {
        cancelTracker.completeTurn(submission.turnId || null);
        settleWaiter();
        return;
      }
      reportError(text);
      settleWaiter();
    }
  };

  const compact = async (instructions: string | undefined, ctx: SendChatContext): Promise<void> => {
    if (activeWork() || waiter) return;
    if (!ctx.sessionId) {
      reportError(NOTHING_TO_COMPACT);
      return;
    }
    await startTurn(ctx, (target) => deps.startCompact(target, instructions));
  };

  const send = async (text: string, ctx: SendChatContext): Promise<void> => {
    const compactCommand = text.match(COMPACT_COMMAND);
    if (compactCommand) {
      if (!ctx.sessionId) {
        reportError(NOTHING_TO_COMPACT);
        return;
      }
      await compact(compactCommand[1]?.trim() || undefined, ctx);
      return;
    }
    if (activeWork() || waiter) return;
    await startTurn(
      ctx,
      (target) => deps.startChat(target, text),
      () => ctx.onBeforeSend?.(),
    );
  };

  const loadSession = (detail: SessionDetail) => {
    if (waiter && waiter.sessionId !== detail.id) settleWaiter();
    cancelTracker.clear();
    sessionId = detail.id;
    applyDetail(detail);
    void openStream(detail.id);
  };

  const syncSession = (detail: SessionDetail) => {
    if (activeWork() || waiter || detail.id !== sessionId) return;
    applyDetail(detail);
  };

  const reset = () => {
    closeStream();
    sessionId = null;
    activeTurn = null;
    queuedTurns.clear();
    finishedTurns.clear();
    erroredTurnId = null;
    cancelTracker.clear();
    settleWaiter();
    commit(createInitialTimelineState());
  };

  const dispose = () => {
    closeStream();
    sessionId = null;
    cancelTracker.clear();
    if (waiter) {
      const current = waiter;
      waiter = null;
      current.resolve();
    }
  };

  return { send, compact, cancel: cancelTracker.cancel, loadSession, syncSession, reset, dispose };
}
