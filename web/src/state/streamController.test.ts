import test from 'node:test';
import assert from 'node:assert/strict';
import { createStreamController, type SendChatContext, type StreamController } from './streamController.ts';
import type {
  AgentEvent,
  CompactionEntry,
  ContextWindowUpdate,
  SessionDetail,
  TimelineState,
} from './types.ts';

const INTERRUPTED_TOOL_NOTE = '[Stream ended before the tool reported a result]';
const NOTHING_TO_COMPACT = 'Nothing to compact yet: send a message first.';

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

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

interface Turn extends SendChatContext {
  completions: number;
  beforeSends: number;
  windows: ContextWindowUpdate[];
}

function turn(overrides: Partial<SendChatContext> = {}): Turn {
  const ctx: Turn = {
    sessionId: 's1',
    maxSteps: 8,
    ensureSession: async () => 's1',
    onBeforeSend: () => {
      ctx.beforeSends += 1;
    },
    onContextWindow: (update) => {
      ctx.windows.push(update);
    },
    onComplete: async () => {
      ctx.completions += 1;
    },
    completions: 0,
    beforeSends: 0,
    windows: [],
  };
  return Object.assign(ctx, overrides);
}

interface ChatRequest {
  sessionId: string;
  message: string;
  signal: AbortSignal | undefined;
  timelineAtCall: TimelineState;
  emit: (event: AgentEvent) => void;
  end: () => void;
  fail: (reason: unknown) => void;
}

interface CompactRequest {
  sessionId: string;
  instructions: string | undefined;
  signal: AbortSignal | undefined;
  entry: Deferred<CompactionEntry>;
}

interface CancelRequest {
  sessionId: string;
  answer: Deferred<boolean>;
}

interface Harness {
  controller: StreamController;
  states: TimelineState[];
  streaming: boolean[];
  chat: ChatRequest[];
  compactions: CompactRequest[];
  cancels: CancelRequest[];
  clock: { now: number };
}

function harness(): Harness {
  const states: TimelineState[] = [];
  const streaming: boolean[] = [];
  const chat: ChatRequest[] = [];
  const compactions: CompactRequest[] = [];
  const cancels: CancelRequest[] = [];
  const clock = { now: 1000 };
  const controller = createStreamController({
    streamChat(sessionId, message, onEvent, signal) {
      const request = deferred<void>();
      chat.push({
        sessionId,
        message,
        signal,
        timelineAtCall: states[states.length - 1],
        emit: onEvent,
        end: () => request.resolve(),
        fail: (reason) => request.reject(reason),
      });
      return request.promise;
    },
    compactSession(sessionId, instructions, signal) {
      const entry = deferred<CompactionEntry>();
      signal?.addEventListener(
        'abort',
        () => entry.reject(new Error('The user aborted a request.')),
        { once: true },
      );
      compactions.push({ sessionId, instructions, signal, entry });
      return entry.promise;
    },
    cancelSession(sessionId) {
      const answer = deferred<boolean>();
      cancels.push({ sessionId, answer });
      return answer.promise;
    },
    commit: (state) => states.push(state),
    setStreaming: (value) => streaming.push(value),
    now: () => clock.now,
  });
  return { controller, states, streaming, chat, compactions, cancels, clock };
}

const COMPACTION: CompactionEntry = {
  id: 'c1',
  trigger: 'manual',
  first_kept_index: 1,
  at_message_index: 2,
  tokens_before: 42000,
  summary: 'summary text',
};

const detail = (id: string): SessionDetail => ({
  id,
  title: '',
  shell: 'auto',
  created_at: '',
  updated_at: '',
  context_window: 128000,
  messages: [{ role: 'user', content: `earlier in ${id}` }],
});

const last = (h: Harness): TimelineState => h.states[h.states.length - 1];

const errorTexts = (state: TimelineState): string[] =>
  state.items.flatMap((item) => (item.kind === 'error' ? [item.text] : []));

const kinds = (state: TimelineState): string[] => state.items.map((item) => item.kind);

