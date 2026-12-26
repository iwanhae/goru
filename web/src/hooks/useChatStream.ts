import { useCallback, useEffect, useRef, useState } from 'react';
import { cancelSession, compactSession, streamChat } from '../api/client';
import { errorMessage } from '../state/errors';
import {
  appendCompactionEntry,
  appendErrorMessage,
  appendUserMessage,
  createInitialTimelineState,
  createTimelineFromSession,
  failRun,
  finalizeStream,
  reduceAgentEvent,
  setRunStatus,
} from '../state/timeline';
import type { ContextWindowUpdate, SessionDetail, TimelineState } from '../state/types';

export interface SendChatContext {
  sessionId: string | null;
  maxSteps: number;
  ensureSession: () => Promise<string>;
  onBeforeSend?: () => void;
  onContextWindow: (update: ContextWindowUpdate) => void;
  onComplete: () => Promise<void>;
}

interface ActiveStream {
  controller: AbortController;
  cancelRequested: boolean;
  abortOnCancel: boolean;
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

  const compact = useCallback(
    async (
      sessionId: string | null,
      instructions: string | undefined,
      onComplete: () => Promise<void>,
    ) => {
      if (!sessionId || streamingRef.current) return;
      setStreaming(true);
      update((prev) =>
        setRunStatus(prev, {
          step: 1,
          maxSteps: 0,
          phase: 'compact',
          startedAt: Date.now(),
        }),
      );
      const stream: ActiveStream = {
        controller: new AbortController(),
        cancelRequested: false,
        abortOnCancel: true,
      };
      activeStreamRef.current = stream;
      try {
        const entry = await compactSession(sessionId, instructions, stream.controller.signal);
        update((prev) => ({ ...appendCompactionEntry(prev, entry), contextTokens: 0 }));
      } catch (err) {
        update((prev) => failRun(prev, stream.cancelRequested, errorMessage(err), Date.now()));
      } finally {
        activeStreamRef.current = null;
        update((prev) => setRunStatus(finalizeStream(prev, Date.now()), null));
        setStreaming(false);
        await onComplete();
      }
    },
    [setStreaming, update],
  );

  const send = useCallback(
    async (text: string, ctx: SendChatContext) => {
      const compactCommand = text.match(COMPACT_COMMAND);
      if (compactCommand) {
        if (!ctx.sessionId) {
          update((prev) => appendErrorMessage(prev, 'Nothing to compact yet: send a message first.'));
          return;
        }
        await compact(ctx.sessionId, compactCommand[1]?.trim() || undefined, ctx.onComplete);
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
        update((prev) => appendErrorMessage(prev, errorMessage(err)));
        setStreaming(false);
        return;
      }

      ctx.onBeforeSend?.();
      update((prev) => appendUserMessage(prev, text, ctx.maxSteps, Date.now()));

      const stream: ActiveStream = {
        controller: new AbortController(),
        cancelRequested: false,
        abortOnCancel: false,
      };
      activeStreamRef.current = stream;
      try {
        await streamChat(
          sid,
          text,
          (ev) => {
            if (ev.type === 'error' && stream.cancelRequested) {
              update((prev) => finalizeStream(prev, Date.now()));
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
        update((prev) => failRun(prev, stream.cancelRequested, errorMessage(err), Date.now()));
      } finally {
        activeStreamRef.current = null;
        update((prev) => setRunStatus(finalizeStream(prev, Date.now()), null));
        setStreaming(false);
        await ctx.onComplete();
      }
    },
    [commit, compact, setStreaming, update],
  );

  const cancel = useCallback(
    async (sessionId: string | null) => {
      const stream = activeStreamRef.current;
      if (!sessionId || !stream) return;
      stream.cancelRequested = true;
      try {
        await cancelSession(sessionId);
        if (stream.abortOnCancel) stream.controller.abort();
      } catch {
        stream.cancelRequested = false;
      }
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
    compact,
    cancel,
  };
}
