import test from 'node:test';
import assert from 'node:assert/strict';
import { applyRecords } from './recordProjection.ts';
import { createTimelineFromRecords } from './restore.ts';
import { createInitialTimelineState, reduceAgentEvent } from './timeline.ts';
import { runStatusFromRun, timelineFromDetail } from './timelineFromDetail.ts';
import type { Record as SessionRecord, SessionDetail, TimelineItem } from './types.ts';

const stamp = (seconds: number): string => new Date(seconds * 1000).toISOString();

const record = {
  meta: (
    overrides: Partial<Omit<Extract<SessionRecord, { kind: 'meta' }>, 'kind' | 'ts'>> = {},
    ts = stamp(0),
  ) =>
    ({
      kind: 'meta',
      ts,
      schema: 4,
      id: 's1',
      title: 'Session',
      shell: 'bash',
      created_at: stamp(0),
      ...overrides,
    }) as Extract<SessionRecord, { kind: 'meta' }>,
  user: (text: string, ts = stamp(1)) =>
    ({ kind: 'user', ts, text }) as Extract<SessionRecord, { kind: 'user' }>,
  model: (
    fields: Partial<Extract<SessionRecord, { kind: 'model' }>> = {},
    ts = stamp(2),
  ) =>
    ({
      kind: 'model',
      ts,
      text: '',
      reasoning: '',
      tool_calls: [],
      ...fields,
    }) as Extract<SessionRecord, { kind: 'model' }>,
  tool: (
    fields: Partial<Extract<SessionRecord, { kind: 'tool' }>> = {},
    ts = stamp(3),
  ) =>
    ({
      kind: 'tool',
      ts,
      call_id: 'c1',
      name: 'bash',
      content: '',
      is_error: false,
      ...fields,
    }) as Extract<SessionRecord, { kind: 'tool' }>,
  compaction: (
    fields: Partial<Extract<SessionRecord, { kind: 'compaction' }>> = {},
    ts = stamp(4),
  ) =>
    ({
      kind: 'compaction',
      ts,
      id: 'cmp1',
      trigger: 'manual',
      summary: 'summary',
      first_kept: 0,
      tokens_before: 100,
      ...fields,
    }) as Extract<SessionRecord, { kind: 'compaction' }>,
  system: (
    variant: 'compact_request' | 'subagent_result' | 'error' | 'interrupted' | 'canceled',
    fields: { [key: string]: unknown } = {},
    ts = stamp(5),
  ) => ({ kind: 'system', ts, variant, ...fields }) as Extract<SessionRecord, { kind: 'system' }>,
};

const kinds = (items: TimelineItem[]) => items.map((item) => item.kind);

test('records project in order, skip meta, match tool calls, and reset context tokens on compaction', () => {
  const records: SessionRecord[] = [
    record.meta(),
    record.user('run it', stamp(1)),
    record.model(
      {
        reasoning: 'plan',
        text: 'calling',
        tool_calls: [{ id: 'c1', name: 'bash', arguments: '{"command":"ls"}' }],
        usage: { total_tokens: 321 },
      },
      stamp(2),
    ),
    record.tool({ content: 'ok', duration_ms: 17 }, stamp(3)),
    record.model({ text: 'finished', usage: { total_tokens: 240 } }, stamp(4)),
    record.compaction({ summary: 'compacted' }, stamp(5)),
  ];
  const state = createTimelineFromRecords(records, 9999, false);
  assert.deepEqual(kinds(state.items), ['user', 'thinking', 'assistant', 'tool', 'assistant', 'compaction']);
  assert.equal(state.items[0].kind === 'user' && state.items[0].text, 'run it');
  const tool = state.items[3];
  assert.ok(tool.kind === 'tool');
  assert.equal(tool.toolCallId, 'c1');
  assert.equal(tool.output, 'ok');
  assert.equal(tool.status, 'ok');
  assert.equal(tool.durationMs, 17);
  const drawer = state.items[5];
  assert.ok(drawer.kind === 'compaction');
  assert.equal(drawer.summary, 'compacted');
  assert.equal(drawer.tokensBefore, 100);
  assert.equal(state.contextTokens, 0);
  const ids = state.items.map((item) => item.id);
  assert.equal(new Set(ids).size, ids.length);
});