const assertFinished = (h: Harness, ctx: Turn): void => {
  const state = last(h);
  assert.equal(state.runStatus, null, 'the run status is cleared');
  assert.equal(state.activeThinkingId, null, 'no thinking block stays open');
  assert.equal(state.activeAssistantId, null, 'no answer stays open');
  assert.equal(
    state.items.some((item) => item.kind === 'tool' && item.status === 'running'),
    false,
    'no tool stays running',
  );
  assert.deepEqual(h.streaming.slice(-2), [true, false], 'streaming is published on and then off');
  assert.equal(ctx.completions, 1, 'the turn completes exactly once');
};

async function failedUnderStop(h: Harness, stops: number): Promise<{ ctx: Turn; stops: Promise<void>[] }> {
  const ctx = turn();
  const run = h.controller.send('hello', ctx);
  const request = h.chat[0];
  request.emit({ type: 'reasoning_delta', text: 'plan' });
  const pending = Array.from({ length: stops }, () => h.controller.cancel('s1'));
  assert.deepEqual(
    h.cancels.map((cancel) => cancel.sessionId),
    Array.from({ length: stops }, () => 's1'),
    'every Stop posts to the session of the running turn',
  );
  h.clock.now = 1600;
  request.fail(new Error('HTTP 500: upstream failed'));
  await run;
  assert.deepEqual(errorTexts(last(h)), [], 'the failure stays swallowed while the Stop is pending');
  assert.deepEqual(kinds(last(h)), ['user', 'thinking']);
  const thinking = last(h).items[1];
  assert.ok(thinking.kind === 'thinking' && !thinking.active && thinking.endedAt === 1600, 'closed at the time of the failure');
  assertFinished(h, ctx);
  return { ctx, stops: pending };
}

test('send appends the user message before the request, applies the events in order, reports the context window, and finishes once', async () => {
  const h = harness();
  const ctx = turn();
  const run = h.controller.send('hello', ctx);
  assert.deepEqual(h.streaming, [true]);
  assert.equal(h.chat.length, 1);
  const request = h.chat[0];
  assert.equal(request.sessionId, 's1');
  assert.equal(request.message, 'hello');
  assert.ok(request.signal);
  assert.equal(request.signal.aborted, false);
  assert.deepEqual(request.timelineAtCall.items, [{ id: 'user-1', kind: 'user', text: 'hello' }]);
  assert.deepEqual(request.timelineAtCall.runStatus, { step: 1, maxSteps: 8, phase: 'model', startedAt: 1000 });
  assert.equal(ctx.beforeSends, 1);

  h.clock.now = 1001;
  request.emit({ type: 'step_start', step: 1, max_steps: 8 });
  h.clock.now = 1002;
  request.emit({ type: 'assistant_delta', text: 'Hi' });
  request.emit({ type: 'usage', context_tokens: 4321, context_window: 64000 });
  request.emit({ type: 'done' });
  h.clock.now = 1003;
  request.end();
  await run;

  assert.deepEqual(ctx.windows, [{ contextWindow: 64000, isDefault: false }]);
  assert.equal(last(h).contextTokens, 4321);
  assert.deepEqual(kinds(last(h)), ['user', 'assistant']);
  const answer = last(h).items[1];
  assert.ok(answer.kind === 'assistant' && answer.text === 'Hi' && !answer.streaming);
  assertFinished(h, ctx);
});

test('a send or a compaction that arrives while a run is streaming is ignored', async () => {
  const h = harness();
  const ctx = turn();
  const run = h.controller.send('first', ctx);
  const commits = h.states.length;
  const second = h.controller.send('second', ctx);
  const compaction = h.controller.compact(undefined, ctx);
  await flush();
  assert.equal(h.chat.length, 1, 'a send while streaming starts no request');
  assert.equal(h.compactions.length, 0, 'a compaction while streaming starts no request');
  assert.equal(h.states.length, commits, 'an ignored send commits nothing');
  assert.deepEqual(h.streaming, [true]);
  assert.equal(ctx.beforeSends, 1);
  await Promise.all([second, compaction]);
  h.chat[0].emit({ type: 'done' });
  h.chat[0].end();
  await run;
  assertFinished(h, ctx);
});

