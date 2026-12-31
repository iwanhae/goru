import test from 'node:test';
import assert from 'node:assert/strict';
import {
  appendErrorMessage,
  appendUserMessage,
  applyManualCompaction,
  createInitialTimelineState,
  createTimelineFromSession,
  DEFAULT_CONTEXT_WINDOW,
  deriveContextWindow,
  failureText,
  finalizeStream,
  formatTokensCompact,
  reduceAgentEvent,
  runStatusFor,
  setRunStatus,
} from './timeline.ts';
import {
  createCancelRecord,
  requestCancel,
  settleCancel,
  settleFailedStream,
  type CancelAnswer,
  type CancelRecord,
  type StreamKind,
} from './stream.ts';
import {
  compactionEntryToItem,
  extractLatestUsageTokens,
  messagesToTimeline,
  usageTotal,
} from './restore.ts';
import type {
  AgentEvent,
  ClosedThinkingItem,
  CompactionEntry,
  ModelOption,
  SessionDetail,
  StoredMessage,
  TimelineItem,
  TimelineState,
} from './types.ts';

const INTERRUPTED_TOOL_NOTE = '[Stream ended before the tool reported a result]';
const TOOL_NEVER_RAN_NOTE = '[Interrupted before the tool ran]';
const LIVE_OUTPUT_TAIL_CHARS = 50 * 1024;

const thinkingBlocks = (items: TimelineItem[]): ClosedThinkingItem[] =>
  items.flatMap((item) => (item.kind === 'thinking' && !item.active ? [item] : []));

const stamp = (seconds: number): string => new Date(seconds * 1000).toISOString();

test('createInitialTimelineState and append helpers maintain immutability and monotonic IDs', () => {
  const s0 = createInitialTimelineState();
  assert.deepEqual(s0.items, []);
  assert.equal(s0.runStatus, null);
  assert.equal(s0.activeThinkingId, null);
  assert.equal(s0.activeAssistantId, null);
  assert.deepEqual(s0.toolItemIdByCallId, {});
  assert.equal(s0.contextTokens, 0);
  assert.equal(s0.nextSeq, 1);

  const s1 = appendUserMessage(s0, 'hello', 12, 1000);
  assert.equal(s0.items.length, 0);
  assert.equal(s1.items.length, 1);
  assert.deepEqual(s1.items[0], { id: 'user-1', kind: 'user', text: 'hello' });
  assert.deepEqual(s1.runStatus, { step: 1, maxSteps: 12, phase: 'model', startedAt: 1000 });
  assert.equal(s1.nextSeq, 2);

  const entry: CompactionEntry = {
    id: 'c1',
    trigger: 'manual',
    first_kept_index: 2,
    at_message_index: 4,
    tokens_before: 42000,
    summary: 'summary text',
    read_files: ['a.ts'],
    modified_files: ['b.ts'],
  };
  const s2 = applyManualCompaction(s1, entry);
  assert.equal(s2.items.length, 2);
  assert.deepEqual(s2.items[1], {
    id: 'cmp-c1-2',
    kind: 'compaction',
    trigger: 'manual',
    tokensBefore: 42000,
    summary: 'summary text',
    readFiles: ['a.ts'],
    modifiedFiles: ['b.ts'],
  });
  assert.equal(s2.nextSeq, 3);

  const s3 = appendErrorMessage(s2, 'something failed');
  assert.equal(s3.items.length, 3);
  assert.deepEqual(s3.items[2], { id: 'err-3', kind: 'error', text: 'something failed' });
  assert.equal(s3.nextSeq, 4);

  const s4 = setRunStatus(s3, null);
  assert.equal(s4.runStatus, null);

  const metered = { ...s4, contextTokens: 4321 };
  const s5 = applyManualCompaction(metered, entry);
  assert.equal(s5.contextTokens, 0);
  assert.equal(s5.nextSeq, 5);
  assert.deepEqual(s5.items.slice(0, 3), s3.items);
  assert.deepEqual(s5.items[3], { ...s2.items[1], id: 'cmp-c1-4' });
  assert.equal(metered.contextTokens, 4321);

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
  assert.equal(state.activeThinkingId, 'think-1');
  assert.deepEqual(state.items[0], {
    id: 'think-1',
    kind: 'thinking',
    text: 'part 1 part 2',
    active: true,
    startedAt: 100,
  });

  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'Hello ' }, { now: 200 }).state;
  assert.equal(state.activeThinkingId, null);
  assert.equal(state.activeAssistantId, 'asst-2');
  assert.deepEqual(state.items[0], {
    id: 'think-1',
    kind: 'thinking',
    text: 'part 1 part 2',
    active: false,
    startedAt: 100,
    endedAt: 200,
  });
  assert.deepEqual(state.items[1], {
    id: 'asst-2',
    kind: 'assistant',
    text: 'Hello ',
    streaming: true,
  });

  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'world' }, { now: 250 }).state;
  assert.equal(state.items.length, 2);
  assert.deepEqual(state.items[1], {
    id: 'asst-2',
    kind: 'assistant',
    text: 'Hello world',
    streaming: true,
  });
});

