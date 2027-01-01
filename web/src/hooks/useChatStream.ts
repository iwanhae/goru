import { useCallback, useEffect, useRef, useState } from 'react';
import { cancelSession, startChat, startCompact, subscribeSession } from '../api/client';
import { createInitialTimelineState } from '../state/timeline';
import { createStreamController } from '../state/streamController';
import type { SessionDetail, TimelineState } from '../state/types';

interface UseChatStreamOptions {
  onSnapshotDetail?: (detail: SessionDetail) => void;
}

export function useChatStream(options: UseChatStreamOptions = {}) {
  const optionsRef = useRef(options);
  optionsRef.current = options;
  const [timeline, setTimeline] = useState<TimelineState>(createInitialTimelineState);
  const [streaming, setStreamingState] = useState(false);

  const commit = useCallback((next: TimelineState) => setTimeline(next), []);
  const setStreaming = useCallback((next: boolean) => setStreamingState(next), []);
  const [controller] = useState(() =>
    createStreamController({
      startChat,
      startCompact,
      cancelSession,
      subscribeSession,
      commit,
      setStreaming,
      onSnapshotDetail: (detail) => optionsRef.current.onSnapshotDetail?.(detail),
    }),
  );

  useEffect(() => () => controller.dispose(), [controller]);

  const { loadSession, syncSession, reset, send, cancel } = controller;

  return {
    items: timeline.items,
    runStatus: timeline.runStatus,
    contextTokens: timeline.contextTokens,
    streaming,
    loadSession,
    syncSession,
    reset,
    send,
    cancel,
  };
}
