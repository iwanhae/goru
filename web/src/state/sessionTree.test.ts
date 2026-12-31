import test from 'node:test';
import assert from 'node:assert/strict';
import {
  ancestorIds,
  buildSessionTree,
  sessionStatus,
  visibleSessionNodes,
} from './sessionTree.ts';
import type { SessionStatus, SessionSummary } from './types.ts';

const summary = (
  id: string,
  overrides: Partial<SessionSummary> = {},
): SessionSummary => ({
  id,
  title: id,
  shell: 'auto',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...overrides,
});

test('buildSessionTree nests children under parents, promotes orphans and cycles to roots, and orders deterministically', () => {
  const sessions: SessionSummary[] = [
    summary('parent-old', { updated_at: '2026-01-01T00:00:01Z' }),
    summary('parent-new', { updated_at: '2026-01-01T00:00:05Z' }),
    summary('child-b', {
      parent_id: 'parent-old',
      updated_at: '2026-01-01T00:00:03Z',
      created_at: '2026-01-01T00:00:02Z',
    }),
    summary('child-a', {
      parent_id: 'parent-old',
      updated_at: '2026-01-01T00:00:03Z',
      created_at: '2026-01-01T00:00:04Z',
    }),
    summary('grandchild', { parent_id: 'child-a', updated_at: '2026-01-01T00:00:04Z' }),
    summary('orphan', { parent_id: 'missing-parent', updated_at: '2026-01-01T00:00:02Z' }),
    summary('cycle-a', { parent_id: 'cycle-b' }),
    summary('cycle-b', { parent_id: 'cycle-a' }),
  ];

  const tree = buildSessionTree(sessions);
  assert.deepEqual(
    tree.roots.map((node) => node.session.id),
    ['parent-new', 'orphan', 'parent-old', 'cycle-a'],
  );
  assert.deepEqual(
    tree.roots[2].children.map((node) => node.session.id),
    ['child-a', 'child-b'],
  );
  assert.deepEqual(
    tree.roots[2].children[0].children.map((node) => [node.session.id, node.depth]),
    [['grandchild', 2]],
  );
  const orphan = tree.roots[1];
  assert.equal(orphan.depth, 0);
  assert.equal(orphan.parentId, undefined);
  assert.deepEqual(
    tree.flattened.map((node) => [node.session.id, node.depth]),
    [
      ['parent-new', 0],
      ['orphan', 0],
      ['parent-old', 0],
      ['child-a', 1],
      ['grandchild', 2],
      ['child-b', 1],
      ['cycle-a', 0],
      ['cycle-b', 1],
    ],
  );
  assert.equal(tree.byId.get('grandchild')?.parentId, 'child-a');
  assert.equal(ancestorIds(tree, 'grandchild').length, 2);
  assert.deepEqual(ancestorIds(tree, 'parent-old'), []);
});

test('buildSessionTree propagates the most active status from descendants and collapsing hides descendants only', () => {
  const sessions: SessionSummary[] = [
    summary('parent-idle'),
    summary('parent-queued', { status: 'queued' }),
    summary('child-running', { parent_id: 'parent-idle', status: 'running' }),
    summary('parent-running', { status: 'running' }),
    summary('child-queued', { parent_id: 'parent-running', status: 'queued' }),
    summary('idle-child', { parent_id: 'parent-queued', status: 'idle' }),
    summary('sibling'),
  ];
  const tree = buildSessionTree(sessions);
  const statusOf = (id: string): SessionStatus | undefined => tree.byId.get(id)?.status;
  assert.equal(statusOf('parent-idle'), 'running');
  assert.equal(statusOf('parent-running'), 'running');
  assert.equal(statusOf('parent-queued'), 'queued');
  assert.equal(statusOf('idle-child'), 'idle');
  assert.equal(statusOf('sibling'), 'idle');
  assert.equal(sessionStatus(summary('plain')), 'idle');

  const visible = visibleSessionNodes(tree, new Set(['parent-idle', 'parent-running']));
  assert.deepEqual(
    visible.map((node) => node.session.id),
    ['parent-idle', 'parent-queued', 'idle-child', 'parent-running', 'sibling'],
  );
  assert.equal(visibleSessionNodes(tree, new Set()).length, tree.flattened.length);
});
