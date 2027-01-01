import test from 'node:test';
import assert from 'node:assert/strict';
import {
  EMPTY_CONTEXT_WINDOW_STATE,
  applyContextWindowUpdate,
  deriveContextWindow,
} from './contextMetrics.ts';

test('context window updates are dropped when their target differs from the active target', () => {
  const active = { sessionId: 's1', model: 'fast' };
  const update = { contextWindow: 64000, isDefault: false };

  assert.equal(
    applyContextWindowUpdate(
      EMPTY_CONTEXT_WINDOW_STATE,
      { update, target: { sessionId: 's0', model: 'fast' } },
      active,
    ),
    EMPTY_CONTEXT_WINDOW_STATE,
  );
  assert.equal(
    applyContextWindowUpdate(
      EMPTY_CONTEXT_WINDOW_STATE,
      { update, target: { sessionId: 's1', model: 'slow' } },
      active,
    ),
    EMPTY_CONTEXT_WINDOW_STATE,
  );
  assert.equal(
    applyContextWindowUpdate(EMPTY_CONTEXT_WINDOW_STATE, null, active),
    EMPTY_CONTEXT_WINDOW_STATE,
  );

  const accepted = applyContextWindowUpdate(
    EMPTY_CONTEXT_WINDOW_STATE,
    { update, target: { sessionId: 's1', model: 'fast' } },
    active,
  );
  assert.deepEqual(accepted, {
    update,
    target: { sessionId: 's1', model: 'fast' },
  });
});

test('a stale detail target cannot replace a saved active context window', () => {
  const active = { sessionId: 's1', model: 'fast' };
  const saved = { contextWindow: 32000, isDefault: false };
  const staleDetail = { contextWindow: 128000, isDefault: true };

  const savedState = applyContextWindowUpdate(
    EMPTY_CONTEXT_WINDOW_STATE,
    { update: saved, target: { sessionId: 's1', model: 'fast' } },
    active,
  );
  const afterStaleDetail = applyContextWindowUpdate(
    savedState,
    { update: staleDetail, target: { sessionId: 's1', model: 'old-model' } },
    active,
  );
  assert.equal(afterStaleDetail, savedState);

  const freshDetail = applyContextWindowUpdate(
    savedState,
    { update: staleDetail, target: { sessionId: 's1', model: 'fast' } },
    active,
  );
  assert.deepEqual(freshDetail.update, staleDetail);
});

test('deriveContextWindow maps positive server windows and rejects missing values', () => {
  assert.deepEqual(deriveContextWindow({ context_window: 32000 }), {
    contextWindow: 32000,
    isDefault: false,
  });
  assert.deepEqual(deriveContextWindow({ context_window: 64000, context_window_default: true }), {
    contextWindow: 64000,
    isDefault: true,
  });
  assert.equal(deriveContextWindow(undefined), null);
  assert.equal(deriveContextWindow({ context_window: 0 }), null);
  assert.equal(deriveContextWindow({ context_window: Number.NaN }), null);
});