test('finalizeStream is a reference no-op when idle, keeps runStatus, and interrupts running tools', () => {
  const initial = createInitialTimelineState();
  assert.equal(finalizeStream(initial, 500), initial);

  let state = appendUserMessage(initial, 'hi', 5, 100);
  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'hmm' }, { now: 110 }).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'call-1', tool_name: 'bash', arguments: '{"command":"ls"}' },
    { now: 120 },
  ).state;
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'working' }, { now: 130 }).state;

  const finalized = finalizeStream(state, 300);
  assert.equal(finalized.activeThinkingId, null);
  assert.equal(finalized.activeAssistantId, null);
  assert.deepEqual(finalized.runStatus, {
    step: 1,
    maxSteps: 5,
    phase: 'tool',
    toolName: 'bash',
    startedAt: 100,
  });

  const toolItem = finalized.items.find((it) => it.kind === 'tool');
  assert.ok(toolItem && toolItem.kind === 'tool');
  assert.equal(toolItem.status, 'error');
  assert.equal(toolItem.output, INTERRUPTED_TOOL_NOTE);

  const asstItem = finalized.items.find((it) => it.kind === 'assistant');
  assert.ok(asstItem && asstItem.kind === 'assistant');
  assert.equal(asstItem.streaming, false);

  assert.equal(finalizeStream(finalized, 400), finalized);
});

test('runStatusFor carries step, maxSteps, and startedAt over from the previous status', () => {
  const fresh = runStatusFor(null, 'compact', 300, 0);
  assert.deepEqual(fresh, { step: 1, maxSteps: 0, phase: 'compact', startedAt: 300 });
  assert.equal('toolName' in fresh, false);

  const running = { step: 4, maxSteps: 12, phase: 'tool' as const, startedAt: 100 };
  assert.deepEqual(runStatusFor(running, 'compact', 300, 99), {
    step: 4,
    maxSteps: 12,
    phase: 'compact',
    startedAt: 100,
  });
  assert.deepEqual(runStatusFor(running, 'tool', 300, 99, 'read'), {
    step: 4,
    maxSteps: 12,
    phase: 'tool',
    toolName: 'read',
    startedAt: 100,
  });
  assert.deepEqual(runStatusFor({ step: 2, maxSteps: 0, phase: 'model', startedAt: 50 }, 'tool', 300, 7), {
    step: 2,
    maxSteps: 0,
    phase: 'tool',
    startedAt: 50,
  });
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
  const toolItem = finalized.items.find((it) => it.kind === 'tool');
  assert.ok(toolItem && toolItem.kind === 'tool');
  assert.equal(toolItem.status, 'error');
  assert.equal(toolItem.output, `partial output\n${INTERRUPTED_TOOL_NOTE}`);
});

