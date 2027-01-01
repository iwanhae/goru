import {
  appendErrorMessage,
  createTimelineFromSession,
  setRunStatus,
} from './timeline.ts';
import { projectPersistedMessages } from './messageProjection.ts';
import type {
  RunStatus,
  SessionDetail,
  StoredMessage,
  TimelineState,
  TurnView,
} from './types.ts';

export function runStatusFromTurn(
  turn: TurnView | undefined,
  now: number = Date.now(),
  defaultMaxSteps: number = 0,
): RunStatus | null {
  if (!turn || (turn.state !== 'running' && turn.state !== 'queued')) return null;
  const startedAt = turn.started_at ? Date.parse(turn.started_at) : NaN;
  const inFlight = turn.in_flight?.tool;
  const phase: RunStatus['phase'] =
    turn.kind === 'compact' ? 'compact' : inFlight ? 'tool' : 'model';
  const status: RunStatus = {
    step: turn.step && turn.step > 0 ? turn.step : 1,
    maxSteps: turn.max_steps && turn.max_steps > 0 ? turn.max_steps : defaultMaxSteps,
    phase,
    startedAt: Number.isFinite(startedAt) ? startedAt : now,
  };
  return inFlight ? { ...status, toolName: inFlight } : status;
}

export function appendTurnInputs(
  state: TimelineState,
  messages: StoredMessage[],
): TimelineState {
  const inputs = messages.filter((msg) => Boolean(msg.subagent_result) || msg.role === 'user');
  if (inputs.length === 0) return state;
  return projectPersistedMessages(state, inputs, {
    finalizeTools: false,
    flushToolsOnNonTool: false,
  });
}

export function applyRecordMessages(
  state: TimelineState,
  messages: StoredMessage[],
  now: number = Date.now(),
): TimelineState {
  if (messages.length === 0) return state;
  return projectPersistedMessages(state, messages, {
    now,
    finalizeTools: false,
    reconcileRenderedReasoning: true,
  });
}

interface DetailTimeline {
  state: TimelineState;
  active: TurnView | undefined;
  queued: TurnView[];
}

export function timelineFromDetail(
  detail: SessionDetail,
  now: number,
  maxSteps: number = 0,
): DetailTimeline {
  const active = detail.active_turn;
  const queued = detail.queued_turns ?? [];
  let state = createTimelineFromSession(
    detail.messages || [],
    detail.compactions || [],
    now,
    Boolean(active) || queued.length > 0,
  );
  state = setRunStatus(state, runStatusFromTurn(active ?? queued[0], now, maxSteps));
  const last = detail.last_turn;
  if (last && (last.state === 'failed' || last.state === 'interrupted') && last.error) {
    state = appendErrorMessage(state, last.error);
  }
  return { state, active, queued };
}
