import test from 'node:test';
import assert from 'node:assert/strict';
import {
  appendErrorMessage,
  createInitialTimelineState,
  createTimelineFromSession,
  finalizeStream,
  reduceAgentEvent,
  setRunStatus,
} from './timeline.ts';
import { failureText } from './timelineItems.ts';
import { formatTokensCompact } from './contextMetrics.ts';
import { appendTurnInputs, runStatusFromTurn } from './recordProjection.ts';
import type {
  AgentEvent,
  ClosedThinkingItem,
  CompactionEntry,
  StoredMessage,
  TimelineItem,
} from './types.ts';

const INTERRUPTED_TOOL_NOTE = '[Stream ended before the tool reported a result]';
const TOOL_NEVER_RAN_NOTE = '[Interrupted before the tool ran]';
const LIVE_OUTPUT_TAIL_CHARS = 50 * 1024;

const thinkingBlocks = (items: TimelineItem[]): ClosedThinkingItem[] =>
  items.flatMap((item) => (item.kind === 'thinking' && !item.active ? [item] : []));

const stamp = (seconds: number): string => new Date(seconds * 1000).toISOString();

const restoredItems = (
  messages: StoredMessage[],
  compactions: CompactionEntry[] = [],
  now?: number,
  running?: boolean,
): TimelineItem[] => createTimelineFromSession(messages, compactions, now, running).items;

test('initial state and error helpers stay immutable while recording failures', () => {
  const initial = createInitialTimelineState();
  assert.deepEqual(initial.items, []);
  assert.equal(initial.runStatus, null);
  assert.equal(initial.contextTokens, 0);

  const failed = appendErrorMessage(initial, 'something failed');
  assert.equal(initial.items.length, 0);
  assert.equal(failed.items.length, 1);
  const item = failed.items[0];
  assert.equal(item.kind, 'error');
  if (item.kind === 'error') assert.equal(item.text, 'something failed');
  assert.ok(item.id.length > 0);
  assert.equal(setRunStatus(failed, null).runStatus, null);

  assert.equal(failureText('HTTP 500: upstream failed'), 'HTTP 500: upstream failed');
  assert.equal(failureText(undefined), 'Unknown error');
  assert.equal(failureText(''), 'Unknown error');
});

test('step_start initializes, increments, preserves startedAt, closes active blocks, and clears toolName', () => {
  let state = createInitialTimelineState();

  state = reduceAgentEvent(state, { type: 'step_start' }, { now: 100, defaultMaxSteps: 8 }).state;
  assert.deepEqual(state.runStatus, { step: 1, maxSteps: 8, phase: 'model', startedAt: 100 });

  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'think' }, { now: 110 }).state;
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'ans' }, { now: 120 }).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'tc1', tool_name: 'read' },
    { now: 130 },
  ).state;
  assert.equal(state.runStatus?.phase, 'tool');
  assert.equal(state.runStatus?.toolName, 'read');

  state = reduceAgentEvent(state, { type: 'step_start' }, { now: 200, defaultMaxSteps: 8 }).state;
  assert.deepEqual(state.runStatus, { step: 2, maxSteps: 8, phase: 'model', startedAt: 100 });
  assert.equal(state.runStatus?.toolName, undefined);

  state = reduceAgentEvent(
    state,
    { type: 'step_start', step: 5, max_steps: 20 },
    { now: 300, defaultMaxSteps: 8 },
  ).state;
  assert.deepEqual(state.runStatus, { step: 5, maxSteps: 20, phase: 'model', startedAt: 100 });
});

test('reasoning_delta and assistant_delta handle empty chunks, streaming appends, and closing thinking', () => {
  let state = createInitialTimelineState();

  const noopR = reduceAgentEvent(state, { type: 'reasoning_delta', text: '' }, { now: 10 });
  assert.equal(noopR.state, state);

  const noopA = reduceAgentEvent(state, { type: 'assistant_delta', text: '' }, { now: 10 });
  assert.equal(noopA.state, state);

  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'part 1 ' }, { now: 100 }).state;
  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'part 2' }, { now: 150 }).state;
  assert.equal(state.items.length, 1);
  const thinking = state.items[0];
  assert.ok(thinking.kind === 'thinking');
  assert.equal(thinking.text, 'part 1 part 2');
  assert.equal(thinking.active, true);
  assert.equal(thinking.startedAt, 100);

  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'Hello ' }, { now: 200 }).state;
  assert.equal(state.items.length, 2);
  const closed = state.items[0];
  assert.ok(closed.kind === 'thinking' && !closed.active);
  assert.equal(closed.endedAt, 200);
  const assistant = state.items[1];
  assert.ok(assistant.kind === 'assistant');
  assert.equal(assistant.text, 'Hello ');
  assert.equal(assistant.streaming, true);

  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'world' }, { now: 250 }).state;
  assert.equal(state.items.length, 2);
  const updated = state.items[1];
  assert.ok(updated.kind === 'assistant');
  assert.equal(updated.text, 'Hello world');
  assert.equal(updated.streaming, true);
  assert.equal(updated.id, assistant.id);
});

test('finalizeStream is a reference no-op when idle, keeps runStatus, and interrupts running tools', () => {
  const initial = createInitialTimelineState();
  assert.equal(finalizeStream(initial, 500), initial);

  let state = reduceAgentEvent(initial, { type: 'step_start' }, { now: 100, defaultMaxSteps: 5 }).state;
  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'hmm' }, { now: 110 }).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'call-1', tool_name: 'bash', arguments: '{"command":"ls"}' },
    { now: 120 },
  ).state;
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'working' }, { now: 130 }).state;

  const finalized = finalizeStream(state, 300);
  assert.deepEqual(finalized.runStatus, {
    step: 1,
    maxSteps: 5,
    phase: 'tool',
    toolName: 'bash',
    startedAt: 100,
  });

  const tool = finalized.items.find((item) => item.kind === 'tool');
  assert.ok(tool && tool.kind === 'tool');
  assert.equal(tool.status, 'error');
  assert.equal(tool.output, INTERRUPTED_TOOL_NOTE);

  const assistant = finalized.items.find((item) => item.kind === 'assistant');
  assert.ok(assistant && assistant.kind === 'assistant');
  assert.equal(assistant.streaming, false);

  const thinking = finalized.items.find((item) => item.kind === 'thinking');
  assert.ok(thinking && thinking.kind === 'thinking' && !thinking.active);
  assert.equal(thinking.endedAt, 120);

  assert.equal(finalizeStream(finalized, 400), finalized);
});

