import test from 'node:test';
import assert from 'node:assert/strict';
import { refreshSessionList } from './sessionList.ts';
import { createRequestSequence } from './workspace.ts';
import type { SessionSummary } from './types.ts';

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

function deferred<T>() {
  let resolve: (value: T) => void = () => undefined;
  let reject: (reason: unknown) => void = () => undefined;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const summary = (id: string): SessionSummary => ({
  id,
  title: id,
  shell: 'auto',
  created_at: '',
  updated_at: '',
});

test('overlapping session list refreshes return the latest applied list for superseded responses', async () => {
  const sequence = createRequestSequence();
  let applied: SessionSummary[] = [];
  const context = {
    sequence,
    appliedSessions: () => applied,
    applySessions: (next: SessionSummary[]) => {
      applied = next;
    },
  };
  const first = deferred<SessionSummary[]>();
  const second = deferred<SessionSummary[]>();
  const firstRefresh = refreshSessionList(context, () => first.promise);
  const secondRefresh = refreshSessionList(context, () => second.promise);

  second.resolve([summary('new')]);
  assert.deepEqual(await secondRefresh, { ok: true, sessions: [summary('new')] });
  assert.deepEqual(applied, [summary('new')]);

  first.resolve([summary('old')]);
  assert.deepEqual(await firstRefresh, { ok: true, sessions: [summary('new')] });
  assert.deepEqual(applied, [summary('new')]);
});

test('a superseded session list failure does not replace the current result while current failures report', async () => {
  const sequence = createRequestSequence();
  let applied: SessionSummary[] = [summary('existing')];
  const context = {
    sequence,
    appliedSessions: () => applied,
    applySessions: (next: SessionSummary[]) => {
      applied = next;
    },
  };
  const stale = deferred<SessionSummary[]>();
  const current = deferred<SessionSummary[]>();
  const staleRefresh = refreshSessionList(context, () => stale.promise);
  const currentRefresh = refreshSessionList(context, () => current.promise);

  stale.reject(new Error('HTTP 500: stale failure'));
  await flush();
  assert.deepEqual(await staleRefresh, { ok: true, sessions: [summary('existing')] });
  assert.deepEqual(applied, [summary('existing')]);

  current.reject(new Error('HTTP 500: current failure'));
  assert.deepEqual(await currentRefresh, { ok: false, reason: 'HTTP 500: current failure' });
  assert.deepEqual(applied, [summary('existing')]);

  const next = deferred<SessionSummary[]>();
  const nextRefresh = refreshSessionList(context, () => next.promise);
  next.resolve([summary('fresh')]);
  assert.deepEqual(await nextRefresh, { ok: true, sessions: [summary('fresh')] });
  assert.deepEqual(applied, [summary('fresh')]);
});
