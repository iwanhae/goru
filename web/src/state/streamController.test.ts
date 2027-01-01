import test from 'node:test';
import assert from 'node:assert/strict';
import { createStreamController, type SendChatContext, type StreamControllerDeps } from './streamController.ts';
import { createInitialTimelineState } from './timeline.ts';
import type { SessionDetail, SessionEvent, TurnView } from './types.ts';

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

function createHarness(overrides: Partial<StreamControllerDeps> = {}) {
  let listener: ((event: SessionEvent) => void) | null = null;
  let closeCount = 0;
  const subscriptions: Array<{ sessionId: string; emit: (event: SessionEvent) => void; closed: boolean }> = [];
  let current = createInitialTimelineState();
  let streaming = false;
  const chats: Array<[string, string]> = [];
  const compacts: Array<[string, string | undefined]> = [];
  const cancels: string[] = [];
  let nextTurn: TurnView = RUNNING_TURN;
  let chatError: Error | null = null;
  let compactError: Error | null = null;
  let cancelError: Error | null = null;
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
      return Promise.resolve(true);
    },
    subscribeSession(sessionId, onEvent) {
      listener = onEvent;
      const entry = { sessionId, emit: onEvent, closed: false };
      subscriptions.push(entry);
      return () => {
        entry.closed = true;
        closeCount += 1;
        if (listener === onEvent) listener = null;
      };
    },
    commit(state) {
      current = state;
    },
    setStreaming(next) {
      streaming = next;
    },
    now: () => 1000,
    ...overrides,
  };
  const controller = createStreamController(deps);
  const emit = (event: SessionEvent) => {
    assert.ok(listener, 'expected an active session subscription');
    listener(event);
  };
  return {
    controller,
    emit,
    subscriptions,
    chats,
    compacts,
    cancels,
    get current() {
      return current;
    },
    get streaming() {
      return streaming;
    },
    get closeCount() {
      return closeCount;
    },
    setNextTurn(turn: TurnView) {
      nextTurn = turn;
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
  };
}

function context(overrides: Partial<SendChatContext> = {}): SendChatContext & { completions: number; contextUpdates: unknown[] } {
  const ctx = {
    sessionId: 's1',
    maxSteps: 5,
    ensureSession: () => Promise.resolve('s1'),
    onContextWindow: (update: unknown) => ctx.contextUpdates.push(update),
    onComplete: () => {
      ctx.completions += 1;
      return Promise.resolve();
    },
    completions: 0,
    contextUpdates: [] as unknown[],
    ...overrides,
  };
  return ctx;
}

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

test('loadSession restores the snapshot, subscribes, and applies active turn state', async () => {
  const h = createHarness();
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  assert.equal(h.closeCount, 0);
  assert.equal(h.streaming, true);
  assert.equal(h.current.runStatus?.step, 1);
  h.emit({
    type: 'snapshot',
    session: { ...SESSION, active_turn: RUNNING_TURN },
  });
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
  h.emit({ type: 'agent', event: { type: 'done' } });
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  await promise;
  assert.equal(h.streaming, false);
  assert.equal(ctx.completions, 1);
  assert.equal(h.current.runStatus, null);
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
  const promise = h.controller.send('hello', context());
  h.emit({ type: 'snapshot', session: SESSION });
  await promise;
  assert.equal(h.streaming, false);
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

test('reset closes the subscription and restores an idle empty timeline', () => {
  const h = createHarness();
  h.controller.loadSession({ ...SESSION, active_turn: RUNNING_TURN });
  h.controller.reset();
  assert.equal(h.closeCount, 1);
  assert.equal(h.streaming, false);
  assert.deepEqual(h.current.items, []);
});


test('switching sessions closes the old subscription and ignores its events', () => {
  const h = createHarness();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  h.controller.loadSession({ ...SESSION, id: 's2' });
  assert.equal(h.subscriptions.length, 2);
  assert.equal(h.subscriptions[0].closed, true);
  assert.equal(h.subscriptions[1].sessionId, 's2');
  assert.equal(h.closeCount, 1);
  h.emit({ type: 'snapshot', session: { ...SESSION, id: 's2' } });
  const oldListener = h.subscriptions[0].emit;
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
  const chat: { resolve: ((turn: TurnView) => void) | null } = { resolve: null };
  const h = createHarness({
    startChat() {
      return new Promise<TurnView>((resolve) => {
        chat.resolve = resolve;
      });
    },
  });
  const ctx = context();
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const promise = h.controller.send('hello', ctx);
  await flush();
  assert.ok(chat.resolve);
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


test('loadSession and syncSession preserve replayable terminal errors', () => {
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
});

test('POST failure while a live turn is active keeps server-derived streaming state', async () => {
  const chat: { reject: ((err: Error) => void) | null } = { reject: null };
  const h = createHarness({
    startChat() {
      return new Promise<TurnView>((_resolve, reject) => {
        chat.reject = reject;
      });
    },
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const ctx = context();
  const promise = h.controller.send('hello', ctx);
  await flush();
  assert.ok(chat.reject);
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
  const chat: { resolve: ((turn: TurnView) => void) | null } = { resolve: null };
  const h = createHarness({
    startChat() {
      calls += 1;
      return new Promise<TurnView>((resolve) => {
        chat.resolve = resolve;
      });
    },
  });
  h.controller.loadSession(SESSION);
  h.emit({ type: 'snapshot', session: SESSION });
  const first = h.controller.send('one', context());
  const second = h.controller.send('two', context());
  await flush();
  assert.equal(calls, 1);
  assert.ok(chat.resolve);
  chat.resolve(RUNNING_TURN);
  await flush();
  h.emit({ type: 'turn', turn: RUNNING_TURN, messages: [{ role: 'user', content: 'one' }] });
  h.emit({ type: 'turn', turn: { ...RUNNING_TURN, state: 'completed' } });
  await Promise.all([first, second]);
});

test('switching sessions while a POST is in flight settles the old waiter', async () => {
  const chat: { resolve: ((turn: TurnView) => void) | null } = { resolve: null };
  const h = createHarness({
    startChat() {
      return new Promise<TurnView>((resolve) => {
        chat.resolve = resolve;
      });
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
  chat.resolve?.(RUNNING_TURN);
  await flush();
  assert.equal(h.current.items.length, 0);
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