test('finalizeStream keeps captured output when it interrupts a running tool', () => {
  let state = createInitialTimelineState();
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c9', tool_name: 'bash', arguments: '{}' },
    { now: 10 },
  ).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'c9', output: 'partial output' },
    { now: 11 },
  ).state;
  const finalized = finalizeStream(state, 12);
  const tool = finalized.items.find((item) => item.kind === 'tool');
  assert.ok(tool && tool.kind === 'tool');
  assert.equal(tool.status, 'error');
  assert.equal(tool.output, `partial output\n${INTERRUPTED_TOOL_NOTE}`);
});

test('tool_call, tool_output_delta, and tool_result match calls, cap live tails, and update status and duration', () => {
  let state = createInitialTimelineState();

  state = reduceAgentEvent(state, { type: 'tool_call' }, { now: 100, defaultMaxSteps: 4 }).state;
  assert.equal(state.items.length, 1);
  const fallbackTool = state.items[0];
  assert.equal(fallbackTool.kind, 'tool');
  if (fallbackTool.kind === 'tool') {
    assert.ok(fallbackTool.toolCallId.length > 0);
    assert.equal(fallbackTool.toolName, 'tool');
    assert.equal(fallbackTool.arguments, '{}');
    assert.equal(fallbackTool.status, 'running');
  }

  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c-big', tool_name: 'bash', arguments: '{"command":"cat"}' },
    { now: 200 },
  ).state;
  const bigCall = state.items[1];
  assert.ok(bigCall.kind === 'tool');
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c-big', tool_name: 'rg', arguments: '{"pattern":"x"}' },
    { now: 205 },
  ).state;
  assert.equal(state.items.length, 2);
  const updatedCall = state.items[1];
  assert.ok(updatedCall.kind === 'tool');
  assert.equal(updatedCall.id, bigCall.id);
  assert.equal(updatedCall.toolName, 'rg');
  assert.equal(updatedCall.arguments, '{"pattern":"x"}');

  const ignoredUnknown = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'unknown', output: 'abc' },
    { now: 210 },
  );
  assert.equal(ignoredUnknown.state, state);

  const ignoredProto = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'toString', output: 'abc' },
    { now: 210 },
  );
  assert.equal(ignoredProto.state, state);

  const ignoredEmpty = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'c-big', output: '' },
    { now: 210 },
  );
  assert.equal(ignoredEmpty.state, state);

  const chunkA = 'A'.repeat(LIVE_OUTPUT_TAIL_CHARS - 10);
  const chunkB = 'B'.repeat(25);
  state = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'c-big', output: chunkA },
    { now: 220 },
  ).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'c-big', output: chunkB },
    { now: 230 },
  ).state;

  const streamedTool = state.items[1];
  assert.equal(streamedTool.kind, 'tool');
  if (streamedTool.kind === 'tool') {
    assert.equal(streamedTool.output.length, LIVE_OUTPUT_TAIL_CHARS);
    assert.equal(
      streamedTool.output,
      'A'.repeat(LIVE_OUTPUT_TAIL_CHARS - 25) + 'B'.repeat(25),
    );
  }

  const fullResult = 'R'.repeat(LIVE_OUTPUT_TAIL_CHARS + 100);
  state = reduceAgentEvent(
    state,
    {
      type: 'tool_result',
      tool_call_id: 'c-big',
      output: fullResult,
      is_error: false,
      duration_ms: 42,
    },
    { now: 240 },
  ).state;

  const completedTool = state.items[1];
  assert.equal(completedTool.kind, 'tool');
  if (completedTool.kind === 'tool') {
    assert.equal(completedTool.status, 'ok');
    assert.equal(completedTool.output.length, LIVE_OUTPUT_TAIL_CHARS + 100);
    assert.equal(completedTool.durationMs, 42);
  }

  state = reduceAgentEvent(
    state,
    {
      type: 'tool_result',
      tool_call_id: fallbackTool.kind === 'tool' ? fallbackTool.toolCallId : '',
      output: 'boom',
      is_error: true,
      duration_ms: 7,
    },
    { now: 250 },
  ).state;
  const errTool = state.items[0];
  assert.equal(errTool.kind, 'tool');
  if (errTool.kind === 'tool') {
    assert.equal(errTool.status, 'error');
    assert.equal(errTool.output, 'boom');
    assert.equal(errTool.durationMs, 7);
  }

  const ignoredResult = reduceAgentEvent(
    state,
    { type: 'tool_result', tool_call_id: 'constructor', output: 'x' },
    { now: 260 },
  );
  assert.equal(ignoredResult.state, state);
});

test('usage event handles context_tokens precedence, totals, zero non-overwrite, and contextWindowUpdate', () => {
  let state = createInitialTimelineState();

  const r1 = reduceAgentEvent(state, {
    type: 'usage',
    context_tokens: 5000,
    usage: { total_tokens: 9000, prompt_tokens: 4000, completion_tokens: 5000 },
    context_window: 200000,
    context_window_default: false,
  });
  state = r1.state;
  assert.equal(state.contextTokens, 5000);
  assert.deepEqual(r1.contextWindowUpdate, { contextWindow: 200000, isDefault: false });

  const r2 = reduceAgentEvent(state, {
    type: 'usage',
    usage: { prompt_tokens: 3000, completion_tokens: 1200 },
    context_window: 128000,
    context_window_default: true,
  });
  state = r2.state;
  assert.equal(state.contextTokens, 4200);
  assert.deepEqual(r2.contextWindowUpdate, { contextWindow: 128000, isDefault: true });

  const r3 = reduceAgentEvent(state, {
    type: 'usage',
    usage: { total_tokens: 6000, prompt_tokens: 1000, completion_tokens: 2000 },
  });
  state = r3.state;
  assert.equal(state.contextTokens, 6000);

  const r4 = reduceAgentEvent(state, {
    type: 'usage',
    context_tokens: 0,
    usage: { total_tokens: 0, prompt_tokens: 0, completion_tokens: 0 },
    context_window: 0,
  });
  assert.equal(r4.state, state);
  assert.equal(r4.state.contextTokens, 6000);
  assert.equal(r4.contextWindowUpdate, undefined);
});