test('tool_call, tool_output_delta (streamed tail cap in chars + unknown/prototype keys), and tool_result', () => {
  let state = createInitialTimelineState();

  state = reduceAgentEvent(state, { type: 'tool_call' }, { now: 100, defaultMaxSteps: 4 }).state;
  assert.equal(state.items.length, 1);
  const fallbackTool = state.items[0];
  assert.equal(fallbackTool.kind, 'tool');
  if (fallbackTool.kind === 'tool') {
    assert.equal(fallbackTool.toolCallId, 'call-1');
    assert.equal(fallbackTool.toolName, 'tool');
    assert.equal(fallbackTool.arguments, '{}');
    assert.equal(fallbackTool.status, 'running');
  }

  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c-big', tool_name: 'bash', arguments: '{"command":"cat"}' },
    { now: 200 },
  ).state;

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
      tool_call_id: 'call-1',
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

test('usage event handles context_tokens precedence, fallbacks, zero non-overwrite, and contextWindowUpdate', () => {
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
    context_tokens: 0,
    usage: { total_tokens: 0, prompt_tokens: 0, completion_tokens: 0 },
    context_window: 0,
  });
  assert.equal(r3.state, state);
  assert.equal(r3.state.contextTokens, 4200);
  assert.equal(r3.contextWindowUpdate, undefined);
});

test('deriveContextWindow maps a server source, reports the default window without one, and backs the usage reducer', () => {
  assert.deepEqual(DEFAULT_CONTEXT_WINDOW, { contextWindow: 128000, isDefault: true });

  const detail: SessionDetail = {
    id: 'a',
    title: '',
    shell: 'auto',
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
  assert.deepEqual(deriveContextWindow({ context_window: 32000, context_window_default: false }), {
    contextWindow: 32000,
    isDefault: false,
  });
  assert.equal(deriveContextWindow(undefined), DEFAULT_CONTEXT_WINDOW);

  const reported = reduceAgentEvent(createInitialTimelineState(), {
    type: 'usage',
    context_window: detail.context_window,
    context_window_default: detail.context_window_default,
  });
  assert.deepEqual(reported.contextWindowUpdate, deriveContextWindow(detail));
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
  assert.equal(state.activeAssistantId, null);
  assert.deepEqual(state.runStatus, { step: 1, maxSteps: 10, phase: 'compact', startedAt: 150 });

  state = reduceAgentEvent(
    state,
    {
      type: 'compaction_end',
      compaction: {
        id: 'cmp1',
        trigger: 'auto',
        first_kept_index: 1,
        at_message_index: 3,
        tokens_before: 100000,
        summary: 'compacted summary',
      },
    },
    { now: 200 },
  ).state;
  assert.equal(state.items.length, 2);
  assert.deepEqual(state.items.slice(1), [
    {
      id: 'cmp-cmp1-2',
      kind: 'compaction',
      trigger: 'auto',
      tokensBefore: 100000,
      summary: 'compacted summary',
      readFiles: undefined,
      modifiedFiles: undefined,
    },
  ]);
  assert.equal(state.nextSeq, 3);
  assert.deepEqual(state.runStatus, {
    step: 1,
    maxSteps: 10,
    phase: 'model',
    toolName: undefined,
    startedAt: 150,
  });

  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'more' }, { now: 210 }).state;
  state = reduceAgentEvent(state, { type: 'error' }, { now: 220 }).state;
  assert.equal(state.activeThinkingId, null);
  const lastErr = state.items[state.items.length - 1];
  assert.deepEqual(lastErr, { id: 'err-4', kind: 'error', text: 'Unknown error' });

  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'final' }, { now: 230 }).state;
  state = reduceAgentEvent(state, { type: 'done' }, { now: 240 }).state;
  assert.equal(state.activeAssistantId, null);
  const lastItem = state.items[state.items.length - 1];
  assert.equal(lastItem.kind, 'assistant');
  if (lastItem.kind === 'assistant') {
    assert.equal(lastItem.streaming, false);
  }
});

test('usageTotal prefers total_tokens and otherwise sums the prompt and completion tokens', () => {
  assert.equal(usageTotal(undefined), 0);
  assert.equal(usageTotal({}), 0);
  assert.equal(usageTotal({ total_tokens: 3456 }), 3456);
  assert.equal(usageTotal({ prompt_tokens: 100, completion_tokens: 50 }), 150);
  assert.equal(usageTotal({ total_tokens: 0, prompt_tokens: 100, completion_tokens: 50 }), 150);
  assert.equal(usageTotal({ prompt_tokens: 7 }), 7);
  assert.equal(usageTotal({ completion_tokens: 9 }), 9);
  assert.equal(usageTotal({ total_tokens: 9000, prompt_tokens: 4000, completion_tokens: 5000 }), 9000);
});

