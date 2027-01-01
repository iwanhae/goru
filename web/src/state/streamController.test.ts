import test from 'node:test';
import assert from 'node:assert/strict';
import { createStreamController, type SendChatContext, type StreamControllerDeps } from './streamController.ts';
import { createInitialTimelineState } from './timeline.ts';
import type { DetailRevision } from './detailFreshness.ts';
import type { ContextWindowUpdate, SessionDetail, SessionEvent, TurnView } from './types.ts';

const SESSION: SessionDetail = {
  id: 's1',
  title: 'Session',
  shell: 'auto',
  context_window: 128000,
  context_window_default: true,
  created_at: '2026-01-01T00:00:00.000Z',
  updated_at: '2026-01-01T00:00:00.000Z',
  messages: [],
  compactions: [],
};

const RUNNING_TURN: TurnView = {
  id: 'turn-1',
  kind: 'chat',
  state: 'running',
  step: 1,
  max_steps: 5,
  started_at: '2026-01-01T00:00:00.000Z',
};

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
  const nextTurn: TurnView = RUNNING_TURN;
  let chatError: Error | null = null;
  let compactError: Error | null = null;
  let cancelError: Error | null = null;
  let cancelHandler: (sessionId: string) => Promise<boolean> = () => Promise.resolve(true);
  const deps: StreamControllerDeps = {
    startChat(sessionId, message) {
      chats.push([sessionId, message]);
      if (chatError) return Promise.reject(chatError);
      return Promise.resolve(nextTurn);
    },
    startCompact(sessionId, instructions) {
      compacts.push([sessionId, instructions]);
      if (compactError) return Promise.reject(compactError);
      return Promise.resolve({ ...nextTurn, kind: 'compact' });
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
    get streaming() {
      return current.runStatus !== null;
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

test('loadSession restores the snapshot, subscribes, and applies active turn state', async () => {
  const h = createHarness();
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  assert.equal(h.streaming, true);
  assert.equal(h.current.runStatus?.step, 1);
  const snapshot = { ...SESSION, active_turn: RUNNING_TURN };
  h.emit({ type: 'snapshot', session: snapshot });
  assert.equal(h.streaming, true);
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  assert.equal(h.streaming, false);
  assert.equal(h.current.runStatus, null);
});

test('send waits for the session snapshot before starting the turn and applies server turn inputs and events', async () => {
  const h = createHarness();
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  assert.deepEqual(h.chats, [], 'chat must wait for the stream snapshot');
  h.emit({ type: 'snapshot', session: SESSION });
  await flush();
  assert.deepEqual(h.chats, [['s1', 'hello']]);
  h.emit({
    type: 'turn',
    turn: RUNNING_TURN,
    messages: [{ role: 'user', content: 'hello' }],
  });
  assert.equal(h.streaming, true);
  assert.equal(h.current.items.length, 1);
  if (h.current.items[0].kind === 'user') assert.equal(h.current.items[0].text, 'hello');
  h.emit({ type: 'agent', event: { type: 'step_start', step: 1, max_steps: 5 } });
  h.emit({ type: 'agent', event: { type: 'assistant_delta', text: 'hi' } });
  h.emit({ type: 'agent', event: { type: 'usage', context_tokens: 123, context_window: 64000, context_window_default: false } });
  h.emit({ type: 'agent', event: { type: 'done' } });
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  await promise;
  assert.equal(h.streaming, false);
  assert.equal(ctx.completions, 1);
  assert.equal(h.current.runStatus, null);
  assert.equal(h.current.contextTokens, 123);
  assert.deepEqual(ctx.contextUpdates, [{ contextWindow: 64000, isDefault: false }]);
  assert.ok(h.current.items.some((item) => item.kind === 'assistant' && item.text === 'hi'));
});

test('a background continuation turn is visible without a local send', async () => {
  const h = createHarness();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  assert.equal(h.streaming, false);
  h.emit({
    type: 'turn',
    turn: { id: 'turn-bg', kind: 'continue', state: 'running' },
    messages: [
      {
        subagent_result: { task_id: 'child', status: 'completed', content: 'done' },
      },
    ],
  });
  assert.equal(h.streaming, true);
  assert.equal(h.current.items[0].kind, 'notification');
  h.emit({ type: 'turn', turn: { id: 'turn-bg', kind: 'continue', state: 'completed' } });
  assert.equal(h.streaming, false);
});

test('cancel calls the explicit endpoint and reports failures without changing stream state', async () => {
  const h = createHarness();
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  await h.controller.cancel('s1');
  assert.deepEqual(h.cancels, ['s1']);
  h.setCancelError(new Error('HTTP 500: boom'));
  await h.controller.cancel('s1');
  assert.ok(h.current.items.some((item) => item.kind === 'error' && item.text === 'HTTP 500: boom'));
  assert.equal(h.streaming, true);
});

test('/compact starts a compact turn and terminal events settle the timeline', async () => {
  const h = createHarness();
  h.controller.loadSession(SESSION);
  const promise = h.controller.send('/compact focus', context());
  h.emit({ type: 'snapshot', session: SESSION });
  await flush();
  assert.deepEqual(h.compacts, [['s1', 'focus']]);
  h.emit({ type: 'turn', turn: { id: 'turn-1', kind: 'compact', state: 'running' } });
  h.emit({ type: 'agent', event: { type: 'compaction_end', compaction: { id: 'cmp', trigger: 'manual', first_kept_index: 0, at_message_index: 0, tokens_before: 10, summary: 's' } } });
  h.emit({ type: 'turn', turn: { id: 'turn-1', kind: 'compact', state: 'completed' } });
  await promise;
  assert.ok(h.current.items.some((item) => item.kind === 'compaction'));
  assert.equal(h.current.contextTokens, 0);
});

test('/compact without a session or while streaming is refused without a request', async () => {
  const h = createHarness();
  await h.controller.send('/compact', context({ sessionId: null }));
  assert.deepEqual(h.compacts, []);
  assert.ok(h.current.items.some((item) => item.kind === 'error'));
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  await h.controller.send('/compact focus', context());
  assert.deepEqual(h.compacts, []);
});

test('startChat failure reports one error card and leaves streaming idle', async () => {
  const h = createHarness();
  h.controller.loadSession(SESSION);
  h.setChatError(new Error('HTTP 409: run already active'));
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  h.emit({ type: 'snapshot', session: SESSION });
  await promise;
  assert.equal(h.streaming, false);
  assert.equal(ctx.completions, 1);
  const errors = h.current.items.filter((item) => item.kind === 'error');
  assert.equal(errors.length, 1);
  if (errors[0].kind === 'error') assert.equal(errors[0].text, 'HTTP 409: run already active');
});

test('reconnect snapshot with no active turn settles a pending send and drops stale session events', async () => {
  const h = createHarness();
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  h.emit({ type: 'snapshot', session: SESSION });
  await flush();
  h.emit({ type: 'snapshot', session: { ...SESSION, active_turn: undefined, messages: [{ role: 'user', content: 'hello' }, { role: 'assistant', content: 'done' }] } });
  await promise;
  assert.equal(ctx.completions, 1);
  assert.equal(h.streaming, false);
  h.controller.loadSession({ ...SESSION, id: 's2' });
  h.emit({ type: 'snapshot', session: { ...SESSION, id: 's2' } });
  assert.equal(h.current.items.length, 0);
});

test('reset closes the subscription and restores an idle empty timeline without canceling the run', () => {
  const h = createHarness();
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  const oldListener = h.lastListener();
  h.controller.reset();
  assert.equal(h.closeCount, 1);
  assert.deepEqual(h.cancels, []);
  assert.equal(h.streaming, false);
  assert.deepEqual(h.current.items, []);
  oldListener({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'stale' }] });
  assert.deepEqual(h.current.items, []);
  assert.equal(h.streaming, false);
});

test('switching sessions closes the old subscription and ignores its events', () => {
  const h = createHarness();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const oldListener = h.lastListener();
  h.controller.loadSession({ ...SESSION, id: 's2' });
  h.emit({ type: 'snapshot', session: { ...SESSION, id: 's2' } });
  oldListener({ type: 'turn', turn: { ...RUNNING_TURN, id: 'old-turn' }, messages: [{ role: 'user', content: 'stale' }] });
  assert.equal(h.current.items.length, 0);
  assert.equal(h.streaming, false);
});

test('records events reconcile streamed assistant text and synthetic tool results without duplicates', async () => {
  const h = createHarness();
  const ctx = context();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const promise = h.controller.send('hello', ctx);
  await flush();
  h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'hello' }] });
  h.emit({ type: 'agent', event: { type: 'step_start', step: 1, max_steps: 5 } });
  h.emit({ type: 'agent', event: { type: 'assistant_delta', text: 'partial' } });
  h.emit({
    type: 'records',
    messages: [
      {
        role: 'assistant',
        content: 'full answer',
        tool_calls: [{ id: 'c1', name: 'shell', arguments: '{}' }],
        usage: { total_tokens: 321 },
      },
    ],
  });
  assert.equal(h.current.contextTokens, 321);
  const assistants = h.current.items.filter((item) => item.kind === 'assistant');
  assert.equal(assistants.length, 1);
  if (assistants[0].kind === 'assistant') {
    assert.equal(assistants[0].text, 'full answer');
    assert.equal(assistants[0].streaming, false);
  }
  h.emit({ type: 'agent', event: { type: 'tool_call', tool_call_id: 'c1', tool_name: 'shell', arguments: '{}' } });
  assert.equal(h.current.items.filter((item) => item.kind === 'tool').length, 1);
  h.emit({
    type: 'records',
    messages: [{ role: 'tool', tool_call_id: 'c1', tool_name: 'shell', content: '[cancelled before it ran]', is_error: true }],
  });
  const tools = h.current.items.filter((item) => item.kind === 'tool');
  assert.equal(tools.length, 1);
  if (tools[0].kind === 'tool') {
    assert.equal(tools[0].status, 'error');
    assert.equal(tools[0].output, '[cancelled before it ran]');
  }
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  await promise;
});

