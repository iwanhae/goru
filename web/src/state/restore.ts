import { projectRecords } from './recordProjection.ts';
import { createInitialTimelineState } from './timelineItems.ts';
import type { Record as SessionRecord, TimelineState } from './types.ts';

export function createTimelineFromRecords(
  records: SessionRecord[],
  now: number = Date.now(),
  running = false,
): TimelineState {
  return projectRecords(createInitialTimelineState(), records, {
    now,
    finalizeTools: true,
    running,
  });
}