test('compactionEntryToItem and extractLatestUsageTokens handle defaults and backwards scan', () => {
  const item = compactionEntryToItem(
    {
      id: '',
      trigger: '',
      first_kept_index: 0,
      at_message_index: 0,
      tokens_before: 0,
      summary: '',
    },
    'cmp-id',
  );
  assert.deepEqual(item, {
    id: 'cmp-id',
    kind: 'compaction',
    trigger: 'manual',
    tokensBefore: 0,
    summary: '',
    readFiles: undefined,
    modifiedFiles: undefined,
  });

  const msgs: StoredMessage[] = [
    { role: 'assistant', usage: { prompt_tokens: 100, completion_tokens: 50 } },
    { role: 'assistant', usage: { total_tokens: 0, prompt_tokens: 0, completion_tokens: 0 } },
    { role: 'user', content: 'next' },
  ];
  assert.equal(extractLatestUsageTokens(msgs), 150);
  assert.equal(extractLatestUsageTokens([{ role: 'user', content: 'hi' }]), 0);
  const compacted: CompactionEntry[] = [
    { id: 'c1', trigger: 'auto', first_kept_index: 2, at_message_index: 2, tokens_before: 150, summary: 's' },
  ];
  assert.equal(extractLatestUsageTokens(msgs, compacted), 0);
  const afterCompaction: StoredMessage[] = [
    ...msgs,
    { role: 'assistant', content: 'fresh', usage: { total_tokens: 40 } },
  ];
  assert.equal(extractLatestUsageTokens(afterCompaction, compacted), 40);
});

test('messagesToTimeline and createTimelineFromSession restore order, clamping, orphans, determinism, and unique IDs', () => {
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

  const first = messagesToTimeline(messages, compactions, 9999);
  const second = messagesToTimeline(messages, compactions, 9999);
  assert.deepEqual(first, second);
  const firstIds = first.map((it) => it.id);
  assert.equal(new Set(firstIds).size, firstIds.length);

  assert.deepEqual(
    first.map((it) => it.kind),
    ['compaction', 'compaction', 'user', 'thinking', 'assistant', 'tool', 'compaction', 'tool', 'compaction'],
  );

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

  const restoredState = createTimelineFromSession(messages, compactions, 9999);
  assert.equal(restoredState.contextTokens, 0);
  const afterLive = appendUserMessage(restoredState, 'follow up', 10, 10000);
  const ids = afterLive.items.map((it) => it.id);
  assert.equal(new Set(ids).size, ids.length);
  assert.ok(restoredState.items.every((it) => it.id.includes('-r-')));
  assert.ok(afterLive.items.filter((it) => !it.id.includes('-r-')).length > 0);

  assert.deepEqual(createTimelineFromSession(messages, compactions, 9999), restoredState);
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

  const soonAfter = messagesToTimeline(messages, [], 200 * 1000);
  const muchLater = messagesToTimeline(messages, [], 9_999_999 * 1000);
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
    thinkingBlocks(messagesToTimeline(messages, [], now)).map((block) => [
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

  const tools = messagesToTimeline(messages).flatMap((item) => (item.kind === 'tool' ? [item] : []));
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
  const answered = messagesToTimeline(completed)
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

  const items = messagesToTimeline(legacy);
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
    messagesToTimeline(messages)
      .flatMap((item) => (item.kind === 'tool' ? [item] : []))
      .map((tool) => [tool.toolCallId, tool.toolName, tool.status, tool.output]);
  const cases: Array<[string, StoredMessage[], string[][]]> = [
    [
      'a call takes the id of the result at its own position and never shifts onto a later one',
      shifted,
      [
        ['', 'bash', 'error', TOOL_NEVER_RAN_NOTE],
        ['call_2_2', 'read', 'ok', 'paired by position'],
        ['call-r-4', 'bash', 'ok', 'id-less result'],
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
    assert.deepEqual(restored(messages), expected, name);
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

  const items = messagesToTimeline(split);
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
  const items = messagesToTimeline(messages);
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

  state = appendUserMessage(state, 'continue', 0, 1010);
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
  const ids = state.items.map((it) => it.id);
  assert.equal(new Set(ids).size, ids.length);
  const liveTool = state.items.find((it) => it.kind === 'tool' && it.toolCallId === 'tc-2');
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
  const toolItem = state.items.find((it) => it.kind === 'tool');
  assert.ok(toolItem && toolItem.kind === 'tool');
  assert.equal(toolItem.output, '');
  assert.equal(toolItem.status, 'error');
  assert.equal(toolItem.durationMs, 3);

  const nextTurn = appendUserMessage(createInitialTimelineState(), 'go', 7, 100);
  const withMax = reduceAgentEvent(nextTurn, { type: 'step_start', step: 1, max_steps: 7 }, { now: 101 }).state;
  assert.equal(withMax.runStatus?.maxSteps, 7);
  const withoutMax = reduceAgentEvent(
    appendUserMessage(withMax, 'again', 0, 200),
    { type: 'step_start', step: 1 },
    { now: 201, defaultMaxSteps: 0 },
  ).state;
  assert.equal(withoutMax.runStatus?.maxSteps, 0);
  assert.equal(withoutMax.runStatus?.startedAt, 200);
});

test('assistant_delta closes an active thinking block and appends to the active assistant block', () => {
  let state = createInitialTimelineState();
  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'plan' }, { now: 1 }).state;
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'Hello' }, { now: 2 }).state;
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: ' world' }, { now: 3 }).state;
  assert.equal(state.activeThinkingId, null);
  assert.equal(
    state.items.map((it) => it.kind).join(','),
    'thinking,assistant',
  );
  const thinking = state.items[0];
  const assistant = state.items[1];
  assert.ok(thinking.kind === 'thinking' && !thinking.active && thinking.endedAt === 2);
  assert.ok(assistant.kind === 'assistant' && assistant.text === 'Hello world' && assistant.streaming);
  assert.equal(state.activeAssistantId, assistant.id);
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
    live.items.map((it) => it.kind).join(','),
    restored.items.map((it) => it.kind).join(','),
  );
  const liveTool = live.items.find((it) => it.kind === 'tool');
  const restoredTool = restored.items.find((it) => it.kind === 'tool');
  assert.ok(liveTool && restoredTool && liveTool.kind === 'tool' && restoredTool.kind === 'tool');
  assert.equal(liveTool.output, restoredTool.output);
  assert.equal(liveTool.status, restoredTool.status);
  assert.equal(liveTool.durationMs, restoredTool.durationMs);
  assert.equal(liveTool.arguments, restoredTool.arguments);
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

