import { useCallback, useRef, useState } from 'react';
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

export function useChatStream() {
  const [timeline, setTimeline] = useState<TimelineState>(createInitialTimelineState);
  const [streaming, setStreaming] = useState(false);

  const streamingRef = useRef(false);
  streamingRef.current = streaming;

  const loadSession = useCallback((detail: SessionDetail) => {
    setTimeline(createTimelineFromSession(detail.messages || [], detail.compactions || []));
  }, []);

  const reset = useCallback(() => {
    setTimeline(createInitialTimelineState());
  }, []);

  const appendError = useCallback((message: string) => {
    setTimeline((prev) => appendErrorMessage(prev, message));
  }, []);

  const compact = useCallback(
    async (
      sessionId: string | null,
      instructions: string | undefined,
      onComplete: () => Promise<void>,
    ) => {
      if (!sessionId || streamingRef.current) return;
      streamingRef.current = true;
      setStreaming(true);
      setTimeline((prev) =>
        setRunStatus(prev, {
          step: 1,
          maxSteps: 0,
          phase: 'compact',
          startedAt: Date.now(),
        }),
      );
      try {
        const entry = await compactSession(sessionId, instructions);
        setTimeline((prev) => appendCompactionEntry(prev, entry));
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setTimeline((prev) => appendErrorMessage(prev, message));
      } finally {
        setTimeline((prev) => setRunStatus(finalizeStream(prev, Date.now()), null));
        streamingRef.current = false;
        setStreaming(false);
        await onComplete();
      }
    },
    [],
  );

  const send = useCallback(
    async (text: string, ctx: SendChatContext) => {
      if (text === '/compact' || text.startsWith('/compact ')) {
        const instructions = text.slice('/compact'.length).trim();
        await compact(ctx.sessionId, instructions || undefined, ctx.onComplete);
        return;
      }

      if (streamingRef.current) return;
      streamingRef.current = true;
      setStreaming(true);

      let sid = ctx.sessionId;
      try {
        if (!sid) {
          sid = await ctx.ensureSession();
        }
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setTimeline((prev) => appendErrorMessage(prev, message));
        streamingRef.current = false;
        setStreaming(false);
        return;
      }

      ctx.onBeforeSend?.();
      setTimeline((prev) => appendUserMessage(prev, text, ctx.maxSteps, Date.now()));

      try {
        await streamChat(sid, text, (ev) => {
          const now = Date.now();
          setTimeline((prev) =>
            reduceAgentEvent(prev, ev, { now, defaultMaxSteps: ctx.maxSteps }).state,
          );
          if (
            ev.type === 'usage' &&
            typeof ev.context_window === 'number' &&
            ev.context_window > 0
          ) {
            ctx.onContextWindow({
              contextWindow: ev.context_window,
              isDefault: Boolean(ev.context_window_default),
            });
          }
        });
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setTimeline((prev) => appendErrorMessage(finalizeStream(prev, Date.now()), message));
      } finally {
        setTimeline((prev) => setRunStatus(finalizeStream(prev, Date.now()), null));
        streamingRef.current = false;
        setStreaming(false);
        await ctx.onComplete();
      }
    },
    [compact],
  );

  const cancel = useCallback(async (sessionId: string | null) => {
    if (!sessionId || !streamingRef.current) return;
    try {
      await cancelSession(sessionId);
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
