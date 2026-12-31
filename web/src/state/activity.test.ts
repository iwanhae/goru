import test from 'node:test';
import assert from 'node:assert/strict';
import {
  ACTIVE_POLL_MS,
  IDLE_POLL_MS,
  hasPendingActivity,
  pollDelayMs,
  sessionSummaryKey,
  shouldSyncSessionDetail,
} from './activity.ts';
import type { SessionSummary } from './types.ts';

const summary = (
  id: string,
  overrides: Partial<SessionSummary> = {},
): SessionSummary => ({
  id,
  title: id,
  shell: 'auto',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...overrides,
});

test('pollDelayMs polls quickly while any session is queued or running and backs off when everything is idle', () => {
  assert.equal(hasPendingActivity([]), false);
  assert.equal(pollDelayMs([]), IDLE_POLL_MS);
  assert.equal(pollDelayMs([summary('a'), summary('b', { status: 'idle' })]), IDLE_POLL_MS);
  assert.equal(pollDelayMs([summary('a'), summary('child', { parent_id: 'a', status: 'queued' })]), ACTIVE_POLL_MS);
  assert.equal(pollDelayMs([summary('a', { status: 'running' })]), ACTIVE_POLL_MS);
});

test('shouldSyncSessionDetail triggers on active summary changes but never while locally streaming or for another session', () => {
  const active = summary('a', { status: 'running', updated_at: '2026-01-01T00:00:05Z' });
  const key = sessionSummaryKey(active);
  assert.equal(key, sessionSummaryKey({ ...active, status: 'running' }));
  assert.notEqual(key, sessionSummaryKey({ ...active, status: 'idle' }));
  assert.notEqual(key, sessionSummaryKey({ ...active, updated_at: '2026-01-01T00:00:06Z' }));

  assert.equal(
    shouldSyncSessionDetail({ activeId: 'a', syncedKey: '', summary: active, streaming: false }),
    true,
  );
  assert.equal(
    shouldSyncSessionDetail({ activeId: 'a', syncedKey: key, summary: active, streaming: false }),
    false,
  );
  assert.equal(
    shouldSyncSessionDetail({
      activeId: 'a',
      syncedKey: key,
      summary: { ...active, status: 'idle' },
      streaming: false,
    }),
    true,
  );
  assert.equal(
    shouldSyncSessionDetail({ activeId: 'a', syncedKey: '', summary: active, streaming: true }),
    false,
    'a local stream owns the timeline',
  );
  assert.equal(
    shouldSyncSessionDetail({ activeId: 'b', syncedKey: '', summary: active, streaming: false }),
    false,
  );
  assert.equal(
    shouldSyncSessionDetail({ activeId: null, syncedKey: '', summary: active, streaming: false }),
    false,
  );
  assert.equal(
    shouldSyncSessionDetail({ activeId: 'a', syncedKey: '', summary: undefined, streaming: false }),
    false,
  );
});
