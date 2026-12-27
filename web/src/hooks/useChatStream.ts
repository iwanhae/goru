import { useCallback, useEffect, useRef, useState } from 'react';
import { cancelSession, compactSession, streamChat } from '../api/client';
import { errorMessage } from '../state/errors';
import {
  appendCompactionEntry,
  appendUserMessage,
  createInitialTimelineState,
  createTimelineFromSession,
  finalizeStream,
  reduceAgentEvent,
  runStatusFor,
  setRunStatus,
  settleCancel,
  settleFailedStream,
  type StreamKind,
} from '../state/timeline';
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
  cancelRequested: boolean;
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

  const failStream = useCallback(
    (stream: ActiveStream, error: string | undefined) =>
      update((prev) => settleFailedStream(prev, stream.cancelRequested, error)),
    [update],
  );

  const compact = useCallback(
    async (instructions: string | undefined, ctx: SendChatContext) => {
      if (!ctx.sessionId || streamingRef.current) return;
      setStreaming(true);
      update((prev) => setRunStatus(prev, runStatusFor(null, 'compact', Date.now(), 0)));
      const stream: ActiveStream = {
        controller: new AbortController(),
        kind: 'compact',
        cancelRequested: false,
      };
      activeStreamRef.current = stream;
      try {
        const entry = await compactSession(ctx.sessionId, instructions, stream.controller.signal);
        update((prev) => ({ ...appendCompactionEntry(prev, entry), contextTokens: 0 }));
      } catch (err) {
        failStream(stream, errorMessage(err));
      } finally {
        activeStreamRef.current = null;
        finalize();
        setStreaming(false);
        await ctx.onComplete();
      }
    },
    [failStream, finalize, setStreaming, update],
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
        cancelRequested: false,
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
        activeStreamRef.current = null;
        finalize();
        setStreaming(false);
        await ctx.onComplete();
      }
    },
    [commit, compact, failStream, finalize, reportError, setStreaming, update],
  );

  const cancel = useCallback(
    async (sessionId: string | null) => {
      const stream = activeStreamRef.current;
      if (!sessionId || !stream) return;
      stream.cancelRequested = true;
      const accepted = await cancelSession(sessionId).then(() => true, () => false);
      const settled = settleCancel(stream.kind, accepted);
      stream.cancelRequested = settled.cancelRequested;
      if (settled.abort) stream.controller.abort();
    },
    [],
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
