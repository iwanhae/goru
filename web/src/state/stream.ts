import { appendErrorMessage, failureText, finalizeStream, reduceAgentEvent } from './timeline.ts';
import type { TimelineState } from './types.ts';

export type StreamKind = 'chat' | 'compact';

export interface CancelRecord {
  status: 'none' | 'pending' | 'accepted';
  swallowedFailure: string | null;
}

export interface StreamSettlement {
  state: TimelineState;
  cancel: CancelRecord;
}

export interface CancelSettlement extends StreamSettlement {
  abort: boolean;
}

export function createCancelRecord(): CancelRecord {
  return { status: 'none', swallowedFailure: null };
}

export function requestCancel(cancel: CancelRecord): CancelRecord {
  return cancel.status === 'accepted' ? cancel : { ...cancel, status: 'pending' };
}

export function settleFailedStream(
  state: TimelineState,
  cancel: CancelRecord,
  error: string | undefined,
  now: number = Date.now(),
): StreamSettlement {
  if (cancel.status === 'none') {
    return { state: reduceAgentEvent(state, { type: 'error', error }, { now }).state, cancel };
  }
  const pending = cancel.status === 'pending';
  return {
    state: finalizeStream(state, now),
    cancel: pending ? { ...cancel, swallowedFailure: failureText(error) } : cancel,
  };
}

export function settleCancel(
  state: TimelineState,
  kind: StreamKind,
  accepted: boolean,
  cancel: CancelRecord,
): CancelSettlement {
  if (accepted) {
    return { state, cancel: { status: 'accepted', swallowedFailure: null }, abort: kind === 'compact' };
  }
  if (cancel.status !== 'pending') return { state, cancel, abort: false };
  const released = cancel.swallowedFailure;
  const releasedState = released === null ? state : appendErrorMessage(state, released);
  return { state: releasedState, cancel: createCancelRecord(), abort: false };
}