test('reconnect snapshot with a different active turn settles the waiter once and shows the new turn', async () => {
  const h = createHarness();
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  h.emit({ type: 'snapshot', session: SESSION });
  await flush();
  h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'hello' }] });
  const nextTurn: TurnView = { id: 'turn-2', kind: 'continue', state: 'running', started_at: '2026-01-01T00:00:05.000Z' };
  h.emit({
    type: 'snapshot',
    session: {
      ...SESSION,
      active_turn: nextTurn,
      messages: [{ role: 'user', content: 'hello' }, { role: 'assistant', content: 'done' }],
    },
  });
  await promise;
  assert.equal(ctx.completions, 1);
  assert.equal(h.streaming, true);
  h.emit({ type: 'turn', turn: { ...nextTurn, state: 'completed' } });
  assert.equal(h.streaming, false);
});

test('reconnect snapshot with no active turn before the chat POST resolves does not settle the waiter early', async () => {
  const chat = deferred<TurnView>();
  const h = createHarness({
    startChat() {
      return chat.promise;
    },
  });
  const ctx = context();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const promise = h.controller.send('hello', ctx);
  await flush();
  h.emit({ type: 'snapshot', session: { ...SESSION, active_turn: undefined, messages: [] } });
  await flush();
  assert.equal(ctx.completions, 0);
  chat.resolve({ ...RUNNING_TURN });
  await flush();
  h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'hello' }] });
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  await promise;
  assert.equal(ctx.completions, 1);
});