test('compaction_start, compaction_end, error, and done events update timeline accurately', () => {
  let state = createInitialTimelineState();

  const endWhenNull = reduceAgentEvent(state, { type: 'compaction_end' }, { now: 50 }).state;
  assert.equal(endWhenNull.runStatus, null);

  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'partial' }, { now: 100 }).state;
  state = reduceAgentEvent(
    state,
    { type: 'compaction_start' },
    { now: 150, defaultMaxSteps: 10 },
  ).state;
  const activeAssistant = state.items.find((item) => item.kind === 'assistant');
  assert.ok(activeAssistant && activeAssistant.kind === 'assistant' && !activeAssistant.streaming);
  assert.deepEqual(state.runStatus, { step: 1, maxSteps: 10, phase: 'compact', startedAt: 150 });

  state = reduceAgentEvent(state, { type: 'usage', context_tokens: 1234 }, { now: 180 }).state;
  assert.equal(state.contextTokens, 1234);
  const compaction: CompactionEntry = {
    id: 'cmp1',
    trigger: 'auto',
    first_kept_index: 1,
    at_message_index: 3,
    tokens_before: 100000,
    summary: 'compacted summary',
  };
  state = reduceAgentEvent(state, { type: 'compaction_end', compaction }, { now: 200 }).state;
  assert.equal(state.items.length, 2);
  const compactionItem = state.items[1];
  assert.ok(compactionItem.kind === 'compaction');
  assert.equal(compactionItem.trigger, 'auto');
  assert.equal(compactionItem.tokensBefore, 100000);
  assert.equal(compactionItem.summary, 'compacted summary');
  assert.equal(state.contextTokens, 0);
  state = reduceAgentEvent(state, { type: 'compaction_end', compaction }, { now: 210 }).state;
  assert.equal(state.items.length, 2);
  assert.equal(state.items[1].id, compactionItem.id);
  assert.deepEqual(state.runStatus, {
    step: 1,
    maxSteps: 10,
    phase: 'model',
    toolName: undefined,
    startedAt: 150,
  });

  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'more' }, { now: 210 }).state;
  state = reduceAgentEvent(state, { type: 'error' }, { now: 220 }).state;
  const activeThinking = state.items.find((item) => item.kind === 'thinking');
  assert.ok(activeThinking && activeThinking.kind === 'thinking' && !activeThinking.active);
  const lastError = state.items[state.items.length - 1];
  assert.equal(lastError.kind, 'error');
  if (lastError.kind === 'error') assert.equal(lastError.text, 'Unknown error');

  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'final' }, { now: 230 }).state;
  state = reduceAgentEvent(state, { type: 'done' }, { now: 240 }).state;
  const lastItem = state.items[state.items.length - 1];
  assert.equal(lastItem.kind, 'assistant');
  if (lastItem.kind === 'assistant') assert.equal(lastItem.streaming, false);
});

test('createTimelineFromSession restores order, compaction clamping, defaults, usage, and unique IDs', () => {
  const messages: StoredMessage[] = [
    { role: 'system', content: 'sys prompt' },
    { role: 'user', content: 'inspect', ts: '2026-01-01T00:00:00Z' },
    {
      role: 'assistant',
      reasoning: 'thinking...',
      content: 'running tools',
      tool_calls: [{ id: 'tc-1', name: 'read', arguments: '{"path":"a.go"}' }],
      usage: { total_tokens: 3456 },
      ts: 'not-a-date',
    },
    {
      role: 'tool',
      tool_call_id: 'tc-1',
      content: 'file content',
      is_error: false,
      duration_ms: 19,
    },
    {
      role: 'tool',
      tool_call_id: 'tc-orphan',
      tool_name: 'bash',
      content: 'failed',
      is_error: true,
      duration_ms: 5,
    },
  ];
  const compactions: CompactionEntry[] = [
    {
      id: 'neg',
      trigger: 'auto',
      first_kept_index: 0,
      at_message_index: -5,
      tokens_before: 1000,
      summary: 'before all',
    },
    {
      id: 'zero',
      trigger: 'manual',
      first_kept_index: 0,
      at_message_index: 0,
      tokens_before: 2000,
      summary: 'also at 0',
    },
    {
      id: 'mid',
      trigger: 'overflow',
      first_kept_index: 2,
      at_message_index: 3,
      tokens_before: 3000,
      summary: 'middle',
    },
    {
      id: 'end',
      trigger: 'auto',
      first_kept_index: 4,
      at_message_index: 99,
      tokens_before: 4000,
      summary: 'after all',
    },
  ];

  const firstState = createTimelineFromSession(messages, compactions, 9999);
  const secondState = createTimelineFromSession(messages, compactions, 9999);
  assert.deepEqual(firstState, secondState);
  const first = firstState.items;
  const firstIds = first.map((item) => item.id);
  assert.equal(new Set(firstIds).size, firstIds.length);

  assert.deepEqual(
    first.map((item) => item.kind),
    ['compaction', 'compaction', 'user', 'thinking', 'assistant', 'tool', 'compaction', 'tool', 'compaction'],
  );
  const compactionSummaries = first.flatMap((item) =>
    item.kind === 'compaction' ? [item.summary] : [],
  );
  assert.deepEqual(compactionSummaries, ['before all', 'also at 0', 'middle', 'after all']);

  const thinking = first[3];
  assert.equal(thinking.kind, 'thinking');
  if (thinking.kind === 'thinking') {
    assert.equal(thinking.active, false);
    assert.equal(thinking.startedAt, Date.parse('2026-01-01T00:00:00Z'));
    assert.equal(thinking.endedAt, thinking.startedAt);
  }

  const matchedTool = first[5];
  assert.equal(matchedTool.kind, 'tool');
  if (matchedTool.kind === 'tool') {
    assert.equal(matchedTool.output, 'file content');
    assert.equal(matchedTool.status, 'ok');
    assert.equal(matchedTool.durationMs, 19);
  }

  const orphanTool = first[7];
  assert.equal(orphanTool.kind, 'tool');
  if (orphanTool.kind === 'tool') {
    assert.equal(orphanTool.toolCallId, 'tc-orphan');
    assert.equal(orphanTool.toolName, 'bash');
    assert.equal(orphanTool.arguments, '{}');
    assert.equal(orphanTool.output, 'failed');
    assert.equal(orphanTool.status, 'error');
    assert.equal(orphanTool.durationMs, 5);
  }

  assert.equal(firstState.contextTokens, 0);
  const afterLive = appendTurnInputs(firstState, [{ role: 'user', content: 'follow up' }]);
  const ids = afterLive.items.map((item) => item.id);
  assert.equal(new Set(ids).size, ids.length);

  const defaultCompaction = createTimelineFromSession(
    [],
    [{ id: '', trigger: '', first_kept_index: 0, at_message_index: 0, tokens_before: 0, summary: '' }],
    1,
  ).items[0];
  assert.equal(defaultCompaction.kind, 'compaction');
  if (defaultCompaction.kind === 'compaction') {
    assert.equal(defaultCompaction.trigger, 'manual');
    assert.equal(defaultCompaction.tokensBefore, 0);
    assert.equal(defaultCompaction.summary, '');
    assert.equal(defaultCompaction.readFiles, undefined);
    assert.equal(defaultCompaction.modifiedFiles, undefined);
  }
});

