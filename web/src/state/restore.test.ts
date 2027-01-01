import test from 'node:test';
import assert from 'node:assert/strict';
import { createTimelineFromSession } from './timeline.ts';
import type { CompactionEntry, StoredMessage } from './types.ts';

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
