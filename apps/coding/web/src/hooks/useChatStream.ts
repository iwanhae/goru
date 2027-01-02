import { useCallback, useEffect, useRef, useState } from 'react';
import { cancelSession, startChat, startCompact, subscribeSession } from '../api/client';
import { INITIAL_DETAIL_REVISION, type DetailRevision } from '../state/detailFreshness';
import { createInitialTimelineState } from '../state/timeline';
import { createStreamController } from '../state/streamController';
import type { ContextWindowUpdate, SessionDetail, TimelineState } from '../state/types';

interface UseChatStreamOptions {
  captureDetailRevision?: (sessionId: string | null) => DetailRevision;
  onSnapshotDetail?: (detail: SessionDetail, revision: DetailRevision) => void;
  onContextWindow?: (sessionId: string, update: ContextWindowUpdate) => void;
}

export function useChatStream(options: UseChatStreamOptions = {}) {
  const optionsRef = useRef(options);
  optionsRef.current = options;
  const [timeline, setTimeline] = useState<TimelineState>(createInitialTimelineState);

  const commit = useCallback((next: TimelineState) => setTimeline(next), []);
  const [controller] = useState(() =>
    createStreamController({
      startChat,
      startCompact,
      cancelSession,
      subscribeSession,
      commit,
      captureDetailRevision: (sessionId) =>
        optionsRef.current.captureDetailRevision?.(sessionId) ?? INITIAL_DETAIL_REVISION,
      onSnapshotDetail: (detail, revision) =>
        optionsRef.current.onSnapshotDetail?.(detail, revision),
      onContextWindow: (sessionId, update) =>
        optionsRef.current.onContextWindow?.(sessionId, update),
    }),
  );

  useEffect(() => () => controller.dispose(), [controller]);

  const { loadSession, syncSession, reset, send, cancel } = controller;
  const running = timeline.status === 'running';

  return {
    items: timeline.items,
    runStatus: timeline.runStatus,
    contextTokens: timeline.contextTokens,
    status: timeline.status,
    running,
    streaming: running,
    queuedInputs: timeline.queuedInputs,
    loadSession,
    syncSession,
    reset,
    send,
    cancel,
  };
}