test('restored context tokens use the latest effective usage and reset after compaction', () => {
  const messages: StoredMessage[] = [
    { role: 'assistant', usage: { prompt_tokens: 100, completion_tokens: 50 } },
    { role: 'assistant', usage: { total_tokens: 0, prompt_tokens: 0, completion_tokens: 0 } },
    { role: 'user', content: 'next' },
  ];
  assert.equal(createTimelineFromSession(messages, [], 9999).contextTokens, 150);
  assert.equal(createTimelineFromSession([{ role: 'user', content: 'hi' }], [], 9999).contextTokens, 0);
  const compacted: CompactionEntry[] = [
    { id: 'c1', trigger: 'auto', first_kept_index: 2, at_message_index: 2, tokens_before: 150, summary: 's' },
  ];
  assert.equal(createTimelineFromSession(messages, compacted, 9999).contextTokens, 0);
  const afterCompaction: StoredMessage[] = [
    ...messages,
    { role: 'assistant', content: 'fresh', usage: { total_tokens: 40 } },
  ];
  assert.equal(createTimelineFromSession(afterCompaction, compacted, 9999).contextTokens, 40);
  assert.equal(
    createTimelineFromSession(
      [
        {
          role: 'assistant',
          usage: { total_tokens: 3456, prompt_tokens: 100, completion_tokens: 50 },
        },
      ],
      [],
      9999,
    ).contextTokens,
    3456,
  );
});

test('restored thinking blocks are bounded by the nearest transcript timestamps and never by the clock', () => {
  const messages: StoredMessage[] = [
    { role: 'user', content: 'run it', ts: stamp(100) },
    {
      role: 'assistant',
      reasoning: 'planning',
      content: 'running',
      tool_calls: [{ id: 'tc-1', name: 'bash', arguments: '{"command":"echo smoke"}' }],
      ts: stamp(103.5),
    },
    {
      role: 'tool',
      tool_call_id: 'tc-1',
      tool_name: 'bash',
      content: 'smoke',
      duration_ms: 20,
      ts: stamp(104),
    },
    { role: 'assistant', reasoning: 'wrapping up', content: 'done', ts: stamp(105.2) },
  ];

  const soonAfter = restoredItems(messages, [], 200 * 1000);
  const muchLater = restoredItems(messages, [], 9_999_999 * 1000);
  assert.deepEqual(muchLater, soonAfter);

  const blocks = thinkingBlocks(soonAfter);
  assert.deepEqual(
    blocks.map((block) => [block.active, block.startedAt, block.endedAt]),
    [
      [false, 100_000, 103_500],
      [false, 104_000, 105_200],
    ],
  );

  const earliest = 100_000;
  const latest = 105_200;
  for (const block of blocks) {
    assert.ok(block.startedAt >= earliest, 'starts no earlier than the transcript');
    assert.ok(block.endedAt <= latest, 'ends no later than the transcript');
    assert.ok(block.endedAt - block.startedAt <= latest - earliest);
  }
});

test('a restored thinking block missing a timestamp collapses onto the nearest bound the transcript still provides', () => {
  const bounds = (messages: StoredMessage[], now: number) =>
    thinkingBlocks(restoredItems(messages, [], now)).map((block) => [
      block.startedAt,
      block.endedAt,
    ]);
  const unstamped: StoredMessage[] = [{ role: 'assistant', reasoning: 'plan', content: 'answer' }];
  const userAt = stamp(10);
  const toolAt = stamp(12);

  assert.deepEqual(bounds(unstamped, 5000), [[5000, 5000]]);
  assert.deepEqual(bounds(unstamped, 9_000_000), [[9_000_000, 9_000_000]]);
  assert.deepEqual(
    bounds(
      [
        { role: 'user', content: 'q', ts: 'not-a-date' },
        { role: 'assistant', reasoning: 'plan', content: 'answer', ts: 'still not a date' },
      ],
      5000,
    ),
    [[5000, 5000]],
  );
  assert.deepEqual(
    bounds(
      [
        { role: 'user', content: 'q', ts: userAt },
        { role: 'assistant', reasoning: 'plan', content: 'answer', ts: 'not-a-date' },
      ],
      5000,
    ),
    [[Date.parse(userAt), Date.parse(userAt)]],
  );
  assert.deepEqual(
    bounds(
      [
        { role: 'assistant', reasoning: 'plan', content: 'answer' },
        { role: 'tool', tool_call_id: 'c', tool_name: 'bash', content: 'out', ts: toolAt },
      ],
      5000,
    ),
    [[Date.parse(toolAt), Date.parse(toolAt)]],
  );
  assert.deepEqual(
    bounds(
      [
        { role: 'user', content: 'q', ts: userAt },
        { role: 'assistant', reasoning: 'plan', content: 'answer' },
        { role: 'tool', tool_call_id: 'c', tool_name: 'bash', content: 'out', ts: toolAt },
      ],
      5000,
    ),
    [[Date.parse(userAt), Date.parse(toolAt)]],
  );
  assert.deepEqual(
    bounds([{ role: 'assistant', reasoning: 'plan', content: 'answer', ts: toolAt }], 5000),
    [[Date.parse(toolAt), Date.parse(toolAt)]],
  );
});

