import test from 'node:test';
import assert from 'node:assert/strict';
import {
  appendErrorMessage,
  createInitialTimelineState,
  finalizeStream,
  reduceAgentEvent,
  setRunStatus,
} from './timeline.ts';
import { failureText } from './timelineItems.ts';
import type { AgentEvent, TimelineItem } from './types.ts';


const INTERRUPTED_TOOL_NOTE = '[Stream ended before the tool reported a result]';
const LIVE_OUTPUT_TAIL_CHARS = 50 * 1024;

const toolsOf = (items: TimelineItem[]) =>
  items.flatMap((item) => (item.kind === 'tool' ? [item] : []));

test('initial state stays immutable and error helpers append without changing status', () => {
  const initial = createInitialTimelineState();
  assert.deepEqual(initial.items, []);
  assert.equal(initial.runStatus, null);
  assert.equal(initial.contextTokens, 0);
  assert.equal(initial.status, 'idle');
  assert.deepEqual(initial.queuedInputs, []);

  const failed = appendErrorMessage(initial, 'something failed');
  assert.equal(initial.items.length, 0);
  assert.equal(failed.items.length, 1);
  const item = failed.items[0];
  assert.equal(item.kind, 'error');
  if (item.kind === 'error') assert.equal(item.text, 'something failed');
  assert.equal(failed.status, 'idle');
  assert.equal(setRunStatus(failed, null).runStatus, null);
  assert.equal(failureText('HTTP 500: upstream failed'), 'HTTP 500: upstream failed');
  assert.equal(failureText(undefined), 'Unknown error');
});

test('streaming reasoning and assistant deltas close the thinking block and append to the assistant', () => {
  let state = createInitialTimelineState();
  state = reduceAgentEvent(state, { type: 'step_start', step: 1, max_steps: 5 }, { now: 100 }).state;
  assert.deepEqual(state.runStatus, { step: 1, maxSteps: 5, phase: 'model', startedAt: 100 });

  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'plan ' }, { now: 110 }).state;
  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'more' }, { now: 111 }).state;
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'Hel' }, { now: 120 }).state;
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'lo' }, { now: 121 }).state;

  assert.equal(state.items.length, 2);
  const thinking = state.items[0];
  assert.ok(thinking.kind === 'thinking' && !thinking.active);
  assert.equal(thinking.text, 'plan more');
  assert.equal(thinking.endedAt, 120);
  const assistant = state.items[1];
  assert.ok(assistant.kind === 'assistant');
  assert.equal(assistant.text, 'Hello');
  assert.equal(assistant.streaming, true);
});

test('finalizeStream closes streaming blocks and interrupts running tools', () => {
  let state = createInitialTimelineState();
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'working' }, { now: 130 }).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c1', tool_name: 'bash', arguments: '{"command":"ls"}' },
    { now: 131 },
  ).state;
  state = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'c1', output: 'partial output' },
    { now: 132 },
  ).state;

  const finalized = finalizeStream(state, 300);
  assert.equal(finalized.activeAssistantId, null);
  const assistant = finalized.items.find((item) => item.kind === 'assistant');
  assert.ok(assistant && assistant.kind === 'assistant' && !assistant.streaming);
  const tool = toolsOf(finalized.items)[0];
  assert.equal(tool.status, 'error');
  assert.equal(tool.output, `partial output\n${INTERRUPTED_TOOL_NOTE}`);
  assert.equal(finalizeStream(finalized, 400), finalized);
});

test('tool events match calls by id, cap live output, and update status, output, and duration', () => {
  let state = createInitialTimelineState();
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c-big', tool_name: 'bash', arguments: '{"command":"cat"}' },
    { now: 100, defaultMaxSteps: 4 },
  ).state;
  const originalId = toolsOf(state.items)[0].id;
  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c-big', tool_name: 'rg', arguments: '{"pattern":"x"}' },
    { now: 101 },
  ).state;
  assert.equal(toolsOf(state.items).length, 1);
  assert.equal(toolsOf(state.items)[0].id, originalId);
  assert.equal(toolsOf(state.items)[0].toolName, 'rg');
  assert.equal(state.runStatus?.phase, 'tool');
  assert.equal(state.runStatus?.toolName, 'rg');

  const ignored = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'unknown', output: 'ignored' },
    { now: 102 },
  );
  assert.equal(ignored.state, state);

  const chunkA = 'A'.repeat(LIVE_OUTPUT_TAIL_CHARS - 10);
  state = reduceAgentEvent(
    state,
    { type: 'tool_output_delta', tool_call_id: 'c-big', output: chunkA + 'B'.repeat(25) },
    { now: 103 },
  ).state;
  assert.equal(toolsOf(state.items)[0].output.length, LIVE_OUTPUT_TAIL_CHARS);

  state = reduceAgentEvent(
    state,
    {
      type: 'tool_result',
      tool_call_id: 'c-big',
      output: 'full result',
      is_error: false,
      duration_ms: 42,
    },
    { now: 104 },
  ).state;
  const finished = toolsOf(state.items)[0];
  assert.equal(finished.status, 'ok');
  assert.equal(finished.output, 'full result');
  assert.equal(finished.durationMs, 42);
});

test('usage events prefer context_tokens, fall back to usage totals, and report context windows', () => {
  let state = createInitialTimelineState();
  const first = reduceAgentEvent(state, {
    type: 'usage',
    context_tokens: 5000,
    usage: { total_tokens: 9000 },
    context_window: 200000,
    context_window_default: false,
  });
  state = first.state;
  assert.equal(state.contextTokens, 5000);
  assert.deepEqual(first.contextWindowUpdate, { contextWindow: 200000, isDefault: false });

  const second = reduceAgentEvent(state, {
    type: 'usage',
    usage: { prompt_tokens: 3000, completion_tokens: 1200 },
  });
  assert.equal(second.state.contextTokens, 4200);
  assert.equal(second.contextWindowUpdate, undefined);

  const zero = reduceAgentEvent(second.state, {
    type: 'usage',
    context_tokens: 0,
    usage: { total_tokens: 0 },
  });
  assert.equal(zero.state.contextTokens, 4200);
});

test('compaction events update the run phase while records supply compaction cards', () => {
  let state = createInitialTimelineState();
  state = reduceAgentEvent(state, { type: 'compaction_start' }, { now: 150, defaultMaxSteps: 10 }).state;
  assert.deepEqual(state.runStatus, { step: 1, maxSteps: 10, phase: 'compact', startedAt: 150 });
  state = reduceAgentEvent(state, { type: 'compaction_end' }, { now: 151 }).state;
  assert.equal(state.runStatus?.phase, 'model');
  assert.equal(state.items.length, 0);
});

test('agent error events finalize the stream without rendering a duplicate error card', () => {
  let state = createInitialTimelineState();
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'partial' }, { now: 10 }).state;
  state = reduceAgentEvent(state, { type: 'error', error: 'provider failed' }, { now: 11 }).state;
  const assistant = state.items.find((item) => item.kind === 'assistant');
  assert.ok(assistant && assistant.kind === 'assistant' && !assistant.streaming);
  assert.equal(state.items.some((item) => item.kind === 'error'), false);
});

test('unhandled agent event types fail loudly', () => {
  const state = createInitialTimelineState();
  assert.throws(
    () => reduceAgentEvent(state, { type: 'telemetry' } as unknown as AgentEvent),
    /Unsupported agent event: {"type":"telemetry"}/,
  );
});