test('/compact compacts with the trimmed instructions and finishes; without a session it is refused before any request', async () => {
  const bare = harness();
  await bare.controller.send('/compact', turn({ sessionId: null }));
  assert.deepEqual(errorTexts(last(bare)), [NOTHING_TO_COMPACT]);
  const direct = bare.controller.compact('focus', turn({ sessionId: null }));
  await flush();
  assert.equal(bare.compactions.length, 0, 'a compaction needs a session');
  assert.equal(bare.chat.length, 0);
  assert.deepEqual(bare.streaming, []);
  await direct;
  assert.equal(bare.states.length, 1, 'only the error card was committed');

  const h = harness();
  const ctx = turn();
  const run = h.controller.send('/Compact   focus on tests  ', ctx);
  assert.equal(h.compactions.length, 1);
  assert.equal(h.compactions[0].sessionId, 's1');
  assert.equal(h.compactions[0].instructions, 'focus on tests');
  assert.ok(h.compactions[0].signal);
  assert.deepEqual(last(h).runStatus, { step: 1, maxSteps: 0, phase: 'compact', startedAt: 1000 });
  assert.equal(ctx.beforeSends, 0, 'a compaction is not a message');

  h.compactions[0].entry.resolve(COMPACTION);
  await run;
  assert.deepEqual(last(h).items, [
    {
      id: 'cmp-c1-1',
      kind: 'compaction',
      trigger: 'manual',
      tokensBefore: 42000,
      summary: 'summary text',
      readFiles: undefined,
      modifiedFiles: undefined,
    },
  ]);
  assert.equal(last(h).contextTokens, 0);
  assertFinished(h, ctx);
});

test('a failed manual compaction reports exactly one error card and finishes once', async () => {
  const h = harness();
  const ctx = turn();
  const run = h.controller.compact('focus', ctx);
  h.compactions[0].entry.reject(new Error('HTTP 500: compaction failed'));
  await run;
  assert.deepEqual(errorTexts(last(h)), ['HTTP 500: compaction failed']);
  assert.equal(last(h).contextTokens, 0, 'a failed compaction resets nothing');
  assertFinished(h, ctx);
});

test('a failed request closes the open blocks with the current time, reports exactly one error card, and finishes once', async () => {
  const h = harness();
  const ctx = turn();
  const run = h.controller.send('hello', ctx);
  const request = h.chat[0];
  request.emit({ type: 'reasoning_delta', text: 'plan' });
  h.clock.now = 1100;
  request.emit({ type: 'tool_call', tool_call_id: 'c1', tool_name: 'bash', arguments: '{}' });
  request.emit({ type: 'tool_output_delta', tool_call_id: 'c1', output: 'partial' });
  h.clock.now = 1500;
  request.fail(new Error('HTTP 500: upstream failed'));
  await run;
  const state = last(h);
  assert.deepEqual(errorTexts(state), ['HTTP 500: upstream failed']);
  assert.deepEqual(kinds(state), ['user', 'thinking', 'tool', 'error']);
  const thinking = state.items[1];
  const tool = state.items[2];
  assert.ok(thinking.kind === 'thinking' && !thinking.active && thinking.endedAt === 1100, 'closed when the tool was called');
  assert.ok(tool.kind === 'tool');
  assert.equal(tool.status, 'error');
  assert.equal(tool.output, `partial\n${INTERRUPTED_TOOL_NOTE}`);
  assertFinished(h, ctx);
});

test('a failure that arrives while a Stop is pending stays silent once the Stop is accepted', async () => {
  const h = harness();
  const { stops } = await failedUnderStop(h, 1);
  const before = last(h);
  h.cancels[0].answer.resolve(true);
  await stops[0];
  assert.equal(last(h), before, 'an accepted Stop commits nothing');
  assert.deepEqual(errorTexts(last(h)), []);
  assert.equal(h.chat[0].signal?.aborted, false, 'a chat run is stopped by the server, not by aborting its request');
});

test('a failure that arrives while a Stop is pending is reported once the Stop is rejected', async () => {
  const h = harness();
  const { stops } = await failedUnderStop(h, 1);
  const before = last(h);
  h.cancels[0].answer.reject(new Error('HTTP 500: cancel failed'));
  await stops[0];
  assert.deepEqual(errorTexts(last(h)), ['HTTP 500: upstream failed']);
  assert.deepEqual(last(h).items.slice(0, -1), before.items, 'only the card is appended');
  assert.equal(last(h).runStatus, null);
});

