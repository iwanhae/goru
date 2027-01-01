import {
  createInitialTimelineState,
  projectPersistedMessages,
} from './messageProjection.ts';
import type { CompactionEntry, StoredMessage, TimelineItem } from './types.ts';

interface RestoredTimeline {
  items: TimelineItem[];
  nextSeq: number;
  contextTokens: number;
}

export function restoreTimeline(
  messages: StoredMessage[],
  compactions: CompactionEntry[] = [],
  now: number = Date.now(),
  running = false,
): RestoredTimeline {
  const state = projectPersistedMessages(createInitialTimelineState(), messages, {
    now,
    compactions,
    finalizeTools: true,
    running,
  });
  return {
    items: state.items,
    nextSeq: state.nextSeq,
    contextTokens: state.contextTokens,
  };
}
