import test from 'node:test';
import assert from 'node:assert/strict';
import {
  createResourceListState,
  resetResourceListOnLoad,
  type ResourceListState,
} from './settingsResource.ts';

test('accepted load resets resource list local state and same generation keeps it', () => {
  const initial = createResourceListState<string>();
  const populated: ResourceListState<string> = {
    banner: { message: 'Provider "one" saved.' },
    deleteDialog: {
      kind: 'confirm',
      target: 'one',
      blocker: null,
      warning: 'session warning',
    },
    deleting: true,
    deleteError: 'delete failed',
    focusListTick: 2,
  };
  const same = resetResourceListOnLoad(populated, 3, 3);
  assert.deepEqual(same, populated);
  const reset = resetResourceListOnLoad(populated, 3, 4);
  assert.deepEqual(reset, initial);
});
