import test from 'node:test';
import assert from 'node:assert/strict';
import {
  createStreamController,
  type SendChatContext,
  type StreamControllerDeps,
} from './streamController.ts';
import { createInitialTimelineState } from './timeline.ts';
import type { DetailRevision } from './detailFreshness.ts';
import type {
  AcceptedInput,
  ContextWindowUpdate,
  Record as SessionRecord,
  RunView,
  SessionDetail,
  SessionEvent,
} from './types.ts';

const STAMP = '2026-01-01T00:00:00.000Z';

const SESSION: SessionDetail = {
  id: 's1',
  title: 'Session',
  shell: 'auto',
  context_window: 128000,
  context_window_default: true,
  created_at: STAMP,
  updated_at: STAMP,
  status: 'idle',
  records: [],
  queued_inputs: [],
};

const RUN: RunView = {
  id: 'run-1',
  kind: 'chat',
  step: 1,
  max_steps: 5,
  started_at: STAMP,
};

const runningSession = (overrides: Partial<SessionDetail> = {}): SessionDetail => ({
  ...SESSION,
  status: 'running',
  active_run: RUN,
  ...overrides,
});

const userRecord = (text: string): SessionRecord => ({
  kind: 'user',
  ts: STAMP,
  text,
});

function deferred<T>() {
  let resolve: (value: T) => void = () => undefined;
  let reject: (error: Error) => void = () => undefined;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function createHarness(overrides: Partial<StreamControllerDeps> = {}) {
  let activeListener: ((event: SessionEvent) => void) | null = null;
  let closeCount = 0;
  let current = createInitialTimelineState();
  const chats: Array<[string, string]> = [];
  const compacts: Array<[string, string | undefined]> = [];
  const cancels: string[] = [];
  let inputSeq = 0;
  let chatError: Error | null = null;
  let compactError: Error | null = null;
  let cancelError: Error | null = null;
  let cancelHandler: (sessionId: string) => Promise<boolean> = () => Promise.resolve(true);
  let chatHandler: (sessionId: string, message: string) => Promise<AcceptedInput> = (
    _sessionId,
    message,
  ) =>
    Promise.resolve({
      id: `in-${++inputSeq}`,
      kind: 'chat',
      text: message,
      seq: inputSeq,
      state: 'running',
    });
  let compactHandler: (
    sessionId: string,
    instructions: string | undefined,
  ) => Promise<AcceptedInput> = (_sessionId, instructions) =>
    Promise.resolve({
      id: `in-${++inputSeq}`,
      kind: 'compact',
      text: instructions ?? '',
      seq: inputSeq,
      state: 'running',
    });
  const deps: StreamControllerDeps = {
    startChat(sessionId, message) {
      chats.push([sessionId, message]);
      if (chatError) return Promise.reject(chatError);
      return chatHandler(sessionId, message);
    },
    startCompact(sessionId, instructions) {
      compacts.push([sessionId, instructions]);
      if (compactError) return Promise.reject(compactError);
      return compactHandler(sessionId, instructions);
    },
    cancelSession(sessionId) {
      cancels.push(sessionId);
      if (cancelError) return Promise.reject(cancelError);
      return cancelHandler(sessionId);
    },
    subscribeSession(_sessionId, onEvent) {
      activeListener = onEvent;
      return () => {
        closeCount += 1;
        if (activeListener === onEvent) activeListener = null;
      };
    },
    commit(state) {
      current = state;
    },
    now: () => 1000,
    ...overrides,
  };
  const controller = createStreamController(deps);
  const emit = (event: SessionEvent) => {
    assert.ok(activeListener, 'expected an active session subscription');
    activeListener(event);
  };
  const lastListener = () => {
    assert.ok(activeListener, 'expected an active session subscription');
    return activeListener;
  };
  return {
    controller,
    emit,
    lastListener,
    chats,
    compacts,
    cancels,
    get current() {
      return current;
    },
    get closeCount() {
      return closeCount;
    },
    setChatError(err: Error | null) {
      chatError = err;
    },
    setCompactError(err: Error | null) {
      compactError = err;
    },
    setCancelError(err: Error | null) {
      cancelError = err;
    },
    setCancelHandler(handler: (sessionId: string) => Promise<boolean>) {
      cancelHandler = handler;
    },
    setChatHandler(handler: (sessionId: string, message: string) => Promise<AcceptedInput>) {
      chatHandler = handler;
    },
    setCompactHandler(
      handler: (sessionId: string, instructions: string | undefined) => Promise<AcceptedInput>,
    ) {
      compactHandler = handler;
    },
  };
}

function context(
  overrides: Partial<SendChatContext> = {},
): SendChatContext & { completions: number; contextUpdates: ContextWindowUpdate[] } {
  const ctx = {
    sessionId: 's1',
    maxSteps: 5,
    ensureSession: () => Promise.resolve('s1'),
    onContextWindow: (update: ContextWindowUpdate) => ctx.contextUpdates.push(update),
    onComplete: () => {
      ctx.completions += 1;
      return Promise.resolve();
    },
    completions: 0,
    contextUpdates: [] as ContextWindowUpdate[],
    ...overrides,
  };
  return ctx;
}

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

test('loadSession restores records and queued inputs, and run events drive running status', () => {
  const h = createHarness();
  const queued = [{ id: 'q1', kind: 'chat' as const, text: 'later', seq: 2 }];
  h.controller.loadSession(runningSession({ queued_inputs: queued }));
  h.emit({ type: 'snapshot', session: runningSession({ queued_inputs: queued }) });
  assert.equal(h.current.status, 'running');
  assert.deepEqual(h.current.queuedInputs, queued);
  assert.equal(h.current.runStatus?.step, 1);

  h.emit({ type: 'run' });
  assert.equal(h.current.status, 'idle');
  assert.deepEqual(h.current.runStatus, null);

  h.emit({ type: 'run', run: RUN });
  assert.equal(h.current.status, 'running');
});

test('send waits for the snapshot, posts chat, and reconciles live events with committed records', async () => {
  const h = createHarness();
  h.controller.loadSession(SESSION);
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  assert.deepEqual(h.chats, [], 'chat waits for the session snapshot');
  h.emit({ type: 'snapshot', session: SESSION });
  await flush();
  assert.deepEqual(h.chats, [['s1', 'hello']]);

  h.emit({ type: 'record', record: userRecord('hello') });
  h.emit({ type: 'run', run: RUN });
  assert.equal(h.current.status, 'running');
  h.emit({ type: 'agent', run: RUN, event: { type: 'step_start', step: 1, max_steps: 5 } });
  h.emit({ type: 'agent', event: { type: 'assistant_delta', text: 'partial' } });
  h.emit({
    type: 'record',
    record: {
      kind: 'model',
      ts: STAMP,
      text: 'full answer',
      reasoning: 'plan',
      tool_calls: [],
      usage: { total_tokens: 123 },
    },
  });
  h.emit({
    type: 'agent',
    event: {
      type: 'usage',
      context_tokens: 123,
      context_window: 64000,
      context_window_default: false,
    },
  });
  const assistants = h.current.items.filter((item) => item.kind === 'assistant');
  assert.equal(assistants.length, 1);
  assert.ok(assistants[0].kind === 'assistant');
  assert.equal(assistants[0].text, 'full answer');
  assert.equal(assistants[0].streaming, false);
  assert.equal(h.current.contextTokens, 123);

  h.emit({ type: 'run' });
  await promise;
  assert.equal(h.current.status, 'idle');
  assert.equal(h.current.runStatus, null);
  assert.equal(ctx.completions, 1);
  assert.deepEqual(ctx.contextUpdates, [{ contextWindow: 64000, isDefault: false }]);
});

test('chat submits and queues multiple inputs while a run is active', async () => {
  const h = createHarness();
  h.setChatHandler((_sessionId, message) =>
    Promise.resolve({
      id: `q-${h.chats.length}`,
      kind: 'chat',
      text: message,
      seq: h.chats.length,
      state: 'queued',
    }),
  );
  const session = runningSession();
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  const first = h.controller.send('first', context());
  const second = h.controller.send('second', context());
  await flush();
  assert.deepEqual(h.chats, [
    ['s1', 'first'],
    ['s1', 'second'],
  ]);
  assert.equal(h.current.status, 'running');
  assert.deepEqual(
    h.current.queuedInputs.map((input) => [input.id, input.kind, input.text, input.seq]),
    [
      ['q-1', 'chat', 'first', 1],
      ['q-2', 'chat', 'second', 2],
    ],
  );

  h.emit({
    type: 'mailbox',
    queued_inputs: [
      { id: 'q1', kind: 'chat', text: 'first', seq: 1 },
      { id: 'q2', kind: 'chat', text: 'second', seq: 2 },
    ],
  });
  assert.deepEqual(
    h.current.queuedInputs.map((input) => [input.id, input.text, input.seq]),
    [
      ['q1', 'first', 1],
      ['q2', 'second', 2],
    ],
  );

  h.emit({ type: 'mailbox', queued_inputs: [] });
  h.emit({ type: 'run' });
  await Promise.all([first, second]);
  assert.equal(h.current.status, 'idle');
  assert.deepEqual(h.current.queuedInputs, []);
});

test('duplicate-text queued inputs are reconciled by server input id, not user record text', async () => {
  const accepted = deferred<AcceptedInput>();
  const h = createHarness();
  const session = runningSession();
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  h.setChatHandler(() => accepted.promise);
  const promise = h.controller.send('same', context());
  await flush();
  const first = { id: 'in-1', kind: 'chat' as const, text: 'same', seq: 1 };
  const second = { id: 'in-2', kind: 'chat' as const, text: 'same', seq: 2 };

  h.emit({ type: 'mailbox', queued_inputs: [first, second] });
  h.emit({ type: 'mailbox', queued_inputs: [second] });
  h.emit({ type: 'record', record: userRecord('same') });
  assert.deepEqual(h.current.queuedInputs, [second]);

  accepted.resolve({ ...first, state: 'queued' });
  await promise;
  assert.deepEqual(h.current.queuedInputs, [second]);

  h.emit({ type: 'mailbox', queued_inputs: [] });
  h.emit({ type: 'record', record: userRecord('same') });
  assert.deepEqual(h.current.queuedInputs, []);
});

test('snapshot and mailbox events restore queued inputs after reconnect', () => {
  const h = createHarness();
  h.controller.loadSession(SESSION);
  const queued = [{ id: 'q1', kind: 'chat' as const, text: 'restored', seq: 7 }];
  h.emit({ type: 'snapshot', session: { ...SESSION, queued_inputs: queued } });
  assert.deepEqual(h.current.queuedInputs, queued);
  const next = [{ id: 'q2', kind: 'compact' as const, text: 'focus', seq: 8 }];
  h.emit({ type: 'mailbox', queued_inputs: next });
  assert.deepEqual(h.current.queuedInputs, next);
  h.emit({ type: 'mailbox', queued_inputs: [] });
  assert.deepEqual(h.current.queuedInputs, []);
});

test('/compact queues through the compact endpoint while a run is active', async () => {
  const h = createHarness();
  h.setCompactHandler((_sessionId, instructions) =>
    Promise.resolve({
      id: 'q-compact',
      kind: 'compact',
      text: instructions ?? '',
      seq: 4,
      state: 'queued',
    }),
  );
  const session = runningSession();
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  const promise = h.controller.send('/compact focus', context());
  await flush();
  assert.deepEqual(h.compacts, [['s1', 'focus']]);
  assert.equal(h.current.status, 'running');
  assert.deepEqual(h.current.queuedInputs, [
    { id: 'q-compact', kind: 'compact', text: 'focus', seq: 4 },
  ]);
  h.emit({ type: 'mailbox', queued_inputs: [] });
  h.emit({ type: 'run' });
  await promise;
  assert.equal(h.current.status, 'idle');
});

test('/compact without a session is refused without a request', async () => {
  const h = createHarness();
  await h.controller.send('/compact', context({ sessionId: null }));
  assert.deepEqual(h.compacts, []);
  assert.ok(h.current.items.some((item) => item.kind === 'error'));
});

test('cancel clears queued inputs while the active run keeps the stop state until it clears', async () => {
  const h = createHarness();
  const session = runningSession({
    queued_inputs: [{ id: 'q1', kind: 'chat', text: 'later', seq: 1 }],
  });
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  await h.controller.cancel('s1');
  assert.deepEqual(h.cancels, ['s1']);
  assert.deepEqual(h.current.queuedInputs, []);
  assert.equal(h.current.status, 'running');
  assert.equal(h.current.runStatus?.step, 1);

  h.emit({ type: 'run' });
  assert.equal(h.current.status, 'idle');
});

test('an accepted cancel swallows cancel-induced agent errors and shows a muted cancel notice', async () => {
  const h = createHarness();
  const session = runningSession();
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  await h.controller.cancel('s1');
  h.emit({ type: 'agent', run: RUN, event: { type: 'error', error: 'context canceled' } });
  assert.equal(h.current.items.some((item) => item.kind === 'error'), false);
  h.emit({
    type: 'record',
    record: { kind: 'system', ts: STAMP, variant: 'canceled', message: 'canceled by user' },
  });
  const notice = h.current.items.find((item) => item.kind === 'notice');
  assert.ok(notice && notice.kind === 'notice');
  assert.equal(notice.variant, 'canceled');
  assert.equal(notice.text, 'canceled by user');
  h.emit({ type: 'run' });
  assert.equal(h.current.status, 'idle');
  assert.equal(h.current.items.some((item) => item.kind === 'error'), false);
});

test('provider failure renders exactly one error card from the terminal system record', () => {
  const h = createHarness();
  const session = runningSession();
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  h.emit({ type: 'agent', run: RUN, event: { type: 'assistant_delta', text: 'working' } });
  h.emit({ type: 'agent', run: RUN, event: { type: 'error', error: 'provider failed' } });
  assert.equal(h.current.items.some((item) => item.kind === 'error'), false);
  const assistant = h.current.items.find((item) => item.kind === 'assistant');
  assert.ok(assistant && assistant.kind === 'assistant' && !assistant.streaming);
  h.emit({
    type: 'record',
    record: { kind: 'system', ts: STAMP, variant: 'error', message: 'provider failed' },
  });
  const errors = h.current.items.filter((item) => item.kind === 'error');
  assert.equal(errors.length, 1);
  if (errors[0].kind === 'error') assert.equal(errors[0].text, 'provider failed');
});

test('reordered mailbox and snapshot events before HTTP 202 do not duplicate or resurrect an accepted input', async () => {
  for (const mode of ['present', 'mailbox', 'snapshot'] as const) {
    const accepted = deferred<AcceptedInput>();
    const h = createHarness();
    const session = runningSession();
    h.controller.loadSession(session);
    h.emit({ type: 'snapshot', session });
    h.setChatHandler(() => accepted.promise);
    const promise = h.controller.send('hello', context());
    await flush();
    const queued = { id: 'in-late', kind: 'chat' as const, text: 'hello', seq: 42 };
    h.emit({ type: 'mailbox', queued_inputs: [queued] });
    if (mode === 'mailbox') {
      h.emit({ type: 'mailbox', queued_inputs: [] });
    } else if (mode === 'snapshot') {
      h.emit({ type: 'snapshot', session: { ...session, queued_inputs: [] } });
    }
    accepted.resolve({ ...queued, state: 'queued' });
    await promise;
    assert.deepEqual(h.current.queuedInputs, mode === 'present' ? [queued] : [], mode);
  }
});

test('cancel reports endpoint failures without changing the running status', async () => {
  const h = createHarness();
  const session = runningSession();
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  h.setCancelError(new Error('HTTP 500: boom'));
  await h.controller.cancel('s1');
  assert.ok(h.current.items.some((item) => item.kind === 'error' && item.text === 'HTTP 500: boom'));
  assert.equal(h.current.status, 'running');
  assert.equal(h.current.runStatus?.step, 1);
});

test('startChat failure reports one error card and leaves the session idle', async () => {
  const h = createHarness();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  h.setChatError(new Error('HTTP 500: provider offline'));
  const ctx = context();
  await h.controller.send('hello', ctx);
  assert.equal(h.current.status, 'idle');
  assert.equal(ctx.completions, 1);
  const errors = h.current.items.filter((item) => item.kind === 'error');
  assert.equal(errors.length, 1);
  if (errors[0].kind === 'error') assert.equal(errors[0].text, 'HTTP 500: provider offline');
});

test('a second submit while the first POST is in flight posts both inputs', async () => {
  const first = deferred<AcceptedInput>();
  const h = createHarness();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  h.setChatHandler((_sessionId, message) => {
    if (message === 'one') return first.promise;
    return Promise.resolve({
      id: 'in-2',
      kind: 'chat',
      text: message,
      seq: 2,
      state: 'running',
    });
  });
  const one = h.controller.send('one', context());
  const two = h.controller.send('two', context());
  await flush();
  assert.equal(h.chats.length, 2);
  h.emit({ type: 'run', run: { ...RUN, id: 'run-a' } });
  h.emit({ type: 'run' });
  first.resolve({ id: 'in-1', kind: 'chat', text: 'one', seq: 1, state: 'running' });
  await Promise.all([one, two]);
});

test('switching sessions settles the old waiter and ignores stale events', async () => {
  const chat = deferred<AcceptedInput>();
  const h = createHarness();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const oldListener = h.lastListener();
  h.setChatHandler(() => chat.promise);
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  h.controller.loadSession({ ...SESSION, id: 's2' });
  h.emit({ type: 'snapshot', session: { ...SESSION, id: 's2' } });
  await promise;
  assert.equal(ctx.completions, 1);
  oldListener({ type: 'record', record: userRecord('stale') });
  assert.equal(h.current.items.length, 0);
  chat.resolve({ id: 'late', kind: 'chat', text: 'hello', seq: 9, state: 'running' });
  await flush();
  assert.equal(h.current.items.length, 0);
});

test('reset closes the subscription and restores an idle empty timeline without canceling the run', () => {
  const h = createHarness();
  const session = runningSession({
    queued_inputs: [{ id: 'q1', kind: 'chat', text: 'later', seq: 1 }],
  });
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  const oldListener = h.lastListener();
  h.controller.reset();
  assert.equal(h.closeCount, 1);
  assert.deepEqual(h.cancels, []);
  assert.equal(h.current.status, 'idle');
  assert.deepEqual(h.current.items, []);
  assert.deepEqual(h.current.queuedInputs, []);
  oldListener({ type: 'record', record: userRecord('stale') });
  assert.deepEqual(h.current.items, []);
});

test('dispose unsubscribes without canceling the run and ignores later events', () => {
  const h = createHarness();
  const session = runningSession();
  h.controller.loadSession(session);
  h.emit({ type: 'snapshot', session });
  const oldListener = h.lastListener();
  h.controller.dispose();
  assert.equal(h.closeCount, 1);
  assert.deepEqual(h.cancels, []);
  oldListener({ type: 'record', record: userRecord('stale') });
  assert.equal(h.current.items.length, 0);
});

test('snapshot events report the session detail to the single active-session apply path', () => {
  const seen: SessionDetail[] = [];
  const h = createHarness({
    onSnapshotDetail: (detail) => {
      seen.push(detail);
    },
  });
  h.controller.loadSession(SESSION);
  assert.deepEqual(seen, []);
  const snapshot = { ...SESSION, title: 'Renamed' };
  h.emit({ type: 'snapshot', session: snapshot });
  assert.deepEqual(seen, [snapshot]);
});

test('SSE subscriptions capture the detail revision at subscription start', () => {
  let revision: DetailRevision = { model: 1, shell: 2, context: 3 };
  const seen: Array<[string, DetailRevision]> = [];
  const h = createHarness({
    captureDetailRevision: () => ({ ...revision }),
    onSnapshotDetail: (detail, captured) => seen.push([detail.id, captured]),
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  revision = { model: 4, shell: 5, context: 6 };
  h.emit({ type: 'snapshot', session: SESSION });
  assert.deepEqual(seen, [
    ['s1', { model: 1, shell: 2, context: 3 }],
    ['s1', { model: 1, shell: 2, context: 3 }],
  ]);
  h.controller.loadSession({ ...SESSION, id: 's2' });
  h.emit({ type: 'snapshot', session: { ...SESSION, id: 's2' } });
  assert.deepEqual(seen[2], ['s2', { model: 4, shell: 5, context: 6 }]);
});