test('a restored tool call that never received a result is an error, while answered calls keep theirs', () => {
  const messages: StoredMessage[] = [
    { role: 'user', content: 'run', ts: stamp(10) },
    {
      role: 'assistant',
      content: 'running',
      tool_calls: [
        { id: 'tc-done', name: 'bash', arguments: '{"command":"echo smoke"}' },
        { id: 'tc-empty', name: 'bash', arguments: '{"command":"true"}' },
        { id: 'tc-failed', name: 'read', arguments: '{"path":"missing.go"}' },
        { id: 'tc-never-ran', name: 'write', arguments: '{"path":"b.go"}' },
      ],
      ts: stamp(12),
    },
    { role: 'tool', tool_call_id: 'tc-done', tool_name: 'bash', content: 'smoke', duration_ms: 3, ts: stamp(13) },
    { role: 'tool', tool_call_id: 'tc-empty', tool_name: 'bash', content: '', duration_ms: 1, ts: stamp(14) },
    { role: 'tool', tool_call_id: 'tc-failed', tool_name: 'read', content: 'open missing.go: no such file', is_error: true, ts: stamp(15) },
  ];

  const tools = restoredItems(messages).flatMap((item) => (item.kind === 'tool' ? [item] : []));
  assert.deepEqual(
    tools.map((tool) => [tool.toolCallId, tool.status, tool.output, tool.durationMs]),
    [
      ['tc-done', 'ok', 'smoke', 3],
      ['tc-empty', 'ok', '', 1],
      ['tc-failed', 'error', 'open missing.go: no such file', undefined],
      ['tc-never-ran', 'error', TOOL_NEVER_RAN_NOTE, undefined],
    ],
  );

  const completed: StoredMessage[] = [
    ...messages,
    { role: 'tool', tool_call_id: 'tc-never-ran', tool_name: 'write', content: 'ok', duration_ms: 2, ts: stamp(16) },
  ];
  const answered = restoredItems(completed)
    .flatMap((item) => (item.kind === 'tool' ? [item] : []))
    .find((tool) => tool.toolCallId === 'tc-never-ran');
  assert.deepEqual(
    answered && [answered.status, answered.output, answered.durationMs],
    ['ok', 'ok', 2],
  );
});

test('a legacy step recorded with empty call ids pairs each call with the result at its position and interrupts only the unanswered calls', () => {
  const legacy: StoredMessage[] = [
    { role: 'user', content: 'run three tools', ts: stamp(10) },
    {
      role: 'assistant',
      content: 'running',
      tool_calls: [
        { id: '', name: 'bash', arguments: '{"command":"echo smoke"}' },
        { id: '', name: 'read', arguments: '{"path":"missing.go"}' },
        { id: '', name: 'write', arguments: '{"path":"b.go"}' },
      ],
      ts: stamp(12),
    },
    { role: 'tool', tool_call_id: 'call_1_1', tool_name: 'bash', content: 'smoke', duration_ms: 3, ts: stamp(13) },
    {
      role: 'tool',
      tool_call_id: 'call_1_2',
      tool_name: 'read',
      content: 'open missing.go: no such file',
      is_error: true,
      ts: stamp(14),
    },
    { role: 'user', content: 'continue', ts: stamp(20) },
    {
      role: 'assistant',
      content: 'done',
      tool_calls: [{ id: '', name: 'bash', arguments: '{"command":"true"}' }],
      ts: stamp(22),
    },
    { role: 'tool', tool_call_id: 'call_3_1', tool_name: 'bash', content: '', duration_ms: 1, ts: stamp(23) },
  ];

  const items = restoredItems(legacy);
  const tools = items.flatMap((item) => (item.kind === 'tool' ? [item] : []));
  assert.equal(tools.length, 4, 'exactly one tool item per recorded call and none for a paired result');
  assert.deepEqual(
    tools.map((tool) => [tool.toolCallId, tool.toolName, tool.status, tool.output, tool.durationMs]),
    [
      ['call_1_1', 'bash', 'ok', 'smoke', 3],
      ['call_1_2', 'read', 'error', 'open missing.go: no such file', undefined],
      ['', 'write', 'error', TOOL_NEVER_RAN_NOTE, undefined],
      ['call_3_1', 'bash', 'ok', '', 1],
    ],
  );
  assert.deepEqual(
    items.map((item) => item.kind),
    ['user', 'assistant', 'tool', 'tool', 'tool', 'user', 'assistant', 'tool'],
  );
});

