import test from 'node:test';
import assert from 'node:assert/strict';
import { errorMessage } from './errors.ts';

test('errorMessage unwraps Error instances and stringifies every other rejection reason', () => {
  assert.equal(errorMessage(new Error('boom')), 'boom');
  assert.equal(errorMessage(new TypeError('bad type')), 'bad type');
  assert.equal(errorMessage(new SyntaxError('bad json')), 'bad json');
  assert.equal(errorMessage(new Error('outer', { cause: new Error('inner') })), 'outer');
  assert.equal(errorMessage(new RangeError('')), '');
  assert.equal(errorMessage('plain text'), 'plain text');
  assert.equal(errorMessage(42), '42');
  assert.equal(errorMessage(true), 'true');
  assert.equal(errorMessage(undefined), 'undefined');
  assert.equal(errorMessage(null), 'null');
  assert.equal(errorMessage({ toString: () => 'stringified' }), 'stringified');
  assert.equal(errorMessage({}), '[object Object]');
  assert.equal(errorMessage(['a', 'b']), 'a,b');
});
