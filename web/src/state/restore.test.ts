import test from 'node:test';
import assert from 'node:assert/strict';
import { messagesToTimeline } from './restore.ts';
import type { CompactionEntry, StoredMessage } from './types.ts';

test('a subagent_result user message restores as a notification card with parsed metadata and clean body, keeping compaction order', () => {
  const messages: StoredMessage[] = [
    { role: 'user', content: 'delegate this' },
    {
      role: 'user',
      kind: 'subagent_result',
      content:
        '<subagent-result task_id="child-1" agent="general" title="Inspect &amp; report">\nFound **two** issues.\n</subagent-result>',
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

  const items = messagesToTimeline(messages, compactions, 9999);
  assert.deepEqual(
    items.map((item) => item.kind),
    ['user', 'compaction', 'notification', 'thinking', 'assistant'],
  );
  assert.equal(items.filter((item) => item.kind === 'user').length, 1);
  assert.deepEqual(items[2], {
    id: 'notif-r-3',
    kind: 'notification',
    text: 'Found **two** issues.',
    childId: 'child-1',
    agent: 'general',
    title: 'Inspect & report',
    isError: false,
  });
  const thinking = items[3];
  assert.ok(thinking.kind === 'thinking' && !thinking.active);
  assert.equal(thinking.startedAt, Date.parse('2026-01-01T00:00:02Z'));
  assert.equal(thinking.endedAt, Date.parse('2026-01-01T00:00:04Z'));
});

test('subagent notifications stay cards when the wrapper is absent or the task failed', () => {
  const messages: StoredMessage[] = [
    {
      role: 'user',
      kind: 'subagent_result',
      content: "Task failed: permission denied",
      is_error: true,
    },
    {
      role: 'user',
      kind: 'subagent_result',
      content: "<subagent-result task_id='child-2' agent='reviewer'>\nLooks good.\n</subagent-result>",
    },
    { role: 'user', content: 'ordinary message' },
  ];

  const items = messagesToTimeline(messages);
  assert.deepEqual(
    items.map((item) => item.kind),
    ['notification', 'notification', 'user'],
  );
  assert.ok(items[0].kind === 'notification');
  assert.equal(items[0].text, 'Task failed: permission denied');
  assert.equal(items[0].isError, true);
  assert.equal(items[0].childId, undefined);
  assert.ok(items[1].kind === 'notification');
  assert.deepEqual(
    [items[1].childId, items[1].agent, items[1].title, items[1].text, items[1].isError],
    ['child-2', 'reviewer', undefined, 'Looks good.', false],
  );
  assert.ok(items[2].kind === 'user');
  assert.equal(items[2].text, 'ordinary message');
});