test('an id-less call adopts the id of the result at its position only while no other call of the step holds it', () => {
  const step = (ids: string[], results: Array<[string, string]>): StoredMessage[] => [
    {
      role: 'assistant',
      tool_calls: ids.map((id) => ({ id, name: 'read', arguments: '{}' })),
    },
    ...results.map(([tool_call_id, content]) => ({
      role: 'tool' as const,
      tool_call_id,
      tool_name: 'read',
      content,
    })),
  ];
  const shifted: StoredMessage[] = [
    {
      role: 'assistant',
      tool_calls: [
        { id: '', name: 'bash', arguments: '{}' },
        { id: '', name: 'read', arguments: '{}' },
      ],
    },
    { role: 'tool', tool_call_id: '', tool_name: 'bash', content: 'id-less result', ts: stamp(30) },
    { role: 'tool', tool_call_id: 'call_2_2', tool_name: 'read', content: 'paired by position', ts: stamp(31) },
  ];
  const restored = (messages: StoredMessage[]) =>
    restoredItems(messages)
      .flatMap((item) => (item.kind === 'tool' ? [item] : []))
      .map((tool) => [tool.toolCallId, tool.toolName, tool.status, tool.output]);
  const cases: Array<[string, StoredMessage[], Array<[string | null, string, string, string]>]> = [
    [
      'a call takes the id of the result at its own position and never shifts onto a later one',
      shifted,
      [
        ['', 'bash', 'error', TOOL_NEVER_RAN_NOTE],
        ['call_2_2', 'read', 'ok', 'paired by position'],
        [null, 'bash', 'ok', 'id-less result'],
      ],
    ],
    [
      'an id a named call holds is not adopted: the id-less call stays interrupted and the named call keeps the result',
      step(['', 'x'], [['x', 'write ran']]),
      [
        ['', 'read', 'error', TOOL_NEVER_RAN_NOTE],
        ['x', 'read', 'ok', 'write ran'],
      ],
    ],
    [
      'an id an earlier id-less call adopted is not adopted again',
      step(['', ''], [
        ['x', 'first'],
        ['x', 'second'],
      ]),
      [
        ['x', 'read', 'ok', 'second'],
        ['', 'read', 'error', TOOL_NEVER_RAN_NOTE],
      ],
    ],
  ];
  for (const [name, messages, expected] of cases) {
    const actual = restored(messages);
    assert.equal(actual.length, expected.length, name);
    for (const [index, [expectedId, ...rest]] of expected.entries()) {
      const tool = actual[index];
      if (expectedId === null) {
        assert.ok(tool[0].length > 0 && tool[0] !== 'call_2_2', name);
      } else {
        assert.equal(tool[0], expectedId, name);
      }
      assert.deepEqual(tool.slice(1), rest, name);
    }
  }
});

test('a user message after the first result ends the step: a later tool message pairs with none of its remaining calls', () => {
  const split: StoredMessage[] = [
    {
      role: 'assistant',
      content: 'running',
      tool_calls: [
        { id: '', name: 'bash', arguments: '{}' },
        { id: '', name: 'read', arguments: '{}' },
      ],
      ts: stamp(12),
    },
    { role: 'tool', tool_call_id: 'call_1_1', tool_name: 'bash', content: 'smoke', duration_ms: 3, ts: stamp(13) },
    { role: 'user', content: 'continue', ts: stamp(20) },
    { role: 'tool', tool_call_id: 'call_1_2', tool_name: 'read', content: 'late result', ts: stamp(23) },
  ];

  const items = restoredItems(split);
  assert.deepEqual(
    items.map((item) => item.kind),
    ['assistant', 'tool', 'tool', 'user', 'tool'],
    'the later tool message stays an orphan item of its own',
  );
  assert.deepEqual(
    items.flatMap((item) => (item.kind === 'tool' ? [[item.toolCallId, item.status, item.output]] : [])),
    [
      ['call_1_1', 'ok', 'smoke'],
      ['', 'error', TOOL_NEVER_RAN_NOTE],
      ['call_1_2', 'ok', 'late result'],
    ],
    'the second id-less call stays interrupted instead of adopting the id beyond the user message',
  );
});

test('a later tool message only pairs with a contiguous tool block, not across intervening messages', () => {
  const messages: StoredMessage[] = [
    { role: 'user', content: 'run', ts: stamp(10) },
    {
      role: 'assistant',
      content: 'calling',
      tool_calls: [{ id: 'tc-late', name: 'bash', arguments: '{}' }],
      ts: stamp(11),
    },
    { role: 'user', content: 'actually stop', ts: stamp(12) },
    { role: 'tool', tool_call_id: 'tc-late', tool_name: 'bash', content: 'late output', ts: stamp(13) },
  ];
  const items = restoredItems(messages);
  assert.deepEqual(
    items.map((item) => item.kind),
    ['user', 'assistant', 'tool', 'user', 'tool'],
  );
  const tools = items.flatMap((item) => (item.kind === 'tool' ? [item] : []));
  assert.deepEqual(
    tools.map((tool) => [tool.toolCallId, tool.status, tool.output]),
    [
      ['tc-late', 'error', TOOL_NEVER_RAN_NOTE],
      ['tc-late', 'ok', 'late output'],
    ],
  );
});

test('an agent event type without a reducer case fails loudly instead of returning undefined', () => {
  const state = createInitialTimelineState();
  assert.throws(
    () => reduceAgentEvent(state, { type: 'telemetry' } as unknown as AgentEvent),
    /Unsupported agent event: {"type":"telemetry"}/,
  );
});

test('events applied to a restored timeline ignore stale call ids and keep ids unique', () => {
  const messages: StoredMessage[] = [
    { role: 'user', content: 'earlier' },
    {
      role: 'assistant',
      tool_calls: [{ id: 'tc-1', name: 'read', arguments: '{}' }],
    },
    { role: 'tool', tool_call_id: 'tc-1', tool_name: 'read', content: 'old output' },
  ];
  let state = createTimelineFromSession(messages, [], 1000);
  const before = state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'tc-1', output: 'late delta' },
    { now: 1001 },
  ).state;
  assert.equal(state, before);
  state = reduceAgentEvent(
    state,
    { type: 'tool_result', tool_call_id: 'tc-1', output: 'late result' },
    { now: 1002 },
  ).state;
  assert.equal(state, before);

  state = appendTurnInputs(state, [{ role: 'user', content: 'continue' }]);
  state = reduceAgentEvent(state, { type: 'step_start', step: 1, max_steps: 4 }, { now: 1011 }).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'tc-2', tool_name: 'bash', arguments: '{}' },
    { now: 1012 },
  ).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'tc-2', output: 'live' },
    { now: 1013 },
  ).state;
  const ids = state.items.map((item) => item.id);
  assert.equal(new Set(ids).size, ids.length);
  const liveTool = state.items.find((item) => item.kind === 'tool' && item.toolCallId === 'tc-2');
  assert.ok(liveTool && liveTool.kind === 'tool' && liveTool.output === 'live');
});

