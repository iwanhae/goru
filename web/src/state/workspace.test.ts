import test from 'node:test';
import assert from 'node:assert/strict';
import { DEFAULT_CONTEXT_WINDOW } from './timeline.ts';
import {
  MOBILE_BREAKPOINT_PX,
  createModelPickQueue,
  createRequestSequence,
  deriveContextWindow,
  isMobileViewport,
  isSameSessionModel,
  reportedWorkspaceAlert,
  toggleGlobalExpand,
  type ModelPick,
} from './workspace.ts';
import type { ModelOption, SessionDetail } from './types.ts';

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (reason: unknown) => void;
}

function deferred<T>(): Deferred<T> {
  let settle: (value: T) => void = () => undefined;
  let fail: (reason: unknown) => void = () => undefined;
  const promise = new Promise<T>((resolve, reject) => {
    settle = resolve;
    fail = reject;
  });
  return { promise, resolve: (value) => settle(value), reject: (reason) => fail(reason) };
}

test('request sequences hand out monotonic tickets and honor only the latest one', () => {
  const sequence = createRequestSequence();
  const first = sequence.next();
  const second = sequence.next();
  assert.ok(second > first);
  assert.equal(sequence.isCurrent(first), false);
  assert.equal(sequence.isCurrent(second), true);
  assert.equal(sequence.isCurrent(second + 1), false);
  assert.equal(sequence.isCurrent(0), false);

  const other = createRequestSequence();
  assert.equal(other.next(), first);
  assert.equal(other.isCurrent(first), true);
  assert.equal(other.isCurrent(second), false);
  assert.equal(sequence.isCurrent(first), false);
});

test('only the latest of two overlapping activations applies its response', async () => {
  const sequence = createRequestSequence();
  const stale = deferred<string>();
  const fresh = deferred<string>();
  const applied: string[] = [];
  const activate = async (response: Promise<string>) => {
    const ticket = sequence.next();
    const id = await response;
    if (sequence.isCurrent(ticket)) applied.push(id);
  };

  const opening = activate(stale.promise);
  const starting = activate(fresh.promise);
  stale.resolve('stale');
  await opening;
  assert.deepEqual(applied, []);

  fresh.resolve('fresh');
  await starting;
  assert.deepEqual(applied, ['fresh']);
});

test('a superseded activation swallows its failure while the latest one reports it', async () => {
  const sequence = createRequestSequence();
  const reported: string[] = [];
  const activate = async (response: Promise<string>) => {
    const ticket = sequence.next();
    try {
      await response;
    } catch (err) {
      if (sequence.isCurrent(ticket)) reported.push(String(err));
    }
  };

  const stale = deferred<string>();
  const fresh = deferred<string>();
  const opening = activate(stale.promise);
  const starting = activate(fresh.promise);
  stale.reject(new Error('stale failure'));
  await opening;
  assert.deepEqual(reported, []);

  fresh.reject(new Error('latest failure'));
  await starting;
  assert.deepEqual(reported, ['Error: latest failure']);
});

test('deriveContextWindow trusts a positive context_window and otherwise reports the default', () => {
  const detail: SessionDetail = {
    id: 'a',
    title: '',
    created_at: '',
    updated_at: '',
    messages: [],
    context_window: 64000,
    context_window_default: false,
  };
  const option: ModelOption = {
    id: 'fast',
    name: 'Fast',
    provider: 'p',
    model: 'm',
    context_window: 200000,
    context_window_default: true,
  };
  assert.deepEqual(deriveContextWindow(detail), { contextWindow: 64000, isDefault: false });
  assert.deepEqual(deriveContextWindow(option), { contextWindow: 200000, isDefault: true });
  assert.deepEqual(deriveContextWindow({ context_window: 32000 }), {
    contextWindow: 32000,
    isDefault: false,
  });
  for (const source of [{}, { context_window: 0 }, { context_window: -5 }, null, undefined]) {
    assert.deepEqual(deriveContextWindow(source), {
      contextWindow: DEFAULT_CONTEXT_WINDOW,
      isDefault: true,
    });
  }
});

test('isSameSessionModel requires both the session and the model to match', () => {
  const target = { sessionId: 's1', model: 'm1' };
  assert.equal(isSameSessionModel(target, { sessionId: 's1', model: 'm1' }), true);
  assert.equal(isSameSessionModel(target, { sessionId: 's2', model: 'm1' }), false);
  assert.equal(isSameSessionModel(target, { sessionId: 's1', model: 'm2' }), false);
  assert.equal(
    isSameSessionModel({ sessionId: null, model: '' }, { sessionId: null, model: '' }),
    true,
  );
  assert.equal(
    isSameSessionModel({ sessionId: null, model: 'm1' }, { sessionId: 's1', model: 'm1' }),
    false,
  );
});

