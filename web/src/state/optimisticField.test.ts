import test from 'node:test';
import assert from 'node:assert/strict';
import {
  applyPersistedSessionField,
  createFieldPatchQueue,
  createSessionFieldStore,
  sessionFieldView,
  setSessionFieldShown,
  settleFailedField,
  settleFailedSessionField,
  settlePersistedField,
  settlePersistedSessionField,
  type FieldPatch,
  type FieldSettlement,
  type FieldView,
} from './optimisticField.ts';

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

const deferred = <T,>() => {
  let resolve: (value: T) => void = () => undefined;
  let reject: (reason: unknown) => void = () => undefined;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
};

test('field patch queue persists the newest value per session in order and skips superseded values', async () => {
  const persisted: string[] = [];
  const failures: string[] = [];
  let outcome: (patch: FieldPatch<string>) => Promise<unknown> = async () => undefined;
  const queue = createFieldPatchQueue<string>(
    (patch) => {
      persisted.push(`${patch.sessionId}:${patch.value}`);
      return outcome(patch);
    },
    (patch, reason) => failures.push(`${patch.sessionId}:${patch.value}:${String(reason)}`),
  );

  queue.enqueue('s1', 'first');
  queue.enqueue('s1', 'second');
  await flush();
  assert.deepEqual(persisted, ['s1:second']);

  const gate = deferred<void>();
  outcome = (patch) => (patch.value === 'slow' ? gate.promise : Promise.resolve());
  queue.enqueue('s1', 'slow');
  await flush();
  queue.enqueue('s2', 'other-session');
  queue.enqueue('s1', 'after-slow');
  await flush();
  assert.deepEqual(persisted, ['s1:second', 's1:slow']);
  gate.resolve();
  await flush();
  assert.deepEqual(persisted, [
    's1:second',
    's1:slow',
    's2:other-session',
    's1:after-slow',
  ]);

  outcome = async (patch) => {
    if (patch.value === 'bad') throw new Error('HTTP 400: invalid value');
  };
  queue.enqueue('s2', 'bad');
  queue.enqueue('s3', 'bad');
  queue.enqueue('s3', 'good');
  await flush();
  assert.deepEqual(persisted.slice(-2), ['s2:bad', 's3:good']);
  assert.deepEqual(failures, ['s2:bad:Error: HTTP 400: invalid value']);
});

test('field patch queue reports whether a patch is still latest for its session after a newer value is queued', async () => {
  const gate = deferred<void>();
  const seen: Array<[string, boolean, boolean]> = [];
  const queue = createFieldPatchQueue<string>(
    async (patch) => {
      const before = queue.isLatest(patch);
      if (patch.value === 'slow') await gate.promise;
      seen.push([patch.value, before, queue.isLatest(patch)]);
    },
    () => undefined,
  );

  queue.enqueue('s1', 'slow');
  await flush();
  queue.enqueue('s1', 'next');
  queue.enqueue('s2', 'other');
  await flush();
  assert.deepEqual(seen, []);

  gate.resolve();
  await flush();
  assert.deepEqual(seen, [
    ['slow', true, false],
    ['next', true, true],
    ['other', true, true],
  ]);
});

test('a stale persisted value refreshes the baseline without replacing the newer shown value', async () => {
  const gates = new Map<string, ReturnType<typeof deferred<void>>>();
  const gateFor = (value: string) => {
    let gate = gates.get(value);
    if (!gate) {
      gate = deferred<void>();
      gates.set(value, gate);
    }
    return gate;
  };
  let view: FieldView<string> = {
    shown: { sessionId: 's1', value: 'a' },
    persisted: 'a',
  };
  const apply = (settlement: FieldSettlement<string>) => {
    view = {
      shown: {
        sessionId: 's1',
        value: settlement.shown ?? view.shown.value,
      },
      persisted: settlement.persisted ?? view.persisted,
    };
  };
  const queue = createFieldPatchQueue<string>(
    async (patch) => {
      await gateFor(patch.value).promise;
      apply(settlePersistedField(view, patch, patch.value, queue.isLatest(patch)));
    },
    (patch) => apply(settleFailedField(view, patch)),
  );
  const choose = (value: string) => {
    view = { ...view, shown: { sessionId: 's1', value } };
    queue.enqueue('s1', value);
  };

  choose('b');
  await flush();
  choose('c');
  gateFor('b').resolve();
  await flush();
  assert.equal(view.shown.value, 'c');
  assert.equal(view.persisted, 'b');

  gateFor('c').resolve();
  await flush();
  assert.deepEqual(view, { shown: { sessionId: 's1', value: 'c' }, persisted: 'c' });

  choose('d');
  await flush();
  view = { ...view, shown: { sessionId: 's1', value: 'a' } };
  gateFor('d').resolve();
  await flush();
  assert.deepEqual(view, {
    shown: { sessionId: 's1', value: 'd' },
    persisted: 'd',
  });

  choose('e');
  await flush();
  gateFor('e').reject(new Error('HTTP 400: invalid value'));
  await flush();
  assert.deepEqual(view, {
    shown: { sessionId: 's1', value: 'd' },
    persisted: 'd',
  });
});