test('tool_result without output, unknown call ids, and step_start max_steps fallback', () => {
  let state = createInitialTimelineState();
  const idle = state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_result', tool_call_id: 'missing', output: 'ignored' },
    { now: 1 },
  ).state;
  assert.equal(state, idle);

  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c1', tool_name: 'read', arguments: '{}' },
    { now: 2 },
  ).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_result', tool_call_id: 'c1', is_error: true, duration_ms: 3 },
    { now: 3 },
  ).state;
  const tool = state.items.find((item) => item.kind === 'tool');
  assert.ok(tool && tool.kind === 'tool');
  assert.equal(tool.output, '');
  assert.equal(tool.status, 'error');
  assert.equal(tool.durationMs, 3);

  const withMax = reduceAgentEvent(
    createInitialTimelineState(),
    { type: 'step_start', step: 1, max_steps: 7 },
    { now: 101 },
  ).state;
  assert.equal(withMax.runStatus?.maxSteps, 7);
  const prior = setRunStatus(createInitialTimelineState(), {
    step: 1,
    maxSteps: 0,
    phase: 'model',
    startedAt: 200,
  });
  const withoutMax = reduceAgentEvent(
    prior,
    { type: 'step_start', step: 1 },
    { now: 201, defaultMaxSteps: 9 },
  ).state;
  assert.equal(withoutMax.runStatus?.maxSteps, 0);
  assert.equal(withoutMax.runStatus?.startedAt, 200);
});

test('live reducer output matches the restored timeline for the same turn', () => {
  const events: AgentEvent[] = [
    { type: 'step_start', step: 1, max_steps: 0 },
    { type: 'reasoning_delta', text: 'thinking...' },
    { type: 'assistant_delta', text: 'answer' },
    {
      type: 'tool_call',
      tool_call_id: 'tc-1',
      tool_name: 'read',
      arguments: '{"path":"a.go"}',
    },
    { type: 'tool_output_delta', tool_call_id: 'tc-1', output: 'file ' },
    { type: 'tool_output_delta', tool_call_id: 'tc-1', output: 'content' },
    { type: 'tool_result', tool_call_id: 'tc-1', output: 'file content', duration_ms: 19 },
    { type: 'usage', usage: { total_tokens: 3456 }, context_tokens: 3456 },
    { type: 'done' },
  ];
  let live = createInitialTimelineState();
  for (const event of events) {
    live = reduceAgentEvent(live, event, { now: 50 }).state;
  }
  const stored: StoredMessage[] = [
    {
      role: 'assistant',
      reasoning: 'thinking...',
      content: 'answer',
      tool_calls: [{ id: 'tc-1', name: 'read', arguments: '{"path":"a.go"}' }],
      usage: { total_tokens: 3456 },
    },
    { role: 'tool', tool_call_id: 'tc-1', tool_name: 'read', content: 'file content', duration_ms: 19 },
  ];
  const restored = createTimelineFromSession(stored, [], 50);
  assert.equal(live.contextTokens, restored.contextTokens);
  assert.equal(
    live.items.map((item) => item.kind).join(','),
    restored.items.map((item) => item.kind).join(','),
  );
  const liveTool = live.items.find((item) => item.kind === 'tool');
  const restoredTool = restored.items.find((item) => item.kind === 'tool');
  assert.ok(liveTool && restoredTool && liveTool.kind === 'tool' && restoredTool.kind === 'tool');
  assert.equal(liveTool.output, restoredTool.output);
  assert.equal(liveTool.status, restoredTool.status);
  assert.equal(liveTool.durationMs, restoredTool.durationMs);
  assert.equal(liveTool.arguments, restoredTool.arguments);
  const liveThinking = live.items[0];
  const restoredThinking = restored.items[0];
  assert.ok(liveThinking.kind === 'thinking' && restoredThinking.kind === 'thinking');
  assert.ok(!liveThinking.active && !restoredThinking.active);
  assert.equal(liveThinking.text, restoredThinking.text);
  assert.equal(liveThinking.startedAt, restoredThinking.startedAt);
  assert.equal(liveThinking.endedAt, restoredThinking.endedAt);
});

test('live compaction and restored compaction expose the same rendered item and reset context tokens', () => {
  const compaction: CompactionEntry = {
    id: 'cmp-live',
    trigger: 'auto',
    first_kept_index: 0,
    at_message_index: 1,
    tokens_before: 500,
    summary: 'summary',
    read_files: ['a.ts'],
    modified_files: ['b.ts'],
  };
  let live = createInitialTimelineState();
  live = reduceAgentEvent(live, { type: 'compaction_start' }, { now: 10 }).state;
  live = reduceAgentEvent(live, { type: 'usage', context_tokens: 500 }, { now: 11 }).state;
  live = reduceAgentEvent(live, { type: 'compaction_end', compaction }, { now: 12 }).state;
  const restored = createTimelineFromSession(
    [{ role: 'user', content: 'hi' }],
    [compaction],
    12,
  );
  const liveItem = live.items.find((item) => item.kind === 'compaction');
  const restoredItem = restored.items.find((item) => item.kind === 'compaction');
  assert.ok(liveItem && restoredItem && liveItem.kind === 'compaction' && restoredItem.kind === 'compaction');
  assert.deepEqual({ ...liveItem, id: restoredItem.id }, restoredItem);
  assert.equal(live.contextTokens, 0);
  assert.equal(restored.contextTokens, 0);
});

test('formatTokensCompact formats raw, k, and M values accurately', () => {
  assert.equal(formatTokensCompact(0), '0');
  assert.equal(formatTokensCompact(999), '999');
  assert.equal(formatTokensCompact(1000), '1k');
  assert.equal(formatTokensCompact(1500), '1.5k');
  assert.equal(formatTokensCompact(128000), '128k');
  assert.equal(formatTokensCompact(1_000_000), '1M');
  assert.equal(formatTokensCompact(1_250_000), '1.3M');
  assert.equal(formatTokensCompact(999_949), '999.9k');
  assert.equal(formatTokensCompact(999_999), '1M');
});

