import { useEffect, useRef } from 'react';
import { getSession } from '../api/client';
import { pollDelayMs, sessionSummaryKey, shouldSyncSessionDetail } from '../state/activity';
import type { DetailRevision } from '../state/detailFreshness';
import type { SessionDetail, SessionListRefresh, SessionSummary } from '../state/types';

interface SessionActivityOptions {
  sessions: SessionSummary[];
  activeId: string | null;
  activeDetail: SessionDetail | null;
  streaming: boolean;
  refreshSessions: (signal?: AbortSignal) => Promise<SessionListRefresh>;
  captureDetailRevision: (sessionId: string | null) => DetailRevision;
  onActiveDetail: (detail: SessionDetail, revision: DetailRevision) => void;
}

export function useSessionActivity(options: SessionActivityOptions): void {
  const latestRef = useRef(options);
  latestRef.current = options;
  const wakeRef = useRef<() => void>(() => undefined);

  useEffect(() => {
    let disposed = false;
    let timer: number | undefined;
    let controller: AbortController | null = null;

    const clearTimer = () => {
      if (timer === undefined) return;
      window.clearTimeout(timer);
      timer = undefined;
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
      controller?.abort();
      const current = new AbortController();
      controller = current;
      let sessions = latestRef.current.sessions;
      try {
        const refresh = await latestRef.current.refreshSessions(current.signal);
        if (disposed || current.signal.aborted || !refresh.ok) return;
        sessions = refresh.sessions;
        const latest = latestRef.current;
        const activeId = latest.activeId;
        if (!activeId) return;
        const summary = sessions.find((session) => session.id === activeId);
        const detail =
          latest.activeDetail && latest.activeDetail.id === activeId
            ? latest.activeDetail
            : null;
        const syncedKey = sessionSummaryKey(detail ?? undefined);
        if (
          !shouldSyncSessionDetail({
            activeId,
            syncedKey,
            summary,
            streaming: latest.streaming,
          })
        ) {
          return;
        }
        const revision = latestRef.current.captureDetailRevision(activeId);
        const detailResponse = await getSession(activeId, current.signal);
        if (disposed || current.signal.aborted) return;
        const after = latestRef.current;
        if (after.activeId !== activeId || after.streaming) return;
        after.onActiveDetail(detailResponse, revision);
      } catch {
        return;
      } finally {
        if (controller === current) controller = null;
        if (!disposed && !current.signal.aborted) schedule(pollDelayMs(sessions));
      }
    };

    const handleVisibility = () => {
      if (document.visibilityState === 'visible') {
        clearTimer();
        void run();
        return;
      }
      clearTimer();
      controller?.abort();
      controller = null;
    };

    const handleFocus = () => {
      if (document.visibilityState !== 'visible') return;
      clearTimer();
      void run();
    };

    wakeRef.current = () => schedule(pollDelayMs(latestRef.current.sessions));

    document.addEventListener('visibilitychange', handleVisibility);
    window.addEventListener('focus', handleFocus);
    schedule(pollDelayMs(latestRef.current.sessions));

    return () => {
      disposed = true;
      clearTimer();
      controller?.abort();
      controller = null;
      wakeRef.current = () => undefined;
      document.removeEventListener('visibilitychange', handleVisibility);
      window.removeEventListener('focus', handleFocus);
    };
  }, []);

  useEffect(() => {
    wakeRef.current();
  }, [options.sessions, options.activeId]);
}