const errorTexts = (items: TimelineItem[]): string[] =>
  items.flatMap((item) => (item.kind === 'error' ? [item.text] : []));

const liveState = (...events: AgentEvent[]): TimelineState =>
  events.reduce(
    (state, event, index) => reduceAgentEvent(state, event, { now: 110 + index * 10 }).state,
    appendUserMessage(createInitialTimelineState(), 'run it', 8, 100),
  );

const thinking = { type: 'reasoning_delta', text: 'plan' } as const;
const answering = { type: 'assistant_delta', text: 'Hello' } as const;
const callingTool = {
  type: 'tool_call',
  tool_call_id: 'tc-1',
  tool_name: 'bash',
  arguments: '{}',
} as const;
const toolOutput = { type: 'tool_output_delta', tool_call_id: 'tc-1', output: 'partial' } as const;

const cancelRecord = (
  status: CancelRecord['status'],
  swallowedFailure: string | null = null,
): CancelRecord => ({ status, swallowedFailure });

const answer = (accepted: boolean, sameRun: boolean = true): CancelAnswer => ({ accepted, sameRun });

test('settleFailedStream closes a cancelled run without an error card, keeps a failure swallowed while the cancel is pending, and reports a real failure as exactly one error card', () => {
  const cases: Array<[string, TimelineState, CancelRecord, string | undefined, string[], CancelRecord]> = [
    [
      'cancel pending while thinking',
      liveState(thinking),
      cancelRecord('pending'),
      'The user aborted a request.',
      [],
      cancelRecord('pending', 'The user aborted a request.'),
    ],
    [
      'cancel pending without a message',
      liveState(thinking, answering),
      cancelRecord('pending'),
      undefined,
      [],
      cancelRecord('pending', 'Unknown error'),
    ],
    [
      'cancel pending while a tool was running',
      liveState(callingTool, toolOutput),
      cancelRecord('pending'),
      '',
      [],
      cancelRecord('pending', 'Unknown error'),
    ],
    [
      'cancel accepted while thinking',
      liveState(thinking),
      cancelRecord('accepted'),
      'run: context canceled',
      [],
      cancelRecord('accepted'),
    ],
    [
      'real failure while thinking',
      liveState(thinking),
      cancelRecord('none'),
      'HTTP 500: upstream failed',
      ['HTTP 500: upstream failed'],
      cancelRecord('none'),
    ],
    [
      'real failure without a message',
      liveState(thinking, answering),
      cancelRecord('none'),
      undefined,
      ['Unknown error'],
      cancelRecord('none'),
    ],
    [
      'real failure with an empty message',
      liveState(callingTool, toolOutput),
      cancelRecord('none'),
      '',
      ['Unknown error'],
      cancelRecord('none'),
    ],
  ];
  for (const [name, running, cancel, error, expectedErrors, expectedCancel] of cases) {
    const before = structuredClone(running);
    const settled = settleFailedStream(running, cancel, error, 200);

    assert.deepEqual(errorTexts(settled.state.items), expectedErrors, `${name}: error cards`);
    assert.equal(settled.state.items.length, running.items.length + expectedErrors.length, `${name}: item count`);
    assert.equal(settled.state.activeThinkingId, null, `${name}: thinking closed`);
    assert.equal(settled.state.activeAssistantId, null, `${name}: answer closed`);
    assert.equal(
      settled.state.items.some((item) => item.kind === 'tool' && item.status === 'running'),
      false,
      `${name}: no tool left running`,
    );
    assert.deepEqual(settled.state.runStatus, running.runStatus, `${name}: run status untouched`);
    assert.deepEqual(settled.cancel, expectedCancel, `${name}: cancel record`);
    assert.deepEqual(running, before, `${name}: input state untouched`);
  }
});

