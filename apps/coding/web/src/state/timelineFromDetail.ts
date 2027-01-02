import { createTimelineFromRecords } from './restore.ts';
import { setRunStatus } from './timeline.ts';
import type {
  RunStatus,
  RunView,
  SessionDetail,
  TimelineState,
} from './types.ts';

export function runStatusFromRun(
  run: RunView | undefined,
  now: number = Date.now(),
  defaultMaxSteps: number = 0,
): RunStatus | null {
  if (!run) return null;
  const startedAt = run.started_at ? Date.parse(run.started_at) : NaN;
  const inFlight = run.in_flight?.tool;
  const phase: RunStatus['phase'] =
    run.phase === 'compacting' || run.kind === 'compact'
      ? 'compact'
      : run.phase === 'tool' || inFlight
        ? 'tool'
        : 'model';
  const status: RunStatus = {
    step: run.step && run.step > 0 ? run.step : 1,
    maxSteps: run.max_steps && run.max_steps > 0 ? run.max_steps : defaultMaxSteps,
    phase,
    startedAt: Number.isFinite(startedAt) ? startedAt : now,
  };
  return inFlight ? { ...status, toolName: inFlight } : status;
}

export function timelineFromDetail(
  detail: SessionDetail,
  now: number,
  maxSteps: number = 0,
): TimelineState {
  const status = detail.status ?? (detail.active_run ? 'running' : 'idle');
  let state = createTimelineFromRecords(detail.records ?? [], now, status === 'running');
  state = {
    ...state,
    status,
    queuedInputs: detail.queued_inputs ?? [],
  };
  return setRunStatus(state, runStatusFromRun(detail.active_run, now, maxSteps));
}