test('system records map to error cards, muted cancel notices, conditional compact instructions, and full-body results', () => {
  const records: SessionRecord[] = [
    record.system('error', { message: 'boom' }, stamp(1)),
    record.system('interrupted', { message: 'restart' }, stamp(2)),
    record.system('canceled', { message: 'canceled by user' }, stamp(3)),
    record.system('compact_request', { instructions: '   ' }, stamp(4)),
    record.system('compact_request', { instructions: 'keep decisions' }, stamp(5)),
    record.system('subagent_result', {
      child: 'child-1',
      result_seq: 7,
      agent: 'general',
      title: 'Inspect',
      status: 'completed',
      content: 'Full **body** result',
      bytes: 21,
    }, stamp(6)),
  ];
  const state = createTimelineFromRecords(records, 9999, false);
  assert.deepEqual(kinds(state.items), ['error', 'error', 'notice', 'notice', 'notification']);
  assert.equal(state.items[0].kind === 'error' && state.items[0].text, 'boom');
  assert.equal(state.items[1].kind === 'error' && state.items[1].text, 'restart');
  const canceled = state.items[2];
  assert.ok(canceled.kind === 'notice');
  assert.equal(canceled.variant, 'canceled');
  assert.equal(canceled.text, 'canceled by user');
  const instructions = state.items[3];
  assert.ok(instructions.kind === 'notice');
  assert.equal(instructions.variant, 'compact_request');
  assert.equal(instructions.text, 'keep decisions');
  const result = state.items[4];
  assert.ok(result.kind === 'notification');
  assert.equal(result.text, 'Full **body** result');
  assert.equal(result.childId, 'child-1');
  assert.equal(result.agent, 'general');
  assert.equal(result.title, 'Inspect');
  assert.equal(result.status, 'completed');
  assert.equal(result.outputBytes, 21);
  assert.equal(result.isError, false);
  assert.deepEqual(Object.keys(result).sort(), [
    'agent',
    'childId',
    'id',
    'isError',
    'kind',
    'outputBytes',
    'status',
    'text',
    'title',
  ]);
});

test('unanswered tool calls stay running in an active snapshot and close when idle', () => {
  const records: SessionRecord[] = [
    record.model(
      { tool_calls: [{ id: 'c1', name: 'bash', arguments: '{}' }] },
      stamp(1),
    ),
  ];
  const running = createTimelineFromRecords(records, 9999, true);
  const runningTool = running.items.find((item) => item.kind === 'tool');
  assert.ok(runningTool && runningTool.kind === 'tool');
  assert.equal(runningTool.status, 'running');
  const renamed = applyRecords(running, [record.meta({ title: 'Renamed' }, stamp(2))], 9999);
  const renamedTool = renamed.items.find((item) => item.kind === 'tool');
  assert.ok(renamedTool && renamedTool.kind === 'tool');
  assert.equal(renamedTool.status, 'running');

  const idle = createTimelineFromRecords(records, 9999, false);
  const idleTool = idle.items.find((item) => item.kind === 'tool');
  assert.ok(idleTool && idleTool.kind === 'tool');
  assert.equal(idleTool.status, 'error');
  assert.equal(idleTool.output, '[Interrupted before the tool ran]');
});