test('settleFailedStream stamps the block it closes with the given time in both branches', () => {
  const closedAt = (state: TimelineState): number | undefined =>
    state.items.flatMap((item) =>
      item.kind === 'thinking' && !item.active ? [item.endedAt] : [],
    )[0];

  assert.equal(closedAt(settleFailedStream(liveState(thinking), cancelRecord('pending'), 'aborted', 500).state), 500);
  assert.equal(closedAt(settleFailedStream(liveState(thinking), cancelRecord('none'), 'boom', 700).state), 700);
});

test('settleCancel aborts only an accepted cancel of a compact run and a rejected cancel keeps later failures reportable', () => {
  const cases: Array<[string, StreamKind, boolean, CancelRecord, CancelRecord, boolean]> = [
    ['compact run, cancel accepted', 'compact', true, cancelRecord('pending'), cancelRecord('accepted'), true],
    ['chat run, cancel accepted', 'chat', true, cancelRecord('pending'), cancelRecord('accepted'), false],
    ['compact run, cancel rejected', 'compact', false, cancelRecord('pending'), cancelRecord('none'), false],
    ['chat run, cancel rejected', 'chat', false, cancelRecord('pending'), cancelRecord('none'), false],
    [
      'compact run, a duplicate cancel rejected after one was accepted',
      'compact',
      false,
      cancelRecord('accepted'),
      cancelRecord('accepted'),
      false,
    ],
    [
      'chat run, a duplicate cancel rejected after one was accepted',
      'chat',
      false,
      cancelRecord('accepted'),
      cancelRecord('accepted'),
      false,
    ],
  ];
  const running = liveState(callingTool, toolOutput);
  for (const [name, kind, accepted, cancel, expectedCancel, abort] of cases) {
    const settled = settleCancel(running, kind, answer(accepted), cancel);
    assert.deepEqual(settled.cancel, expectedCancel, name);
    assert.equal(settled.abort, abort, name);
    assert.equal(settled.state, running, `${name}: nothing to settle leaves the timeline as is`);
    const afterFailure = settleFailedStream(settled.state, settled.cancel, 'late failure', 200);
    assert.deepEqual(
      errorTexts(afterFailure.state.items),
      settled.cancel.status === 'none' ? ['late failure'] : [],
      `${name}: error card once the stream then fails`,
    );
  }
});

