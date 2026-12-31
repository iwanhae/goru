import { errorMessage } from './errors.ts';
import { appendTurnInputs, applyRecordMessages, runStatusFromTurn } from './recordProjection.ts';
import {
  appendErrorMessage,
  createInitialTimelineState,
  finalizeStream,
  reduceAgentEvent,
  setRunStatus,
} from './timeline.ts';
import { timelineFromDetail } from './timelineFromDetail.ts';
import type { SessionDetail, SessionEvent, StoredMessage, TimelineState, TurnView } from './types.ts';
import type { SendChatContext, StreamController, StreamControllerDeps } from './streamTypes.ts';

export type { SendChatContext, StreamController, StreamControllerDeps } from './streamTypes.ts';

interface TurnWaiter {
  sessionId: string;
  turnId: string;
  ctx: SendChatContext;
  resolve: () => void;
}

const COMPACT_COMMAND = /^\/compact(?:\s+([\s\S]+))?$/i;
const NOTHING_TO_COMPACT = 'Nothing to compact yet: send a message first.';

function isTerminal(state: string): boolean {
  return state === 'completed' || state === 'failed' || state === 'canceled' || state === 'interrupted';
}

export function createStreamController(deps: StreamControllerDeps): StreamController {
  let timeline = createInitialTimelineState();
  let streaming = false;
  let loadedSessionId: string | null = null;
  let subscribedSessionId: string | null = null;
  let unsubscribe: (() => void) | null = null;
  let streamToken = 0;
  let readyPromise: Promise<void> | null = null;
  let readyResolve: (() => void) | null = null;
  let waiter: TurnWaiter | null = null;
  const turnStates = new Map<string, TurnView>();
  const queuedTurns = new Map<string, TurnView>();
  let activeTurnId: string | null = null;
  let agentErrorTurnId: string | null = null;
  let eventContext: SendChatContext | null = null;

  const now = (): number => deps.now?.() ?? Date.now();

  const commit = (next: TimelineState) => {
    if (next === timeline) return;
    timeline = next;
    deps.commit(next);
  };

  const update = (reduce: (prev: TimelineState) => TimelineState) => commit(reduce(timeline));

  const setStreaming = (next: boolean) => {
    if (streaming === next) return;
    streaming = next;
    deps.setStreaming(next);
  };

  const reportError = (error: string | undefined) => {
    update((prev) => appendErrorMessage(prev, error || 'Unknown error'));
  };

  const closeStream = () => {
    unsubscribe?.();
    unsubscribe = null;
    subscribedSessionId = null;
    readyPromise = null;
    readyResolve = null;
  };

  const finishWaiter = (turn?: TurnView) => {
    const current = waiter;
    if (!current) return;
    waiter = null;
    if (turn && current.turnId !== turn.id) {
      waiter = current;
      return;
    }
    void current.ctx.onComplete().catch(() => undefined);
    current.resolve();
  };

  const abandonWaiter = () => {
    if (waiter) finishWaiter();
  };

  const queuedPrimary = (): TurnView | undefined => queuedTurns.values().next().value;

  const deriveRunState = (state: TimelineState): TimelineState => {
    const active = activeTurnId ? turnStates.get(activeTurnId) : undefined;
    const primary = active ?? queuedPrimary();
    const hasWork = activeTurnId !== null || queuedTurns.size > 0;
    setStreaming(hasWork);
    return setRunStatus(
      state,
      hasWork && primary ? runStatusFromTurn(primary, now(), eventContext?.maxSteps ?? 0) : null,
    );
  };

  const applyDetail = (detail: SessionDetail, resetTurns: boolean): DetailTimelineResult => {
    const built = timelineFromDetail(detail, now(), eventContext?.maxSteps ?? 0);
    if (resetTurns) {
      turnStates.clear();
      queuedTurns.clear();
      for (const queued of built.queued) {
        queuedTurns.set(queued.id, queued);
        turnStates.set(queued.id, queued);
      }
      if (built.active) turnStates.set(built.active.id, built.active);
      activeTurnId = built.active?.id ?? null;
      agentErrorTurnId = null;
      commit(built.state);
      setStreaming(built.running);
    }
    eventContext?.onContextWindow({
      contextWindow: detail.context_window,
      isDefault: Boolean(detail.context_window_default),
    });
    return built;
  };

  const handleSnapshot = (detail: SessionDetail) => {
    loadedSessionId = detail.id;
    const built = applyDetail(detail, true);
    if (waiter && waiter.sessionId === detail.id && waiter.turnId !== '') {
      if (!built.active || built.active.id !== waiter.turnId) {
        finishWaiter();
      }
    }
    const resolve = readyResolve;
    readyResolve = null;
    readyPromise = null;
    resolve?.();
  };

  const handleTurn = (turn: TurnView, messages?: StoredMessage[]) => {
    turnStates.set(turn.id, turn);
    let next = timeline;
    if (messages && messages.length > 0) {
      next = appendTurnInputs(next, messages);
    }
    if (turn.state === 'queued') {
      queuedTurns.set(turn.id, turn);
      commit(deriveRunState(next));
      return;
    }
    if (turn.state === 'running') {
      queuedTurns.delete(turn.id);
      if (activeTurnId !== turn.id) {
        activeTurnId = turn.id;
        agentErrorTurnId = null;
      }
      commit(deriveRunState(next));
      return;
    }
    if (isTerminal(turn.state)) {
      queuedTurns.delete(turn.id);
      const wasActive = activeTurnId === turn.id;
      if ((turn.state === 'failed' || turn.state === 'interrupted') && turn.error && agentErrorTurnId !== turn.id) {
        next = appendErrorMessage(next, turn.error);
      }
      if (wasActive) {
        if (agentErrorTurnId === turn.id) agentErrorTurnId = null;
        activeTurnId = null;
        next = finalizeStream(next, now());
      }
      commit(deriveRunState(next));
      if (waiter && waiter.sessionId === loadedSessionId && waiter.turnId === turn.id) {
        finishWaiter(turn);
      }
      return;
    }
    commit(next);
  };

  const handleAgent = (event: SessionEvent & { type: 'agent' }) => {
    if (event.event.type === 'error') {
      agentErrorTurnId = event.turn?.id ?? activeTurnId;
    }
    const result = reduceAgentEvent(timeline, event.event, {
      now: now(),
      defaultMaxSteps: eventContext?.maxSteps ?? 0,
    });
    commit(result.state);
    if (result.contextWindowUpdate) {
      eventContext?.onContextWindow(result.contextWindowUpdate);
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
        { now: now(), defaultMaxSteps: eventContext?.maxSteps ?? 0 },
      ).state;
    }
    commit(next);
  };

  const handleEvent = (event: SessionEvent) => {
    switch (event.type) {
      case 'snapshot':
        handleSnapshot(event.session);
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

  const openStream = (sessionId: string): Promise<void> => {
    if (subscribedSessionId === sessionId && unsubscribe) {
      return readyPromise ?? Promise.resolve();
    }
    if (waiter && waiter.sessionId !== sessionId) finishWaiter();
    closeStream();
    loadedSessionId = sessionId;
    subscribedSessionId = sessionId;
    const token = ++streamToken;
    readyPromise = new Promise((resolve) => {
      readyResolve = resolve;
    });
    unsubscribe = deps.subscribeSession(
      sessionId,
      (event) => {
        if (token !== streamToken) return;
        handleEvent(event);
      },
      () => undefined,
    );
    return readyPromise;
  };

  const startTurn = async (
    ctx: SendChatContext,
    start: (sessionId: string) => Promise<TurnView>,
    onBeforeStart?: () => void,
  ): Promise<void> => {
    if (streaming || waiter) return;
    eventContext = ctx;
    try {
      const sessionId = ctx.sessionId ?? (await ctx.ensureSession());
      await openStream(sessionId);
      if (streaming || waiter) return;
      onBeforeStart?.();
      let resolvePromise: () => void = () => undefined;
      const promise = new Promise<void>((resolve) => {
        resolvePromise = resolve;
      });
      const currentWaiter: TurnWaiter = {
        sessionId,
        turnId: '',
        ctx,
        resolve: resolvePromise,
      };
      waiter = currentWaiter;
      const [turn] = await Promise.race([
        start(sessionId).then((accepted) => [accepted] as const),
        promise.then(() => [null] as const),
      ]);
      if (!turn || waiter !== currentWaiter) return;
      currentWaiter.turnId = turn.id;
      const seen = turnStates.get(turn.id);
      if (seen && isTerminal(seen.state)) {
        finishWaiter(seen);
        return;
      }
      await promise;
    } catch (err) {
      const pending: TurnWaiter | null = waiter;
      waiter = null;
      pending?.resolve();
      reportError(errorMessage(err));
    }
  };

  const compact = async (instructions: string | undefined, ctx: SendChatContext): Promise<void> => {
    if (streaming || waiter) return;
    if (!ctx.sessionId) {
      reportError(NOTHING_TO_COMPACT);
      return;
    }
    await startTurn(ctx, (sessionId) => deps.startCompact(sessionId, instructions));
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
    if (streaming || waiter) return;
    await startTurn(
      ctx,
      (sessionId) => deps.startChat(sessionId, text),
      () => ctx.onBeforeSend?.(),
    );
  };

  const cancel = async (sessionId: string | null): Promise<void> => {
    if (!sessionId) return;
    try {
      await deps.cancelSession(sessionId);
    } catch (err) {
      reportError(errorMessage(err));
    }
  };

  const loadSession = (detail: SessionDetail) => {
    if (waiter && waiter.sessionId !== detail.id) finishWaiter();
    loadedSessionId = detail.id;
    applyDetail(detail, true);
    void openStream(detail.id);
  };

  const syncSession = (detail: SessionDetail) => {
    if (streaming || detail.id !== loadedSessionId) return;
    applyDetail(detail, true);
  };

  const reset = () => {
    streamToken += 1;
    closeStream();
    loadedSessionId = null;
    turnStates.clear();
    queuedTurns.clear();
    activeTurnId = null;
    agentErrorTurnId = null;
    abandonWaiter();
    commit(createInitialTimelineState());
    setStreaming(false);
  };

  const dispose = () => {
    streamToken += 1;
    closeStream();
    loadedSessionId = null;
    if (waiter) {
      const pending = waiter;
      waiter = null;
      pending.resolve();
    }
  };

  return { send, compact, cancel, loadSession, syncSession, reset, dispose };
}

interface DetailTimelineResult {
  state: TimelineState;
  active: TurnView | undefined;
  queued: TurnView[];
  running: boolean;
}