test('a failure that arrives while two Stops are pending stays swallowed until every Stop settles', async () => {
  const h = harness();
  const { stops } = await failedUnderStop(h, 2);
  h.cancels[0].answer.reject(new Error('HTTP 500: cancel failed'));
  await stops[0];
  assert.deepEqual(errorTexts(last(h)), [], 'one rejection while another Stop is pending keeps the card swallowed');
  h.cancels[1].answer.reject(new Error('HTTP 500: cancel failed'));
  await stops[1];
  assert.deepEqual(errorTexts(last(h)), ['HTTP 500: upstream failed'], 'the last rejection releases the card once');
  assert.equal(h.chat[0].signal?.aborted, false);

  const accepted = harness();
  const { stops: acceptedStops } = await failedUnderStop(accepted, 2);
  accepted.cancels[0].answer.reject(new Error('HTTP 500: cancel failed'));
  await acceptedStops[0];
  assert.deepEqual(errorTexts(last(accepted)), []);
  accepted.cancels[1].answer.resolve(true);
  await acceptedStops[1];
  assert.deepEqual(errorTexts(last(accepted)), [], 'an accepted Stop suppresses the swallowed failure');
  assert.equal(accepted.chat[0].signal?.aborted, false);
});

test('a Stop the server reports as not cancelled aborts the active request locally without recording it as accepted', async () => {
  const chat = harness();
  const chatCtx = turn();
  const chatRun = chat.controller.send('hello', chatCtx);
  const chatStop = chat.controller.cancel('s1');
  chat.cancels[0].answer.resolve(false);
  await chatStop;
  assert.equal(chat.chat[0].signal?.aborted, true, 'the chat request signal is aborted');
  chat.chat[0].fail(new Error('The user aborted a request.'));
  await chatRun;
  assert.deepEqual(errorTexts(last(chat)), [], 'the user-initiated abort shows no error card');
  assertFinished(chat, chatCtx);

  const compacting = harness();
  const compactCtx = turn();
  const compactRun = compacting.controller.compact('focus', compactCtx);
  const compactStop = compacting.controller.cancel('s1');
  compacting.cancels[0].answer.resolve(false);
  await compactStop;
  assert.equal(compacting.compactions[0].signal?.aborted, true, 'the compaction request signal is aborted');
  await compactRun;
  assert.deepEqual(errorTexts(last(compacting)), [], 'the aborted compaction shows no error card');
  assertFinished(compacting, compactCtx);
});

test('a Stop pressed after the run finished makes no request and commits nothing', async () => {
  const runs: Array<[string, (h: Harness, ctx: Turn) => Promise<void>, (h: Harness) => void]> = [
    [
      'after done',
      (h, ctx) => h.controller.send('hello', ctx),
      (h) => {
        h.chat[0].emit({ type: 'done' });
        h.chat[0].end();
      },
    ],
    [
      'after a failure',
      (h, ctx) => h.controller.send('hello', ctx),
      (h) => h.chat[0].fail(new Error('HTTP 500: upstream failed')),
    ],
    [
      'after a compaction',
      (h, ctx) => h.controller.compact(undefined, ctx),
      (h) => h.compactions[0].entry.resolve(COMPACTION),
    ],
  ];
  for (const [name, start, finish] of runs) {
    const h = harness();
    const ctx = turn();
    const run = start(h, ctx);
    finish(h);
    await run;
    assertFinished(h, ctx);
    const commits = h.states.length;
    const late = h.controller.cancel('s1');
    await flush();
    assert.equal(h.cancels.length, 0, `${name}: nothing is posted`);
    assert.equal(h.states.length, commits, `${name}: nothing is committed`);
    assert.deepEqual(h.streaming, [true, false], `${name}: streaming is untouched`);
    await late;
  }
});

