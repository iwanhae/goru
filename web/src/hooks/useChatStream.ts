import { useCallback, useEffect, useRef, useState } from 'react';
import { cancelSession, compactSession, streamChat } from '../api/client';
import { errorMessage } from '../state/errors';
import {
  appendUserMessage,
  applyManualCompaction,
  createInitialTimelineState,
  createTimelineFromSession,
  finalizeStream,
  reduceAgentEvent,
  runStatusFor,
  setRunStatus,
} from '../state/timeline';
import {
  createCancelRecord,
  requestCancel,
  settleCancel,
  settleFailedStream,
  type CancelRecord,
  type StreamKind,
  type StreamSettlement,
} from '../state/stream';
import type { ContextWindowUpdate, SessionDetail, TimelineState } from '../state/types';

interface SendChatContext {
  sessionId: string | null;
  maxSteps: number;
  ensureSession: () => Promise<string>;
  onBeforeSend?: () => void;
  onContextWindow: (update: ContextWindowUpdate) => void;
  onComplete: () => Promise<void>;
}

interface ActiveStream {
  controller: AbortController;
  kind: StreamKind;
  cancel: CancelRecord;
}

const COMPACT_COMMAND = /^\/compact(?:\s+([\s\S]*))?$/i;

export function useChatStream() {
  const [timeline, setTimeline] = useState<TimelineState>(createInitialTimelineState);

  const timelineRef = useRef(timeline);
  const streamingRef = useRef(false);
  const [streaming, setStreamingState] = useState(false);
  const activeStreamRef = useRef<ActiveStream | null>(null);

  const commit = useCallback((next: TimelineState) => {
    timelineRef.current = next;
    setTimeline(next);
  }, []);
  const update = useCallback(
    (fn: (prev: TimelineState) => TimelineState) => commit(fn(timelineRef.current)),
    [commit],
  );
  const setStreaming = useCallback((next: boolean) => {
    streamingRef.current = next;
    setStreamingState(next);
  }, []);

  useEffect(() => () => activeStreamRef.current?.controller.abort(), []);

  const loadSession = useCallback(
    (detail: SessionDetail) => {
      commit(createTimelineFromSession(detail.messages || [], detail.compactions || []));
    },
    [commit],
  );

  const reset = useCallback(() => {
    commit(createInitialTimelineState());
  }, [commit]);

  const reportError = useCallback(
    (error: string | undefined) =>
      update((prev) => reduceAgentEvent(prev, { type: 'error', error }).state),
    [update],
  );

  const finalize = useCallback(() => {
    const now = Date.now();
    update((prev) => setRunStatus(finalizeStream(prev, now), null));
  }, [update]);

  const settle = useCallback(
    (stream: ActiveStream, settled: StreamSettlement) => {
      stream.cancel = settled.cancel;
      commit(settled.state);
    },
    [commit],
  );

  const failStream = useCallback(
    (stream: ActiveStream, error: string | undefined) =>
      settle(stream, settleFailedStream(timelineRef.current, stream.cancel, error)),
    [settle],
  );

  const finishStream = useCallback(
    async (ctx: SendChatContext) => {
      activeStreamRef.current = null;
      finalize();
      setStreaming(false);
      await ctx.onComplete();
    },
    [finalize, setStreaming],
  );

  const compact = useCallback(
    async (instructions: string | undefined, ctx: SendChatContext) => {
      if (!ctx.sessionId || streamingRef.current) return;
      setStreaming(true);
      update((prev) => setRunStatus(prev, runStatusFor(null, 'compact', Date.now(), 0)));
      const stream: ActiveStream = {
        controller: new AbortController(),
        kind: 'compact',
        cancel: createCancelRecord(),
      };
      activeStreamRef.current = stream;
      try {
        const entry = await compactSession(ctx.sessionId, instructions, stream.controller.signal);
        update((prev) => applyManualCompaction(prev, entry));
      } catch (err) {
        failStream(stream, errorMessage(err));
      } finally {
        await finishStream(ctx);
      }
    },
    [failStream, finishStream, setStreaming, update],
  );

  const send = useCallback(
    async (text: string, ctx: SendChatContext) => {
      const compactCommand = text.match(COMPACT_COMMAND);
      if (compactCommand) {
        if (!ctx.sessionId) {
          reportError('Nothing to compact yet: send a message first.');
          return;
        }
        await compact(compactCommand[1]?.trim() || undefined, ctx);
        return;
      }

      if (streamingRef.current) return;
      setStreaming(true);

      let sid = ctx.sessionId;
      try {
        if (!sid) {
          sid = await ctx.ensureSession();
        }
      } catch (err) {
        reportError(errorMessage(err));
        setStreaming(false);
        return;
      }

      ctx.onBeforeSend?.();
      update((prev) => appendUserMessage(prev, text, ctx.maxSteps, Date.now()));

      const stream: ActiveStream = {
        controller: new AbortController(),
        kind: 'chat',
        cancel: createCancelRecord(),
      };
      activeStreamRef.current = stream;
      try {
        await streamChat(
          sid,
          text,
          (ev) => {
            if (ev.type === 'error') {
              failStream(stream, ev.error);
              return;
            }
            const result = reduceAgentEvent(timelineRef.current, ev, {
              now: Date.now(),
              defaultMaxSteps: ctx.maxSteps,
            });
            commit(result.state);
            if (result.contextWindowUpdate) {
              ctx.onContextWindow(result.contextWindowUpdate);
            }
          },
          stream.controller.signal,
        );
      } catch (err) {
        failStream(stream, errorMessage(err));
      } finally {
        await finishStream(ctx);
      }
    },
    [commit, compact, failStream, finishStream, reportError, setStreaming, update],
  );

  const cancel = useCallback(
    async (sessionId: string | null) => {
      const stream = activeStreamRef.current;
      if (!sessionId || !stream) return;
      stream.cancel = requestCancel(stream.cancel);
      const accepted = await cancelSession(sessionId).then(() => true, () => false);
      const settled = settleCancel(timelineRef.current, stream.kind, accepted, stream.cancel);
      settle(stream, settled);
      if (settled.abort) stream.controller.abort();
    },
    [settle],
  );

  return {
    items: timeline.items,
    runStatus: timeline.runStatus,
    contextTokens: timeline.contextTokens,
    streaming,
    loadSession,
    reset,
    send,
    cancel,
  };
}