test('snapshot shows queued turns and replayable failure errors, and terminal errors are not duplicated after an agent error event', async () => {
  const h = createHarness();
  const queued: TurnView = { id: 'queued-1', kind: 'child', state: 'queued', input: 'wait' };
  h.controller.loadSession({ ...SESSION, queued_turns: [queued] });
  assert.equal(h.streaming, true);
  h.emit({
    type: 'snapshot',
    session: {
      ...SESSION,
      last_turn: { id: 't-f', kind: 'chat', state: 'failed', error: 'build request: nope' },
    },
  });
  assert.ok(h.current.items.some((item) => item.kind === 'error' && item.text === 'build request: nope'));
  h.emit({ type: 'snapshot', session: SESSION });
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'hello' }] });
  h.emit({ type: 'agent', event: { type: 'error', error: 'provider failed' } });
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'failed', error: 'run agent: provider failed' } });
  await promise;
  const errors = h.current.items.filter((item) => item.kind === 'error');
  assert.equal(errors.length, 1);
  if (errors[0].kind === 'error') assert.equal(errors[0].text, 'provider failed');
});

test('loadSession, syncSession, and snapshot preserve replayable terminal errors only while idle on that session', () => {
  const h = createHarness();
  const failed = {
    ...SESSION,
    last_turn: { id: 't-f', kind: 'chat', state: 'failed' as const, error: 'build request: nope' },
  };
  h.controller.loadSession(failed);
  assert.ok(h.current.items.some((item) => item.kind === 'error' && item.text === 'build request: nope'));
  h.emit({ type: 'snapshot', session: SESSION });
  assert.equal(h.current.items.some((item) => item.kind === 'error'), false);
  h.controller.syncSession(failed);
  assert.ok(h.current.items.some((item) => item.kind === 'error' && item.text === 'build request: nope'));
  h.controller.syncSession({ ...failed, id: 'other' });
  assert.ok(h.current.items.some((item) => item.kind === 'error'));
  h.emit({ type: 'turn', turn: RUNNING_TURN });
  h.controller.syncSession(failed);
  assert.ok(h.current.items.some((item) => item.kind === 'error'));
});

