import test from 'node:test';
import assert from 'node:assert/strict';
import { errorMessage } from './errors.ts';

test('errorMessage unwraps Error instances and stringifies every other rejection reason', () => {
  assert.equal(errorMessage(new Error('boom')), 'boom');
  assert.equal(errorMessage(new Error('')), '');
  assert.equal(errorMessage('plain text'), 'plain text');
  assert.equal(errorMessage({ toString: () => 'stringified' }), 'stringified');
});