test('a second Stop while the first is pending posts again, and a rejected duplicate after an accepted Stop changes nothing', async () => {
  const h = harness();
  const ctx = turn();
  const run = h.controller.send('hello', ctx);
  h.chat[0].emit({ type: 'assistant_delta', text: 'Hel' });
  const first = h.controller.cancel('s1');
  const second = h.controller.cancel('s1');
  assert.deepEqual(
    h.cancels.map((cancel) => cancel.sessionId),
    ['s1', 's1'],
  );
  h.cancels[0].answer.resolve(true);
  await first;
  assert.equal(h.chat[0].signal?.aborted, false, 'a chat request is left to the server');
  h.cancels[1].answer.reject(new Error('HTTP 409: run already active'));
  await second;
  assert.deepEqual(errorTexts(last(h)), []);

  h.chat[0].emit({ type: 'assistant_delta', text: 'lo' });
  h.chat[0].fail(new Error('run: context canceled'));
  await run;
  assert.deepEqual(errorTexts(last(h)), [], "the cancellation's own error stays silent");
  const answer = last(h).items[1];
  assert.ok(answer.kind === 'assistant' && answer.text === 'Hello' && !answer.streaming);
  assertFinished(h, ctx);
});

test('an old Stop that is accepted after a new run started aborts the old request only and leaves the new run alone', async () => {
  const h = harness();
  const compacting = h.controller.compact(undefined, turn());
  const stop = h.controller.cancel('s1');
  h.compactions[0].entry.reject(new Error('HTTP 500: compaction failed'));
  await compacting;
  assert.deepEqual(errorTexts(last(h)), [], 'the compaction failure is swallowed while the Stop is pending');

  const ctx = turn();
  const run = h.controller.send('next', ctx);
  const before = last(h);
  h.cancels[0].answer.resolve(true);
  await stop;
  assert.equal(last(h), before, 'the accepted Stop commits nothing onto the new run');
  assert.equal(h.chat[0].signal?.aborted, false, 'the new run keeps its request');
  assert.equal(h.compactions[0].signal?.aborted, true, 'the old compaction request is the one aborted');

  h.chat[0].fail(new Error('HTTP 500: upstream failed'));
  await run;
  assert.deepEqual(errorTexts(last(h)), ['HTTP 500: upstream failed'], 'the new run reports its own failure');
  assertFinished(h, ctx);
});

test('a rejected Stop drops the failure it swallowed once the user moved on: a newer run, a compaction, another session, or a reset', async () => {
  const moves: Array<[string, (h: Harness, ctx: Turn) => Promise<void>]> = [
    [
      'a newer run',
      async (h, ctx) => {
        const run = h.controller.send('second', ctx);
        h.chat[1].emit({ type: 'done' });
        h.chat[1].end();
        await run;
      },
    ],
    [
      'a manual compaction',
      async (h, ctx) => {
        const run = h.controller.compact(undefined, ctx);
        h.compactions[0].entry.resolve(COMPACTION);
        await run;
      },
    ],
    ['another session', async (h) => h.controller.loadSession(detail('b'))],
    ['a reset', async (h) => h.controller.reset()],
  ];
  for (const [name, moveOn] of moves) {
    const h = harness();
    const run = h.controller.send('first', turn());
    const stop = h.controller.cancel('s1');
    h.chat[0].emit({ type: 'reasoning_delta', text: 'plan' });
    h.chat[0].fail(new Error('HTTP 500: upstream failed'));
    await run;
    assert.deepEqual(errorTexts(last(h)), []);

    await moveOn(h, turn());
    const before = last(h);
    const commits = h.states.length;
    h.cancels[0].answer.reject(new Error('HTTP 500: cancel failed'));
    await stop;
    assert.equal(last(h), before, `${name}: the swallowed failure is not released into it`);
    assert.deepEqual(errorTexts(last(h)), [], `${name}: no card lands on it`);
    assert.equal(h.states.length, commits, `${name}: the rejection commits nothing`);
  }
});