test('POST failure while a live turn is active keeps server-derived streaming state', async () => {
  const chat = deferred<TurnView>();
  const h = createHarness({
    startChat() {
      return chat.promise;
    },
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  h.emit({
    type: 'snapshot',
    session: { ...SESSION, active_turn: { ...RUNNING_TURN, id: 'other-turn' } },
  });
  chat.reject(new Error('HTTP 409: busy'));
  await promise;
  assert.equal(h.streaming, true);
  assert.ok(h.current.items.some((item) => item.kind === 'error' && item.text.includes('HTTP 409')));
});

test('a second submit while the first POST is in flight is ignored', async () => {
  let calls = 0;
  const chat = deferred<TurnView>();
  const h = createHarness({
    startChat() {
      calls += 1;
      return chat.promise;
    },
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const first = h.controller.send('one', context());
  const second = h.controller.send('two', context());
  await flush();
  assert.equal(calls, 1);
  chat.resolve(RUNNING_TURN);
  await flush();
  h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'one' }] });
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  await Promise.all([first, second]);
});

test('switching sessions while a POST is in flight settles the old waiter and drops its late result', async () => {
  const chat = deferred<TurnView>();
  const h = createHarness({
    startChat() {
      return chat.promise;
    },
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  h.controller.loadSession({ ...SESSION, id: 's2' });
  await promise;
  assert.equal(ctx.completions, 1);
  h.emit({ type: 'snapshot', session: { ...SESSION, id: 's2' } });
  chat.resolve(RUNNING_TURN);
  await flush();
  assert.equal(h.current.items.length, 0);
  assert.equal(h.streaming, false);
});

test('canceling a send during session creation cancels the request before chat starts', async () => {
  const created = deferred<string>();
  const h = createHarness();
  const ctx = context({ sessionId: null, ensureSession: () => created.promise });
  const run = h.controller.send('hello', ctx);
  await flush();
  assert.equal(h.chats.length, 0);
  await h.controller.cancel(null);
  created.resolve('s1');
  await flush();
  await run;
  assert.equal(h.chats.length, 0);
  assert.equal(ctx.completions, 1);
  assert.deepEqual(h.current.items, []);
  assert.equal(h.streaming, false);
});

test('a cancel posted while session creation is pending settles the send and still answers the stop', async () => {
  const created = deferred<string>();
  const cancel = deferred<boolean>();
  const h = createHarness();
  h.setCancelHandler(() => cancel.promise);
  const ctx = context({ sessionId: null, ensureSession: () => created.promise });
  const run = h.controller.send('hello', ctx);
  await flush();
  const stop = h.controller.cancel('s1');
  assert.deepEqual(h.cancels, ['s1']);
  created.resolve('s1');
  await flush();
  await run;
  assert.equal(h.chats.length, 0);
  assert.equal(ctx.completions, 1);
  cancel.reject(new Error('HTTP 500: cancel failed'));
  await stop;
  assert.ok(
    h.current.items.some((item) => item.kind === 'error' && item.text === 'HTTP 500: cancel failed'),
  );
  assert.equal(h.streaming, false);
});

test('active and queued turns coexist until both settle', async () => {
  const h = createHarness();
  const active: TurnView = { ...RUNNING_TURN, id: 't1' };
  const queued: TurnView = { id: 't2', kind: 'child', state: 'queued', input: 'later' };
  h.controller.loadSession({ ...SESSION, active_turn: active, queued_turns: [queued] });
  assert.equal(h.streaming, true);
  h.emit({ type: 'snapshot', session: { ...SESSION, active_turn: active, queued_turns: [queued] } });
  h.emit({ type: 'turn', turn: queued });
  assert.equal(h.streaming, true);
  h.emit({ type: 'turn', turn: { ...active, state: 'completed' } });
  assert.equal(h.streaming, true);
  assert.equal(h.current.runStatus?.phase, 'model');
  h.emit({ type: 'turn', turn: { ...queued, state: 'running' } });
  assert.equal(h.streaming, true);
  h.emit({ type: 'turn', turn: { ...queued, state: 'canceled' } });
  assert.equal(h.streaming, false);
  assert.equal(h.current.runStatus, null);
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

test('an accepted cancel swallows cancel-induced agent errors and lets the canceled turn settle silently', async () => {
  const h = createHarness();
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  h.emit({ type: 'snapshot', session: SESSION });
  await flush();
  h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'hello' }] });
  h.emit({ type: 'agent', event: { type: 'assistant_delta', text: 'working' } });
  await h.controller.cancel('s1');
  h.emit({ type: 'agent', event: { type: 'error', error: 'run: context canceled' } });
  assert.equal(h.current.items.some((item) => item.kind === 'error'), false);
  const assistant = h.current.items.find((item) => item.kind === 'assistant');
  assert.ok(assistant && assistant.kind === 'assistant' && !assistant.streaming);
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'canceled', error: 'canceled' } });
  await promise;
  assert.equal(ctx.completions, 1);
  assert.equal(h.streaming, false);
  assert.equal(h.current.items.some((item) => item.kind === 'error'), false);
});