test('appended records reconcile streamed reasoning, assistant text, and live tools without duplicates', () => {
  let state = createInitialTimelineState();
  state = reduceAgentEvent(state, { type: 'step_start' }, { now: 10 }).state;
  state = reduceAgentEvent(state, { type: 'reasoning_delta', text: 'plan' }, { now: 11 }).state;
  state = reduceAgentEvent(state, { type: 'assistant_delta', text: 'part' }, { now: 12 }).state;
  state = applyRecords(
    state,
    [
      record.model(
        {
          reasoning: 'plan',
          text: 'full answer',
          tool_calls: [{ id: 'c1', name: 'bash', arguments: '{}' }],
          usage: { total_tokens: 123 },
        },
        stamp(14),
      ),
    ],
    14_000,
  );
  const thinking = state.items.filter((item) => item.kind === 'thinking');
  assert.equal(thinking.length, 1);
  const assistants = state.items.filter((item) => item.kind === 'assistant');
  assert.equal(assistants.length, 1);
  assert.ok(assistants[0].kind === 'assistant');
  assert.equal(assistants[0].text, 'full answer');
  assert.equal(assistants[0].streaming, false);
  assert.equal(state.contextTokens, 123);

  state = reduceAgentEvent(
    state,
    { type: 'tool_call', tool_call_id: 'c1', tool_name: 'bash', arguments: '{}' },
    { now: 13 },
  ).state;
  const tools = state.items.filter((item) => item.kind === 'tool');
  assert.equal(tools.length, 1);

  state = applyRecords(
    state,
    [record.tool({ content: 'done', is_error: true }, stamp(15))],
    15_000,
  );
  const toolsAfter = state.items.filter((item) => item.kind === 'tool');
  assert.equal(toolsAfter.length, 1);
  assert.ok(toolsAfter[0].kind === 'tool');
  assert.equal(toolsAfter[0].status, 'error');
  assert.equal(toolsAfter[0].output, 'done');
});

test('detail snapshots restore status, active run, queued inputs, and pending records', () => {
  const detail: SessionDetail = {
    id: 's1',
    title: 'Session',
    shell: 'bash',
    context_window: 128000,
    created_at: stamp(0),
    updated_at: stamp(2),
    status: 'running',
    records: [
      record.meta(),
      record.user('queued already committed', stamp(1)),
      record.model(
        {
          tool_calls: [{ id: 'c1', name: 'bash', arguments: '{}' }],
        },
        stamp(2),
      ),
    ],
    active_run: {
      id: 'run-1',
      kind: 'chat',
      step: 2,
      max_steps: 8,
      started_at: stamp(1),
      in_flight: { tool: 'bash' },
    },
    queued_inputs: [{ id: 'in-2', kind: 'chat', text: 'later', seq: 4 }],
  };
  const state = timelineFromDetail(detail, 5000, 12);
  assert.equal(state.status, 'running');
  assert.deepEqual(state.queuedInputs, detail.queued_inputs);
  assert.deepEqual(state.runStatus, {
    step: 2,
    maxSteps: 8,
    phase: 'tool',
    startedAt: Date.parse(stamp(1)),
    toolName: 'bash',
  });
  const tool = state.items.find((item) => item.kind === 'tool');
  assert.ok(tool && tool.kind === 'tool' && tool.status === 'running');
});

test('runStatusFromRun derives model, tool, and compact phases with fallbacks', () => {
  const startedAt = stamp(1);
  assert.equal(runStatusFromRun(undefined, 100, 5), null);
  assert.deepEqual(
    runStatusFromRun({ id: 'r1', kind: 'chat', step: 2, max_steps: 9, started_at: startedAt }, 100, 5),
    { step: 2, maxSteps: 9, phase: 'model', startedAt: Date.parse(startedAt) },
  );
  assert.deepEqual(
    runStatusFromRun(
      { id: 'r2', kind: 'chat', in_flight: { tool: 'shell' } },
      123,
      7,
    ),
    { step: 1, maxSteps: 7, phase: 'tool', startedAt: 123, toolName: 'shell' },
  );
  assert.deepEqual(
    runStatusFromRun({ id: 'r3', kind: 'compact' }, 200, 4),
    { step: 1, maxSteps: 4, phase: 'compact', startedAt: 200 },
  );
});