test('field settlements update persisted state only for the active session and roll back only the failed shown value', () => {
  const visible: FieldView<string> = {
    shown: { sessionId: 's1', value: 'm2' },
    persisted: 'm1',
  };
  const before = structuredClone(visible);

  assert.deepEqual(
    settlePersistedField(visible, { sessionId: 's1', value: 'm2' }, 'm2-alias', true),
    { persisted: 'm2-alias' },
  );
  assert.deepEqual(
    settlePersistedField(visible, { sessionId: 's1', value: 'm2' }, 'm2', true, true),
    { persisted: 'm2', shown: 'm2' },
  );
  assert.deepEqual(
    settlePersistedField(
      { shown: { sessionId: 's1', value: 'm1' }, persisted: 'm1' },
      { sessionId: 's1', value: 'm2' },
      'm2',
      true,
    ),
    { persisted: 'm2', shown: 'm2' },
  );
  assert.deepEqual(
    settlePersistedField(
      { shown: { sessionId: 's1', value: 'm3' }, persisted: 'm1' },
      { sessionId: 's1', value: 'm2' },
      'm2',
      false,
    ),
    { persisted: 'm2' },
  );
  assert.deepEqual(
    settlePersistedField(visible, { sessionId: 's2', value: 'm2' }, 'm2', true),
    {},
  );

  assert.deepEqual(settleFailedField(visible, { sessionId: 's1', value: 'm2' }), {
    shown: 'm1',
  });
  assert.deepEqual(
    settleFailedField(
      { shown: { sessionId: 's1', value: 'm3' }, persisted: 'm1' },
      { sessionId: 's1', value: 'm2' },
    ),
    {},
  );
  assert.deepEqual(
    settleFailedField(
      { shown: { sessionId: 's2', value: 'm2' }, persisted: 'm1' },
      { sessionId: 's1', value: 'm2' },
    ),
    {},
  );
  assert.deepEqual(visible, before);
});

test('field patch queue reports pending patches per session until the latest write settles', async () => {
  const gate = deferred<void>();
  const queue = createFieldPatchQueue<string>(
    (patch) => (patch.value === 'slow' ? gate.promise : Promise.resolve()),
    () => undefined,
  );
  assert.equal(queue.isPending('s1'), false);
  queue.enqueue('s1', 'slow');
  queue.enqueue('s2', 'fast');
  assert.equal(queue.isPending('s1'), true);
  assert.equal(queue.isPending('s2'), true);
  await flush();
  assert.equal(queue.isPending('s2'), true);
  assert.equal(queue.isPending('s1'), true);
  gate.resolve();
  await flush();
  assert.equal(queue.isPending('s1'), false);
  assert.equal(queue.isPending('s2'), false);
});


