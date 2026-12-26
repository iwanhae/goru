import { useCallback, useEffect, useRef, useState } from 'react';
import { cancelSession, compactSession, streamChat } from '../api/client';
import {
  appendCompactionEntry,
  appendErrorMessage,
  appendUserMessage,
  createInitialTimelineState,
  createTimelineFromSession,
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

const COMPACT_COMMAND = /^\/compact(?:\s+([\s\S]*))?$/i;

export function useChatStream() {
  const [timeline, setTimeline] = useState<TimelineState>(createInitialTimelineState);

  const timelineRef = useRef(timeline);
  const streamingRef = useRef(false);
  const [streaming, setStreamingState] = useState(false);
  const abortRef = useRef<AbortController | null>(null);
  const cancelRequestedRef = useRef(false);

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

  useEffect(() => () => abortRef.current?.abort(), []);

  const loadSession = useCallback(
    (detail: SessionDetail) => {
      commit(createTimelineFromSession(detail.messages || [], detail.compactions || []));
    },
    [commit],
  );

  const reset = useCallback(() => {
    commit(createInitialTimelineState());
  }, [commit]);

  const appendError = useCallback(
    (message: string) => {
      update((prev) => appendErrorMessage(prev, message));
    },
    [update],
  );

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
      try {
        const entry = await compactSession(sessionId, instructions);
        update((prev) => ({ ...appendCompactionEntry(prev, entry), contextTokens: 0 }));
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        update((prev) => appendErrorMessage(prev, message));
      } finally {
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
        const message = err instanceof Error ? err.message : String(err);
        update((prev) => appendErrorMessage(prev, message));
        setStreaming(false);
        return;
      }

      ctx.onBeforeSend?.();
      update((prev) => appendUserMessage(prev, text, ctx.maxSteps, Date.now()));

      const controller = new AbortController();
      abortRef.current = controller;
      cancelRequestedRef.current = false;
      try {
        await streamChat(
          sid,
          text,
          (ev) => {
            if (ev.type === 'error' && cancelRequestedRef.current) {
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
          controller.signal,
        );
      } catch (err) {
        if (cancelRequestedRef.current) {
          update((prev) => finalizeStream(prev, Date.now()));
        } else {
          const message = err instanceof Error ? err.message : String(err);
          update((prev) => appendErrorMessage(finalizeStream(prev, Date.now()), message));
        }
      } finally {
        abortRef.current = null;
        cancelRequestedRef.current = false;
        update((prev) => setRunStatus(finalizeStream(prev, Date.now()), null));
        setStreaming(false);
        await ctx.onComplete();
      }
    },
    [commit, compact, setStreaming, update],
  );

  const cancel = useCallback(async (sessionId: string | null) => {
    if (!sessionId || !streamingRef.current) return;
    try {
      await cancelSession(sessionId);
      cancelRequestedRef.current = true;
    } catch {
      return;
    }
  }, []);

  return {
    items: timeline.items,
    runStatus: timeline.runStatus,
    contextTokens: timeline.contextTokens,
    streaming,
    loadSession,
    reset,
    appendError,
    send,
    compact,
    cancel,
  };
}
