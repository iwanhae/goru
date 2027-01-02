import test from 'node:test';
import assert from 'node:assert/strict';
import { composerFocusDecision } from './composerFocus.ts';

test('composer focus waits while locked or a dialog is active and does not consume the request', () => {
  const base = {
    request: 1,
    consumed: 0,
    locked: false,
    dialogOpen: false,
    activeInDialog: false,
  };
  assert.equal(composerFocusDecision({ ...base, locked: true }), 'wait');
  assert.equal(composerFocusDecision({ ...base, dialogOpen: true }), 'wait');
  assert.equal(composerFocusDecision({ ...base, activeInDialog: true }), 'wait');
  assert.equal(composerFocusDecision(base), 'focus');

  const pending = { ...base, request: 2, consumed: 1, dialogOpen: true };
  assert.equal(composerFocusDecision(pending), 'wait');
  assert.equal(composerFocusDecision({ ...pending, dialogOpen: false }), 'focus');
  assert.equal(composerFocusDecision({ ...base, consumed: 1 }), 'done');
});