test('a rejected Stop drops the swallowed failure while a newer run is still streaming', async () => {
  const starts: Array<[string, (h: Harness, ctx: Turn) => void, (h: Harness) => void]> = [
    [
      'a newer message',
      (h, ctx) => {
        h.controller.send('second', ctx);
      },
      (h) => {
        h.chat[1].emit({ type: 'done' });
        h.chat[1].end();
      },
    ],
    [
      'a manual compaction',
      (h, ctx) => {
        h.controller.compact(undefined, ctx);
      },
      (h) => h.compactions[0].entry.resolve(COMPACTION),
    ],
  ];
  for (const [name, start, finish] of starts) {
    const h = harness();
    const run = h.controller.send('first', turn());
    const stop = h.controller.cancel('s1');
    h.chat[0].emit({ type: 'reasoning_delta', text: 'plan' });
    h.chat[0].fail(new Error('HTTP 500: upstream failed'));
    await run;
    assert.deepEqual(errorTexts(last(h)), []);

    start(h, turn());
    if (h.chat.length > 1) h.chat[1].emit({ type: 'reasoning_delta', text: 'new plan' });
    const before = last(h);
    assert.deepEqual(h.streaming, [true, false, true], `${name}: the newer run is streaming`);
    h.cancels[0].answer.reject(new Error('HTTP 500: cancel failed'));
    await stop;
    assert.equal(last(h), before, `${name}: the card is not appended to the newer run`);
    assert.deepEqual(errorTexts(last(h)), []);

    finish(h);
    await flush();
    assert.deepEqual(errorTexts(last(h)), []);
    assert.deepEqual(h.streaming, [true, false, true, false]);
  }
});

test('after loadSession or reset, late events, failures, and compaction results from an old stream are dropped while streaming ends and completion runs', async () => {
  const moves: Array<[string, (h: Harness) => void]> = [
    ['loadSession', (h) => h.controller.loadSession(detail('b'))],
    ['reset', (h) => h.controller.reset()],
  ];
  for (const [name, moveOn] of moves) {
    const h = harness();
    const ctx = turn();
    const run = h.controller.send('first', ctx);
    const request = h.chat[0];
    request.emit({ type: 'reasoning_delta', text: 'plan' });
    moveOn(h);
    const loaded = last(h);
    const commits = h.states.length;
    request.emit({ type: 'assistant_delta', text: 'late' });
    request.emit({ type: 'usage', context_tokens: 99, context_window: 64000 });
    request.emit({ type: 'error', error: 'late error' });
    request.emit({ type: 'done' });
    request.fail(new Error('HTTP 500: upstream failed'));
    await run;
    assert.equal(last(h), loaded, `${name}: the new timeline is untouched`);
    assert.equal(h.states.length, commits, `${name}: nothing is committed`);
    assert.deepEqual(errorTexts(last(h)), []);
    assert.deepEqual(ctx.windows, []);
    assertFinished(h, ctx);
  }
  for (const [name, moveOn] of moves) {
    const h = harness();
    const ctx = turn();
    const run = h.controller.compact('focus', ctx);
    moveOn(h);
    const loaded = last(h);
    const commits = h.states.length;
    h.compactions[0].entry.resolve(COMPACTION);
    await run;
    assert.equal(last(h), loaded, `${name}: a stale compaction card is dropped`);
    assert.equal(h.states.length, commits, `${name}: nothing is committed`);
    assertFinished(h, ctx);
  }
});

test('an accepted Stop aborts a manual compaction locally but leaves a chat request to the server', async () => {
  const compacting = harness();
  const compactCtx = turn();
  const compaction = compacting.controller.compact('focus', compactCtx);
  const compactStop = compacting.controller.cancel('s1');
  compacting.cancels[0].answer.resolve(true);
  await compactStop;
  assert.equal(compacting.compactions[0].signal?.aborted, true, 'the compaction request is aborted');
  await compaction;
  assert.deepEqual(compacting.compactions[0].instructions, 'focus');
  assert.deepEqual(last(compacting).items, [], 'the aborted compaction appends no card');
  assertFinished(compacting, compactCtx);

  const h = harness();
  const ctx = turn();
  const run = h.controller.send('hello', ctx);
  const stop = h.controller.cancel('s1');
  h.cancels[0].answer.resolve(true);
  await stop;
  assert.equal(h.chat[0].signal?.aborted, false, 'the chat request is not aborted');
  h.chat[0].emit({ type: 'assistant_delta', text: 'partial' });
  h.chat[0].fail(new Error('run: context canceled'));
  await run;
  assert.deepEqual(errorTexts(last(h)), []);
  const answer = last(h).items[1];
  assert.ok(answer.kind === 'assistant' && answer.text === 'partial' && !answer.streaming);
  assertFinished(h, ctx);
});