test('a failure swallowed while a cancel was pending is re-reported exactly once when the cancel is rejected and stays silent when it is accepted', () => {
  assert.deepEqual(createCancelRecord(), cancelRecord('none'));
  const window = requestCancel(createCancelRecord());
  assert.deepEqual(window, cancelRecord('pending'));
  assert.deepEqual(
    requestCancel(cancelRecord('pending', 'kept')),
    cancelRecord('pending', 'kept'),
    'asking again keeps what was swallowed',
  );
  assert.deepEqual(requestCancel(cancelRecord('accepted')), cancelRecord('accepted'), 'an accepted cancel stays closed');

  const running = liveState(callingTool, toolOutput);
  const swallowed = settleFailedStream(running, window, 'HTTP 500: upstream failed', 200);
  assert.deepEqual(errorTexts(swallowed.state.items), []);
  assert.deepEqual(swallowed.cancel, cancelRecord('pending', 'HTTP 500: upstream failed'));

  for (const kind of ['chat', 'compact'] as const) {
    const rejected = settleCancel(swallowed.state, kind, answer(false), swallowed.cancel);
    assert.deepEqual(errorTexts(rejected.state.items), ['HTTP 500: upstream failed'], `${kind}: one card`);
    assert.deepEqual(rejected.state.items.slice(0, -1), swallowed.state.items, `${kind}: only the card is appended`);
    assert.equal(rejected.abort, false);
    assert.deepEqual(rejected.cancel, cancelRecord('none'));

    const again = settleCancel(rejected.state, kind, answer(false), rejected.cancel);
    assert.equal(again.state, rejected.state, `${kind}: a repeated answer must not repeat the card`);

    const accepted = settleCancel(swallowed.state, kind, answer(true), swallowed.cancel);
    assert.equal(accepted.state, swallowed.state, `${kind}: an accepted cancel keeps the silent stop`);
    assert.deepEqual(accepted.cancel, cancelRecord('accepted'));
    assert.equal(accepted.abort, kind === 'compact');

    const lateFailure = settleFailedStream(accepted.state, accepted.cancel, 'run: context canceled', 220);
    assert.deepEqual(errorTexts(lateFailure.state.items), [], `${kind}: the cancellation's own error stays silent`);
    const duplicateRejected = settleCancel(lateFailure.state, kind, answer(false), lateFailure.cancel);
    assert.equal(
      duplicateRejected.state,
      lateFailure.state,
      `${kind}: a rejected duplicate must not resurrect a failure that arrived after the cancel was accepted`,
    );
    assert.deepEqual(duplicateRejected.cancel, cancelRecord('accepted'));
  }

  const lastWins = settleFailedStream(swallowed.state, swallowed.cancel, 'Stream closed before the run finished', 210);
  assert.deepEqual(errorTexts(settleCancel(lastWins.state, 'chat', answer(false), lastWins.cancel).state.items), [
    'Stream closed before the run finished',
  ]);

  const nameless = settleFailedStream(running, window, undefined, 200);
  assert.deepEqual(errorTexts(settleCancel(nameless.state, 'chat', answer(false), nameless.cancel).state.items), [
    'Unknown error',
  ]);
});

test('a rejected Stop releases a swallowed failure only while the run it stopped is still the one on screen', () => {
  const window = requestCancel(createCancelRecord());
  const running = liveState(callingTool, toolOutput);
  const swallowed = settleFailedStream(running, window, 'HTTP 500: upstream failed', 200);

  const sameRun = settleCancel(swallowed.state, 'chat', answer(false, true), swallowed.cancel);
  assert.deepEqual(errorTexts(sameRun.state.items), ['HTTP 500: upstream failed']);

  const newerRun = liveState(thinking);
  const gone = settleCancel(
    newerRun,
    'chat',
    answer(false, false),
    cancelRecord('pending', 'HTTP 500: upstream failed'),
  );
  assert.equal(gone.state, newerRun, 'the card is dropped instead of being appended to a newer run');
  assert.equal(gone.state.activeThinkingId, newerRun.activeThinkingId, 'the newer run is left untouched');
  assert.deepEqual(gone.cancel, cancelRecord('none'), 'the dropped failure leaves nothing for a later answer to release');
  assert.equal(gone.abort, false);
});