test('appendTurnInputs appends user and subagent_result inputs once and matches restored notifications', () => {
  const state = createInitialTimelineState();
  const messages: StoredMessage[] = [
    { role: 'user', content: 'hello' },
    {
      subagent_result: {
        task_id: 'c1',
        agent: 'general',
        title: 'Child',
        status: 'completed',
        content: 'done',
      },
    },
  ];
  const next = appendTurnInputs(state, messages);
  assert.deepEqual(
    next.items.map((item) => item.kind),
    ['user', 'notification'],
  );
  assert.ok(next.items[0].kind === 'user' && next.items[0].text === 'hello');
  const notification = next.items[1];
  assert.ok(notification.kind === 'notification');
  assert.equal(notification.childId, 'c1');
  assert.equal(notification.text, 'done');
  const restoredNotification = createTimelineFromSession(messages).items.find(
    (item) => item.kind === 'notification',
  );
  assert.ok(restoredNotification && restoredNotification.kind === 'notification');
  assert.deepEqual({ ...notification, id: restoredNotification.id }, restoredNotification);
  assert.equal(appendTurnInputs(next, []), next);
});

test('runStatusFromTurn derives phases for model, tool, and compact turns', () => {
  const startedAt = '2026-01-01T00:00:00.000Z';
  assert.equal(runStatusFromTurn(undefined, 100, 5), null);
  assert.deepEqual(
    runStatusFromTurn({ id: 't1', kind: 'chat', state: 'running', step: 2, max_steps: 9, started_at: startedAt }, 100, 5),
    { step: 2, maxSteps: 9, phase: 'model', startedAt: Date.parse(startedAt) },
  );
  assert.deepEqual(
    runStatusFromTurn(
      { id: 't2', kind: 'chat', state: 'running', in_flight: { tool: 'shell' } },
      123,
      7,
    ),
    { step: 1, maxSteps: 7, phase: 'tool', startedAt: 123, toolName: 'shell' },
  );
  assert.deepEqual(
    runStatusFromTurn({ id: 't3', kind: 'compact', state: 'running' }, 200, 4),
    { step: 1, maxSteps: 4, phase: 'compact', startedAt: 200 },
  );
  assert.equal(runStatusFromTurn({ id: 't4', kind: 'chat', state: 'completed' }, 1, 1), null);
});

test('a structured subagent_result entry restores as a notification card with metadata and clean body, keeping compaction order', () => {
  const messages: StoredMessage[] = [
    { role: 'user', content: 'delegate this' },
    {
      subagent_result: {
        task_id: 'child-1',
        agent: 'general',
        title: 'Inspect & report',
        status: 'completed',
        content: 'Found **two** issues.',
        output_bytes: 21,
      },
      ts: '2026-01-01T00:00:02Z',
    },
    { role: 'assistant', reasoning: 'noting result', content: 'Thanks', ts: '2026-01-01T00:00:04Z' },
  ];
  const compactions: CompactionEntry[] = [
    {
      id: 'c1',
      trigger: 'auto',
      first_kept_index: 0,
      at_message_index: 1,
      tokens_before: 1200,
      summary: 'before notification',
    },
  ];

  const items = createTimelineFromSession(messages, compactions, 9999).items;
  assert.deepEqual(
    items.map((item) => item.kind),
    ['user', 'compaction', 'notification', 'thinking', 'assistant'],
  );
  assert.equal(items.filter((item) => item.kind === 'user').length, 1);
  const notification = items[2];
  assert.ok(notification.kind === 'notification');
  assert.ok(notification.id.length > 0);
  assert.deepEqual({ ...notification, id: '' }, {
    id: '',
    kind: 'notification',
    text: 'Found **two** issues.',
    childId: 'child-1',
    agent: 'general',
    title: 'Inspect & report',
    status: 'completed',
    outputBytes: 21,
    truncated: false,
    isError: false,
  });
  const thinking = items[3];
  assert.ok(thinking.kind === 'thinking' && !thinking.active);
  assert.equal(thinking.startedAt, Date.parse('2026-01-01T00:00:02Z'));
  assert.equal(thinking.endedAt, Date.parse('2026-01-01T00:00:04Z'));
});

test('subagent notifications preserve failed, interrupted, and truncated metadata without XML parsing', () => {
  const messages: StoredMessage[] = [
    {
      subagent_result: {
        task_id: 'child-1',
        agent: 'general',
        title: 'Run checks',
        status: 'failed',
        content: 'Task failed: permission denied',
        output_bytes: 4096,
        truncated: true,
      },
    },
    {
      subagent_result: {
        task_id: 'child-2',
        agent: 'reviewer',
        status: 'interrupted',
        content: 'subagent run interrupted by restart',
        output_bytes: 35,
      },
    },
    { role: 'user', content: 'ordinary message' },
  ];

  const items = createTimelineFromSession(messages).items;
  assert.deepEqual(
    items.map((item) => item.kind),
    ['notification', 'notification', 'user'],
  );
  assert.ok(items[0].kind === 'notification');
  assert.deepEqual(
    [
      items[0].childId,
      items[0].agent,
      items[0].title,
      items[0].status,
      items[0].text,
      items[0].outputBytes,
      items[0].truncated,
      items[0].isError,
    ],
    ['child-1', 'general', 'Run checks', 'failed', 'Task failed: permission denied', 4096, true, true],
  );
  assert.ok(items[1].kind === 'notification');
  assert.deepEqual(
    [items[1].childId, items[1].agent, items[1].title, items[1].status, items[1].text, items[1].isError],
    ['child-2', 'reviewer', undefined, 'interrupted', 'subagent run interrupted by restart', true],
  );
  assert.ok(items[2].kind === 'user');
  assert.equal(items[2].text, 'ordinary message');
});