test('a pending cancel swallows a failure and releases it only if the same run is still active', async () => {
  for (const movedOn of [false, true]) {
    const h = createHarness();
    const cancel = deferred<boolean>();
    h.setCancelHandler(() => cancel.promise);
    const ctx = context();
    const promise = h.controller.send('hello', ctx);
    h.emit({ type: 'snapshot', session: SESSION });
    await flush();
    h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'hello' }] });
    const stop = h.controller.cancel('s1');
    h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'failed', error: 'upstream failed' } });
    await promise;
    assert.equal(h.current.items.some((item) => item.kind === 'error'), false);
    if (movedOn) {
      h.controller.loadSession({ ...SESSION, id: 's2' });
      h.emit({ type: 'snapshot', session: { ...SESSION, id: 's2' } });
    }
    cancel.reject(new Error('HTTP 500: cancel failed'));
    await stop;
    assert.equal(
      h.current.items.some((item) => item.kind === 'error' && item.text === 'upstream failed'),
      !movedOn,
    );
  }
});

test('an accepted cancel swallows a start failure while the chat POST is still in flight', async () => {
  const chat = deferred<TurnView>();
  const h = createHarness({
    startChat() {
      return chat.promise;
    },
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  await h.controller.cancel('s1');
  chat.reject(new Error('HTTP 499: canceled'));
  await promise;
  assert.equal(ctx.completions, 1);
  assert.equal(h.current.items.some((item) => item.kind === 'error'), false);
  assert.equal(h.streaming, false);
  h.emit({ type: 'turn', turn: { id: 'bg-1', kind: 'continue', state: 'running' } });
  h.emit({ type: 'turn', turn: { id: 'bg-1', kind: 'continue', state: 'failed', error: 'background failed' } });
  assert.ok(
    h.current.items.some((item) => item.kind === 'error' && item.text === 'background failed'),
  );
});

test('a rejected cancel after switching sessions does not report into the new session', async () => {
  const h = createHarness();
  const cancel = deferred<boolean>();
  h.setCancelHandler(() => cancel.promise);
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  const stop = h.controller.cancel('s1');
  h.controller.loadSession({ ...SESSION, id: 's2' });
  h.emit({ type: 'snapshot', session: { ...SESSION, id: 's2' } });
  cancel.reject(new Error('HTTP 500: cancel failed'));
  await stop;
  assert.deepEqual(h.current.items, []);
  assert.equal(h.streaming, false);
});

test('dispose unsubscribes without canceling the run and ignores later events', () => {
  const h = createHarness();
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  const oldListener = h.lastListener();
  h.controller.dispose();
  assert.equal(h.closeCount, 1);
  assert.deepEqual(h.cancels, []);
  oldListener({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  assert.equal(h.streaming, true);
  assert.equal(h.current.items.length, 0);
});

test('background continuation usage reports context windows through the controller callback after a send settles', async () => {
  const updates: Array<[string, ContextWindowUpdate]> = [];
  const h = createHarness({
    onContextWindow: (sessionId, update) => updates.push([sessionId, update]),
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'hello' }] });
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  await promise;
  assert.deepEqual(ctx.contextUpdates, []);

  h.emit({ type: 'turn', turn: { id: 'turn-bg', kind: 'continue', state: 'running' } });
  h.emit({
    type: 'agent',
    event: { type: 'usage', context_tokens: 12, context_window: 64000, context_window_default: false },
  });
  assert.deepEqual(updates, [['s1', { contextWindow: 64000, isDefault: false }]]);
  h.emit({ type: 'turn', turn: { id: 'turn-bg', kind: 'continue', state: 'completed' } });
});

test('snapshot active turn without max_steps keeps the submission max steps for status and later step events', async () => {
  const chat = deferred<TurnView>();
  const h = createHarness({
    startChat() {
      return chat.promise;
    },
  });
  const steady: TurnView = {
    id: 'turn-1',
    kind: 'chat',
    state: 'running',
    step: 1,
    started_at: '2026-01-01T00:00:00.000Z',
  };
  const ctx = context({ maxSteps: 7 });
  const promise = h.controller.send('hello', ctx);
  h.emit({ type: 'snapshot', session: { ...SESSION, active_turn: steady } });
  await flush();
  assert.equal(h.current.runStatus?.maxSteps, 7);
  h.emit({ type: 'agent', event: { type: 'step_start', step: 2 } });
  assert.equal(h.current.runStatus?.maxSteps, 7);
  chat.resolve(steady);
  await flush();
  h.emit({ type: 'turn', turn: steady });
  h.emit({ type: 'turn', turn: { ...steady, state: 'completed' } });
  await promise;
});

test('snapshot clears an accepted cancel so a later turn error is still reported', async () => {
  const h = createHarness();
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  await h.controller.cancel('s1');
  h.emit({
    type: 'snapshot',
    session: { ...SESSION, active_turn: { ...RUNNING_TURN, id: 'turn-2' } },
  });
  h.emit({ type: 'agent', event: { type: 'error', error: 'new turn failed' } });
  assert.ok(h.current.items.some((item) => item.kind === 'error' && item.text === 'new turn failed'));
});

test('a cancel awaiting the POST response is not bound to an unrelated running turn', async () => {
  const chat = deferred<TurnView>();
  const h = createHarness({
    startChat() {
      return chat.promise;
    },
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const promise = h.controller.send('hello', context());
  await flush();
  await h.controller.cancel('s1');
  h.emit({ type: 'turn', turn: { id: 'bg', kind: 'continue', state: 'running' } });
  h.emit({
    type: 'agent',
    turn: { id: 'bg', kind: 'continue', state: 'running' },
    event: { type: 'error', error: 'unrelated failure' },
  });
  assert.ok(h.current.items.some((item) => item.kind === 'error' && item.text === 'unrelated failure'));
  chat.resolve({ ...RUNNING_TURN, state: 'canceled' });
  await promise;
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