test('isMobileViewport treats the breakpoint itself and everything narrower as mobile', () => {
  assert.equal(MOBILE_BREAKPOINT_PX, 720);
  assert.equal(isMobileViewport(MOBILE_BREAKPOINT_PX), true);
  assert.equal(isMobileViewport(MOBILE_BREAKPOINT_PX - 1), true);
  assert.equal(isMobileViewport(0), true);
  assert.equal(isMobileViewport(MOBILE_BREAKPOINT_PX + 1), false);
  assert.equal(isMobileViewport(1920), false);
});

test('toggleGlobalExpand bumps the version, flips the open flag, and never mutates its input', () => {
  const initial = { version: 0, open: false };
  const expanded = toggleGlobalExpand(initial);
  assert.deepEqual(expanded, { version: 1, open: true });
  assert.deepEqual(initial, { version: 0, open: false });
  assert.deepEqual(toggleGlobalExpand(expanded), { version: 2, open: false });
  assert.deepEqual(toggleGlobalExpand({ version: 9, open: true }), { version: 10, open: false });
});

test('reportedWorkspaceAlert replaces the current alert with a freshly identified one', () => {
  assert.deepEqual(reportedWorkspaceAlert(null, 'HTTP 400: title too long'), {
    id: 1,
    message: 'HTTP 400: title too long',
  });

  const current = { id: 1, message: 'HTTP 400: title too long' };
  assert.deepEqual(reportedWorkspaceAlert(current, 'HTTP 500: list failed'), {
    id: 2,
    message: 'HTTP 500: list failed',
  });
  assert.deepEqual(current, { id: 1, message: 'HTTP 400: title too long' });

  assert.deepEqual(reportedWorkspaceAlert({ id: 2, message: 'same' }, 'same'), {
    id: 3,
    message: 'same',
  });
  assert.deepEqual(reportedWorkspaceAlert({ id: 41, message: 'stale' }, ''), { id: 42, message: '' });
});

test('model picks persist one at a time and a newer pick for the same session supersedes the older one', async () => {
  const persisted: string[] = [];
  const failures: string[] = [];
  let outcome: (pick: ModelPick) => Promise<unknown> = async () => undefined;
  const label = (pick: ModelPick) => `${pick.sessionId}:${pick.model}`;
  const queue = createModelPickQueue(
    (pick) => {
      persisted.push(label(pick));
      return outcome(pick);
    },
    (pick, reason) => failures.push(`${label(pick)}:${String(reason)}`),
  );
  const settle = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

  queue.enqueue('s1', 'first');
  queue.enqueue('s1', 'second');
  await settle();
  assert.deepEqual(persisted, ['s1:second']);
  assert.deepEqual(failures, []);

  const gate = deferred<void>();
  outcome = (pick) => (pick.model === 'slow' ? gate.promise : Promise.resolve());
  queue.enqueue('s1', 'slow');
  await settle();
  queue.enqueue('s2', 'other-session');
  queue.enqueue('s1', 'after-slow');
  await settle();
  assert.deepEqual(persisted, ['s1:second', 's1:slow']);
  gate.resolve();
  await settle();
  assert.deepEqual(persisted, ['s1:second', 's1:slow', 's2:other-session', 's1:after-slow']);

  outcome = async (pick) => {
    if (pick.model === 'bad') throw new Error('HTTP 400: invalid model');
  };
  queue.enqueue('s2', 'bad');
  queue.enqueue('s3', 'bad');
  queue.enqueue('s3', 'good');
  await settle();
  assert.deepEqual(persisted.slice(-2), ['s2:bad', 's3:good']);
  assert.deepEqual(failures, ['s2:bad:Error: HTTP 400: invalid model']);

  const failing = deferred<never>();
  outcome = (pick) => (pick.model === 'slow-bad' ? failing.promise : Promise.resolve());
  queue.enqueue('s1', 'slow-bad');
  await settle();
  queue.enqueue('s1', 'replacement');
  await settle();
  assert.deepEqual(persisted.slice(-1), ['s1:slow-bad']);
  failing.reject(new Error('HTTP 500'));
  await settle();
  assert.deepEqual(persisted.slice(-1), ['s1:replacement']);
  assert.deepEqual(failures, ['s2:bad:Error: HTTP 400: invalid model']);
});