test('once a terminal event was applied, later events and a transport break of the same request change nothing', async () => {
  const terminals: Array<[AgentEvent, string[]]> = [
    [{ type: 'error', error: 'upstream failed' }, ['upstream failed']],
    [{ type: 'done' }, []],
  ];
  for (const [terminal, expected] of terminals) {
    const h = harness();
    const ctx = turn();
    const run = h.controller.send('hello', ctx);
    const request = h.chat[0];
    request.emit({ type: 'assistant_delta', text: 'part' });
    request.emit(terminal);
    assert.deepEqual(errorTexts(last(h)), expected);
    assert.equal(last(h).activeAssistantId, null);

    request.emit({ type: 'assistant_delta', text: 'late' });
    request.emit({ type: 'usage', context_tokens: 99, context_window: 64000 });
    request.emit({ type: 'error', error: 'late error' });
    h.clock.now = 2000;
    request.fail(new Error('Stream closed before the run finished'));
    await run;
    assert.deepEqual(errorTexts(last(h)), expected, 'no second card');
    const answer = last(h).items[1];
    assert.ok(answer.kind === 'assistant' && answer.text === 'part', 'the late delta is ignored');
    assert.equal(last(h).contextTokens, 0, 'the late usage is ignored');
    assert.deepEqual(ctx.windows, [], 'the late context window is not reported');
    assertFinished(h, ctx);
  }
});

test('when a terminal error event and a transport break both arrive under a pending Stop, a rejected Stop releases the first failure only', async () => {
  const h = harness();
  const ctx = turn();
  const run = h.controller.send('hello', ctx);
  const stop = h.controller.cancel('s1');
  h.chat[0].emit({ type: 'error', error: 'The user aborted a request.' });
  h.chat[0].fail(new Error('Stream closed before the run finished'));
  await run;
  assert.deepEqual(errorTexts(last(h)), []);
  h.cancels[0].answer.reject(new Error('HTTP 500: cancel failed'));
  await stop;
  assert.deepEqual(errorTexts(last(h)), ['The user aborted a request.']);
});

test('a Stop pressed while the session for a new message is still being created cancels the send before any request', async () => {
  const h = harness();
  const session = deferred<string>();
  const ctx = turn({ sessionId: null, ensureSession: () => session.promise });
  const run = h.controller.send('hello', ctx);
  assert.deepEqual(h.streaming, [true]);
  assert.equal(h.chat.length, 0);
  assert.equal(h.states.length, 0, 'nothing is committed before the session exists');

  const local = h.controller.cancel(null);
  await flush();
  assert.equal(h.cancels.length, 0, 'nothing reached the server, so nothing is posted');
  await local;
  session.resolve('s1');
  await flush();
  assert.equal(h.chat.length, 0, 'no request is made');
  await run;
  assert.equal(ctx.beforeSends, 0);
  assert.ok(h.states.every((state) => state.items.length === 0), 'nothing is appended');
  assert.equal(last(h).runStatus, null);
  assert.deepEqual(h.streaming, [true, false], 'streaming ends');
  assert.equal(ctx.completions, 1, 'the turn completes so the created session is listed');
});

test('a Stop posted while the session is being created is honoured once the creation answers, even before the Stop is answered', async () => {
  const h = harness();
  const session = deferred<string>();
  const ctx = turn({ sessionId: null, ensureSession: () => session.promise });
  const run = h.controller.send('hello', ctx);
  const stop = h.controller.cancel('s1');
  assert.equal(h.cancels.length, 1);
  session.resolve('s1');
  await flush();
  assert.equal(h.chat.length, 0, 'no request is made while the Stop is unanswered');
  await run;
  assert.deepEqual(last(h).items, []);
  assert.deepEqual(h.streaming, [true, false]);
  assert.equal(ctx.completions, 1);

  h.cancels[0].answer.reject(new Error('HTTP 500: cancel failed'));
  await stop;
  assert.deepEqual(last(h).items, [], 'the rejected Stop has nothing to release');
  assert.equal(last(h).runStatus, null);
});

