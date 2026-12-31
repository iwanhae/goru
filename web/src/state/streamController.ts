import { errorMessage } from './errors.ts';
import {
  appendUserMessage,
  applyManualCompaction,
  createInitialTimelineState,
  createTimelineFromSession,
  finalizeStream,
  reduceAgentEvent,
  runStatusFor,
  setRunStatus,
} from './timeline.ts';
import {
  createCancelRecord,
  requestCancel,
  settleCancel,
  settleFailedStream,
  type CancelRecord,
  type StreamKind,
  type StreamSettlement,
} from './stream.ts';
import type {
  AgentEvent,
  CompactionEntry,
  ContextWindowUpdate,
  SessionDetail,
  TimelineState,
} from './types.ts';

export interface SendChatContext {
  sessionId: string | null;
  maxSteps: number;
  ensureSession: () => Promise<string>;
  onBeforeSend?: () => void;
  onContextWindow: (update: ContextWindowUpdate) => void;
  onComplete: () => Promise<void>;
}

export interface StreamControllerDeps {
  streamChat(
    sessionId: string,
    message: string,
    onEvent: (event: AgentEvent) => void,
    signal?: AbortSignal,
  ): Promise<void>;
  compactSession(sessionId: string, instructions?: string, signal?: AbortSignal): Promise<CompactionEntry>;
  cancelSession(sessionId: string): Promise<boolean>;
  commit(state: TimelineState): void;
  setStreaming(streaming: boolean): void;
  now?(): number;
}

export interface StreamController {
  send(text: string, ctx: SendChatContext): Promise<void>;
  compact(instructions: string | undefined, ctx: SendChatContext): Promise<void>;
  cancel(sessionId: string | null): Promise<void>;
  loadSession(detail: SessionDetail): void;
  syncSession(detail: SessionDetail): void;
  reset(): void;
  dispose(): void;
}

interface ActiveStream {
  token: number;
  controller: AbortController;
  kind: StreamKind;
  cancel: CancelRecord;
  pendingCancels: number;
  terminal: boolean;
}

const COMPACT_COMMAND = /^\/compact(?:\s+([\s\S]*))?$/i;
const NOTHING_TO_COMPACT = 'Nothing to compact yet: send a message first.';