test('per-session optimistic state keeps pending patches and rollback isolated across session switches', async () => {
  const store = createSessionFieldStore('m0');
  applyPersistedSessionField(store, 's1', 'm1');
  applyPersistedSessionField(store, 's2', 'm2');
  setSessionFieldShown(store, 's1', 'm1-optimistic');

  assert.deepEqual(sessionFieldView(store, 's1'), {
    shown: { sessionId: 's1', value: 'm1-optimistic' },
    persisted: 'm1',
  });
  assert.deepEqual(sessionFieldView(store, 's2'), {
    shown: { sessionId: 's2', value: 'm2' },
    persisted: 'm2',
  });

  const failed = settleFailedSessionField(store, { sessionId: 's1', value: 'm1-optimistic' });
  assert.deepEqual(failed.effect, { persisted: undefined, shown: 'm1', notifyUnchanged: false });
  assert.equal(failed.shown, 'm1');
  assert.deepEqual(sessionFieldView(store, 's1'), {
    shown: { sessionId: 's1', value: 'm1' },
    persisted: 'm1',
  });
  assert.deepEqual(sessionFieldView(store, 's2'), {
    shown: { sessionId: 's2', value: 'm2' },
    persisted: 'm2',
  });

  setSessionFieldShown(store, 's1', 'm1-next');
  const latestSuccess = await new Promise<ReturnType<typeof settlePersistedSessionField<string>>>(
    (resolve) => {
      const queue = createFieldPatchQueue<string>(
        async (patch) => {
          await Promise.resolve();
          resolve(
            settlePersistedSessionField(store, patch, 'm1-canonical', queue.isLatest(patch), true),
          );
        },
        () => undefined,
      );
      queue.enqueue('s1', 'm1-next');
    },
  );
  assert.deepEqual(latestSuccess.effect, {
    persisted: 'm1-canonical',
    shown: 'm1-canonical',
    notifyUnchanged: false,
  });
  assert.deepEqual(sessionFieldView(store, 's1'), {
    shown: { sessionId: 's1', value: 'm1-canonical' },
    persisted: 'm1-canonical',
  });
  assert.deepEqual(sessionFieldView(store, 's2'), {
    shown: { sessionId: 's2', value: 'm2' },
    persisted: 'm2',
  });

  setSessionFieldShown(store, 's2', 'm2-next');
  const staleSuccess = settlePersistedSessionField(
    store,
    { sessionId: 's2', value: 'm2-next' },
    'm2-stale',
    false,
  );
  assert.deepEqual(staleSuccess.effect, { persisted: 'm2-stale', notifyUnchanged: true });
  assert.deepEqual(sessionFieldView(store, 's2'), {
    shown: { sessionId: 's2', value: 'm2-next' },
    persisted: 'm2-stale',
  });
  assert.deepEqual(sessionFieldView(store, 's1'), {
    shown: { sessionId: 's1', value: 'm1-canonical' },
    persisted: 'm1-canonical',
  });
});


test('a pending patch survives switching away and rolls back only its own session', async () => {
  const store = createSessionFieldStore('m0');
  applyPersistedSessionField(store, 's1', 'm1');
  applyPersistedSessionField(store, 's2', 'm2');
  const failures: unknown[] = [];
  let rejectA: (reason: unknown) => void = () => undefined;
  const queue = createFieldPatchQueue<string>(
    (patch) => {
      if (patch.sessionId === 's1') {
        return new Promise<unknown>((_resolve, reject) => {
          rejectA = reject;
        });
      }
      return Promise.resolve('m2');
    },
    (patch, reason) => {
      failures.push(reason);
      settleFailedSessionField(store, patch);
    },
  );
  setSessionFieldShown(store, 's1', 'm1-pending');
  queue.enqueue('s1', 'm1-pending');
  assert.equal(queue.isPending('s1'), true);
  assert.equal(queue.isPending('s2'), false);
  assert.deepEqual(sessionFieldView(store, 's2'), {
    shown: { sessionId: 's2', value: 'm2' },
    persisted: 'm2',
  });
  assert.deepEqual(sessionFieldView(store, 's1'), {
    shown: { sessionId: 's1', value: 'm1-pending' },
    persisted: 'm1',
  });
  await new Promise<void>((resolve) => setTimeout(resolve, 0));
  rejectA(new Error('HTTP 400: invalid model'));
  await new Promise<void>((resolve) => setTimeout(resolve, 0));
  assert.equal(failures.length, 1);
  assert.deepEqual(sessionFieldView(store, 's1'), {
    shown: { sessionId: 's1', value: 'm1' },
    persisted: 'm1',
  });
  assert.deepEqual(sessionFieldView(store, 's2'), {
    shown: { sessionId: 's2', value: 'm2' },
    persisted: 'm2',
  });
  assert.equal(queue.isPending('s1'), false);
});
