import { useEffect, useRef } from 'react';
import { getSession } from '../api/client';
import { pollDelayMs, sessionSummaryKey, shouldSyncSessionDetail } from '../state/activity';
import type { SessionDetail, SessionListRefresh, SessionSummary } from '../state/types';

interface SessionActivityOptions {
  sessions: SessionSummary[];
  activeId: string | null;
  streaming: boolean;
  refreshSessions: (signal?: AbortSignal) => Promise<SessionListRefresh>;
  onActiveDetail: (detail: SessionDetail) => void;
}

export function useSessionActivity(options: SessionActivityOptions): void {
  const { sessions, activeId } = options;
  const latestRef = useRef(options);
  latestRef.current = options;
  const syncedKeyRef = useRef('');
  const detailAbortRef = useRef<AbortController | null>(null);
  const detailSeqRef = useRef(0);
  const pokeRef = useRef<() => void>(() => undefined);

  useEffect(() => {
    let disposed = false;
    let timer: number | undefined;
    let cycle: AbortController | null = null;
    let generation = 0;

    const clearTimer = () => {
      if (timer === undefined) return;
      window.clearTimeout(timer);
      timer = undefined;
    };

    const stopRequests = () => {
      cycle?.abort();
      cycle = null;
      detailSeqRef.current += 1;
      detailAbortRef.current?.abort();
      detailAbortRef.current = null;
    };

    const schedule = (delay: number) => {
      clearTimer();
      if (disposed || document.visibilityState !== 'visible') return;
      timer = window.setTimeout(() => {
        timer = undefined;
        void run();
      }, delay);
    };

    const run = async () => {
      if (disposed || document.visibilityState !== 'visible') return;
      const runGeneration = generation + 1;
      generation = runGeneration;
      cycle?.abort();
      const controller = new AbortController();
      cycle = controller;
      let sessions = latestRef.current.sessions;
      try {
        const refresh = await latestRef.current.refreshSessions(controller.signal);
        if (disposed || controller.signal.aborted) return;
        if (cycle === controller) cycle = null;
        if (!refresh.ok) return;
        sessions = refresh.sessions;
        const latest = latestRef.current;
        const activeId = latest.activeId;
        if (!activeId) return;
        const summary = sessions.find((session) => session.id === activeId);
        const key = sessionSummaryKey(summary);
        const shouldSync = shouldSyncSessionDetail({
          activeId,
          syncedKey: syncedKeyRef.current,
          summary,
          streaming: latest.streaming,
        });
        if (!shouldSync) return;
        detailSeqRef.current += 1;
        const detailSeq = detailSeqRef.current;
        detailAbortRef.current?.abort();
        const detailController = new AbortController();
        detailAbortRef.current = detailController;
        try {
          const detail = await getSession(activeId, detailController.signal);
          if (disposed || detailController.signal.aborted || detailSeq !== detailSeqRef.current) {
            return;
          }
          const current = latestRef.current;
          if (current.activeId !== activeId || current.streaming) return;
          syncedKeyRef.current = key;
          current.onActiveDetail(detail);
        } catch {
          return;
        } finally {
          if (detailAbortRef.current === detailController) detailAbortRef.current = null;
        }
      } finally {
        if (!disposed && cycle === controller) cycle = null;
        if (!disposed && runGeneration === generation) {
          schedule(pollDelayMs(sessions));
        }
      }
    };

    const handleVisibility = () => {
      if (document.visibilityState === 'visible') {
        clearTimer();
        void run();
        return;
      }
      clearTimer();
      stopRequests();
    };

    const handleFocus = () => {
      if (document.visibilityState !== 'visible') return;
      clearTimer();
      void run();
    };

    pokeRef.current = () => {
      schedule(pollDelayMs(latestRef.current.sessions));
    };

    document.addEventListener('visibilitychange', handleVisibility);
    window.addEventListener('focus', handleFocus);
    schedule(pollDelayMs(latestRef.current.sessions));

    return () => {
      disposed = true;
      generation += 1;
      clearTimer();
      stopRequests();
      pokeRef.current = () => undefined;
      document.removeEventListener('visibilitychange', handleVisibility);
      window.removeEventListener('focus', handleFocus);
    };
  }, []);

  useEffect(() => {
    pokeRef.current();
  }, [sessions, activeId]);
}