test('without a Stop the send proceeds to the session that ensureSession created, and a failed creation reports its error', async () => {
  const h = harness();
  const proceeding = turn({ sessionId: null, ensureSession: async () => 'created' });
  const run = h.controller.send('hello', proceeding);
  await flush();
  assert.equal(h.chat[0].sessionId, 'created');
  h.chat[0].emit({ type: 'done' });
  h.chat[0].end();
  await run;
  assertFinished(h, proceeding);

  const failing = turn({
    sessionId: null,
    ensureSession: async () => {
      throw new Error('HTTP 500: disk full');
    },
  });
  const failed = h.controller.send('hello', failing);
  await flush();
  assert.deepEqual(errorTexts(last(h)), ['HTTP 500: disk full']);
  assert.equal(h.chat.length, 1, 'no request follows a failed creation');
  await failed;
  assert.equal(failing.beforeSends, 0, 'the message is never sent');
  assert.equal(failing.completions, 0, 'a send that never started completes no turn');
  assert.deepEqual(h.streaming.slice(-2), [true, false]);
  const commits = h.states.length;
  const late = h.controller.cancel('created');
  await flush();
  assert.equal(h.cancels.length, 0, 'no run is left for a later Stop');
  assert.equal(h.states.length, commits);
  await late;
});

test('syncSession replaces the loaded session timeline when idle and ignores active streams, other sessions, and reset controllers', async () => {
  const h = harness();
  h.controller.loadSession(detail('a'));
  const commitsBeforeSync = h.states.length;
  h.controller.syncSession({
    ...detail('a'),
    status: 'running',
    messages: [
      { role: 'user', content: 'earlier in a' },
      {
        kind: 'subagent_result',
        subagent_result: {
          task_id: 'c1',
          agent: 'general',
          title: 'Child',
          status: 'completed',
          content: 'Done',
          output_bytes: 4,
        },
      },
    ],
  });
  assert.equal(h.states.length, commitsBeforeSync + 1);
  assert.deepEqual(
    last(h).items.map((item) => item.kind),
    ['user', 'notification'],
  );
  assert.deepEqual(h.streaming, []);

  const ctx = turn();
  const run = h.controller.send('more', ctx);
  const duringStream = h.states.length;
  h.controller.syncSession(detail('a'));
  assert.equal(h.states.length, duringStream, 'a local stream owns the timeline');
  h.chat[0].emit({ type: 'done' });
  h.chat[0].end();
  await run;

  h.controller.loadSession(detail('b'));
  const loadedB = last(h);
  h.controller.syncSession(detail('a'));
  assert.equal(last(h), loadedB, 'another session is ignored');

  h.controller.reset();
  const resetState = last(h);
  h.controller.syncSession(detail('a'));
  assert.equal(last(h), resetState, 'a reset controller has no loaded session');

  h.controller.loadSession(detail('b'));
  h.controller.syncSession({
    ...detail('b'),
    messages: [{ role: 'user', content: 'synced b' }],
  });
  assert.deepEqual(last(h).items, [{ id: 'user-r-1', kind: 'user', text: 'synced b' }]);

  const created = harness();
  const createdRun = created.controller.send(
    'hello',
    turn({ sessionId: null, ensureSession: async () => 'created' }),
  );
  await flush();
  created.chat[0].emit({ type: 'done' });
  created.chat[0].end();
  await createdRun;
  created.controller.syncSession({
    ...detail('created'),
    messages: [{ role: 'user', content: 'from poll' }],
  });
  assert.deepEqual(last(created).items, [{ id: 'user-r-1', kind: 'user', text: 'from poll' }]);
});

test('loadSession and reset replace the timeline, and dispose aborts the active request and drops its late failure', async () => {
  const h = harness();
  h.controller.loadSession(detail('b'));
  assert.deepEqual(last(h).items, [{ id: 'user-r-1', kind: 'user', text: 'earlier in b' }]);
  const ctx = turn();
  const run = h.controller.send('hello', ctx);
  assert.deepEqual(kinds(last(h)), ['user', 'user']);
  h.controller.reset();
  assert.deepEqual(last(h).items, []);
  h.controller.dispose();
  assert.equal(h.chat[0].signal?.aborted, true);
  h.chat[0].fail(new Error('The user aborted a request.'));
  await run;
  assert.deepEqual(errorTexts(last(h)), [], 'a disposed request does not report its failure');
  assert.deepEqual(last(h).items, [], 'the reset timeline stays unchanged');
});
