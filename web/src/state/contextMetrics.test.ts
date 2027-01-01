import test from 'node:test';
import assert from 'node:assert/strict';
import {
  EMPTY_CONTEXT_WINDOW_STATE,
  applyContextWindowUpdate,
  deriveContextWindow,
  sameContextWindowTarget,
} from './contextMetrics.ts';

test('context window updates apply only to the active session and model target', () => {
  const active = { sessionId: 's1', model: 'fast' };
  const update = { contextWindow: 64000, isDefault: false };

  assert.equal(
    applyContextWindowUpdate(
      EMPTY_CONTEXT_WINDOW_STATE,
      update,
      'config',
      { sessionId: 's0', model: 'fast' },
      active,
    ),
    EMPTY_CONTEXT_WINDOW_STATE,
  );

  const configured = applyContextWindowUpdate(
    EMPTY_CONTEXT_WINDOW_STATE,
    update,
    'config',
    active,
    active,
  );
  assert.deepEqual(configured, { update, origin: 'config', target: active });

  assert.equal(
    applyContextWindowUpdate(
      configured,
      { contextWindow: 128000, isDefault: true },
      'detail',
      { sessionId: 's2', model: 'fast' },
      active,
    ),
    configured,
  );

  const observed = applyContextWindowUpdate(
    configured,
    { contextWindow: 128000, isDefault: true },
    'detail',
    active,
    active,
  );
  assert.deepEqual(observed, {
    update: { contextWindow: 128000, isDefault: true },
    origin: 'detail',
    target: active,
  });

  const saved = applyContextWindowUpdate(
    observed,
    { contextWindow: 32000, isDefault: false },
    'settings',
    active,
    active,
  );
  assert.deepEqual(saved.update, { contextWindow: 32000, isDefault: false });
  assert.deepEqual(configured.update, update);
});

test('context window targets compare session and model together', () => {
  assert.equal(
    sameContextWindowTarget({ sessionId: 's1', model: 'm1' }, { sessionId: 's1', model: 'm1' }),
    true,
  );
  assert.equal(
    sameContextWindowTarget({ sessionId: 's1', model: 'm1' }, { sessionId: 's2', model: 'm1' }),
    false,
  );
  assert.equal(
    sameContextWindowTarget({ sessionId: 's1', model: 'm1' }, { sessionId: 's1', model: 'm2' }),
    false,
  );
  assert.equal(
    sameContextWindowTarget({ sessionId: null, model: '' }, { sessionId: null, model: '' }),
    true,
  );
  assert.deepEqual(deriveContextWindow({ context_window: 32000 }), {
    contextWindow: 32000,
    isDefault: false,
  });
});