export function createStreamController(deps: StreamControllerDeps): StreamController {
  let timeline = createInitialTimelineState();
  let streaming = false;
  let active: ActiveStream | null = null;
  let runToken = 0;
  let loadedSessionId: string | null = null;

  const commit = (next: TimelineState) => {
    if (next === timeline) return;
    timeline = next;
    deps.commit(next);
  };
  const update = (reduce: (prev: TimelineState) => TimelineState) => commit(reduce(timeline));
  const setStreaming = (next: boolean) => {
    streaming = next;
    deps.setStreaming(next);
  };
  const now = (): number => deps.now?.() ?? Date.now();

  const reportError = (error: string | undefined) =>
    update((prev) => reduceAgentEvent(prev, { type: 'error', error }).state);

  const finalize = () => update((prev) => setRunStatus(finalizeStream(prev, now()), null));

  const settle = (stream: ActiveStream, settled: StreamSettlement) => {
    stream.cancel = settled.cancel;
    commit(settled.state);
  };

  const failStream = (stream: ActiveStream, error: string | undefined) => {
    if (stream.terminal || stream.token !== runToken) return;
    stream.terminal = true;
    settle(stream, settleFailedStream(timeline, stream.cancel, error, now()));
  };

  const finishStream = async (stream: ActiveStream, ctx: SendChatContext) => {
    if (active === stream) active = null;
    if (stream.token === runToken) finalize();
    setStreaming(false);
    await ctx.onComplete();
  };

  const startRun = (kind: StreamKind): ActiveStream => {
    runToken += 1;
    const stream: ActiveStream = {
      token: runToken,
      controller: new AbortController(),
      kind,
      cancel: createCancelRecord(),
      pendingCancels: 0,
      terminal: false,
    };
    active = stream;
    return stream;
  };

  const onEvent = (stream: ActiveStream, ctx: SendChatContext, event: AgentEvent) => {
    if (stream.terminal || stream.token !== runToken) return;
    if (event.type === 'error') {
      failStream(stream, event.error);
      return;
    }
    const result = reduceAgentEvent(timeline, event, { now: now(), defaultMaxSteps: ctx.maxSteps });
    commit(result.state);
    if (event.type === 'done') stream.terminal = true;
    if (result.contextWindowUpdate) ctx.onContextWindow(result.contextWindowUpdate);
  };

  const compact = async (instructions: string | undefined, ctx: SendChatContext) => {
    if (!ctx.sessionId || streaming) return;
    setStreaming(true);
    update((prev) => setRunStatus(prev, runStatusFor(null, 'compact', now(), 0)));
    const stream = startRun('compact');
    try {
      const entry = await deps.compactSession(ctx.sessionId, instructions, stream.controller.signal);
      if (stream.token === runToken) update((prev) => applyManualCompaction(prev, entry));
    } catch (err) {
      failStream(stream, errorMessage(err));
    } finally {
      await finishStream(stream, ctx);
    }
  };

  const send = async (text: string, ctx: SendChatContext) => {
    const compactCommand = text.match(COMPACT_COMMAND);
    if (compactCommand) {
      if (!ctx.sessionId) {
        reportError(NOTHING_TO_COMPACT);
        return;
      }
      await compact(compactCommand[1]?.trim() || undefined, ctx);
      return;
    }

    if (streaming) return;
    setStreaming(true);
    const stream = startRun('chat');

    let sid = ctx.sessionId;
    if (!sid) {
      try {
        sid = await ctx.ensureSession();
      } catch (err) {
        if (stream.token === runToken) reportError(errorMessage(err));
        if (active === stream) active = null;
        setStreaming(false);
        return;
      }
    }
    if (stream.token !== runToken || stream.cancel.status !== 'none') {
      await finishStream(stream, ctx);
      return;
    }

    loadedSessionId = sid;
    ctx.onBeforeSend?.();
    update((prev) => appendUserMessage(prev, text, ctx.maxSteps, now()));
    try {
      await deps.streamChat(
        sid,
        text,
        (event) => onEvent(stream, ctx, event),
        stream.controller.signal,
      );
    } catch (err) {
      failStream(stream, errorMessage(err));
    } finally {
      await finishStream(stream, ctx);
    }
  };

  const cancel = async (sessionId: string | null) => {
    const stream = active;
    if (!stream) return;
    stream.cancel = requestCancel(stream.cancel);
    stream.pendingCancels += 1;
    const token = runToken;
    let outcome: 'accepted' | 'not-cancelled' | 'failed';
    if (sessionId) {
      outcome = await deps.cancelSession(sessionId).then(
        (cancelled): 'accepted' | 'not-cancelled' => (cancelled ? 'accepted' : 'not-cancelled'),
        (): 'failed' => 'failed',
      );
    } else {
      outcome = 'accepted';
    }
    stream.pendingCancels -= 1;
    if (outcome === 'not-cancelled') {
      if (stream.cancel.status !== 'accepted') stream.controller.abort();
      return;
    }
    if (outcome === 'failed' && stream.cancel.status === 'pending' && stream.pendingCancels > 0) {
      return;
    }
    const answer = { accepted: outcome === 'accepted', sameRun: token === runToken };
    const settled = settleCancel(timeline, stream.kind, answer, stream.cancel);
    settle(stream, settled);
    if (settled.abort) stream.controller.abort();
  };

  const loadSession = (detail: SessionDetail) => {
    runToken += 1;
    loadedSessionId = detail.id;
    commit(createTimelineFromSession(detail.messages || [], detail.compactions || []));
  };

  const syncSession = (detail: SessionDetail) => {
    if (streaming || detail.id !== loadedSessionId) return;
    runToken += 1;
    commit(createTimelineFromSession(detail.messages || [], detail.compactions || []));
  };

  const reset = () => {
    runToken += 1;
    loadedSessionId = null;
    commit(createInitialTimelineState());
  };

  const dispose = () => {
    const stream = active;
    active = null;
    runToken += 1;
    loadedSessionId = null;
    stream?.controller.abort();
  };

  return { send, compact, cancel, loadSession, syncSession, reset, dispose };
}
