import { appendErrorMessage, createTimelineFromSession, setRunStatus } from './timeline.ts';
import { runStatusFromTurn } from './recordProjection.ts';
import type { SessionDetail, TimelineState, TurnView } from './types.ts';

export interface DetailTimeline {
  state: TimelineState;
  active: TurnView | undefined;
  queued: TurnView[];
  running: boolean;
}

export function timelineFromDetail(
  detail: SessionDetail,
  now: number,
  maxSteps: number,
): DetailTimeline {
  const active = detail.active_turn;
  const queued = detail.queued_turns ?? [];
  const running = Boolean(active) || queued.length > 0;
  let state = createTimelineFromSession(
    detail.messages || [],
    detail.compactions || [],
    now,
    running,
  );
  state = setRunStatus(state, runStatusFromTurn(active ?? queued[0], now, maxSteps));
  const last = detail.last_turn;
  if (last && (last.state === 'failed' || last.state === 'interrupted') && last.error) {
    state = appendErrorMessage(state, last.error);
  }
  return { state, active, queued, running };
}
