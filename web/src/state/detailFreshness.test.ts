import test from 'node:test';
import assert from 'node:assert/strict';
import {
  EMPTY_CONTEXT_WINDOW_STATE,
  applyContextWindowUpdate,
} from './contextMetrics.ts';
import {
  INITIAL_DETAIL_REVISION,
  bumpDetailRevision,
  captureDetailRevision,
  freshDetailFields,
} from './detailFreshness.ts';
import {
  settlePersistedField,
  type FieldView,
} from './optimisticField.ts';

const NO_PENDING = { model: false, shell: false, context: false };

test('a stale poll detail cannot revert an optimistic model or shell patch or its persisted baseline', () => {
  let revisions = INITIAL_DETAIL_REVISION;
  let modelView: FieldView<string> = {
    shown: { sessionId: 's1', value: 'old' },
    persisted: 'old',
  };
  let shellView: FieldView<string> = {
    shown: { sessionId: 's1', value: 'bash' },
    persisted: 'bash',
  };

  const staleRevision = captureDetailRevision(revisions);
  revisions = bumpDetailRevision(revisions, 'model', 'context');
  modelView = { ...modelView, shown: { sessionId: 's1', value: 'new' } };
  const modelPatch = { sessionId: 's1', value: 'new' };
  const modelSettlement = settlePersistedField(modelView, modelPatch, 'new', true);
  modelView = {
    shown: { sessionId: 's1', value: modelSettlement.shown ?? modelView.shown.value },
    persisted: modelSettlement.persisted ?? modelView.persisted,
  };
  revisions = bumpDetailRevision(revisions, 'shell');
  shellView = { ...shellView, shown: { sessionId: 's1', value: 'sh' } };
  const shellPatch = { sessionId: 's1', value: 'sh' };
  const shellSettlement = settlePersistedField(shellView, shellPatch, 'sh', true, true);
  shellView = {
    shown: { sessionId: 's1', value: shellSettlement.shown ?? shellView.shown.value },
    persisted: shellSettlement.persisted ?? shellView.persisted,
  };

  const staleFields = freshDetailFields(staleRevision, revisions, NO_PENDING);
  assert.deepEqual(staleFields, { model: false, shell: false, context: false });
  if (staleFields.model) modelView.persisted = 'old';
  if (staleFields.shell) shellView.persisted = 'bash';
  assert.deepEqual(modelView, { shown: { sessionId: 's1', value: 'new' }, persisted: 'new' });
  assert.deepEqual(shellView, { shown: { sessionId: 's1', value: 'sh' }, persisted: 'sh' });

  const freshRevision = captureDetailRevision(revisions);
  const freshFields = freshDetailFields(freshRevision, revisions, NO_PENDING);
  assert.deepEqual(freshFields, { model: true, shell: true, context: true });
});

test('a detail requested while a model or shell patch is pending cannot overwrite the optimistic value', () => {
  let revisions = INITIAL_DETAIL_REVISION;
  const pendingRevision = captureDetailRevision(revisions);
  revisions = bumpDetailRevision(revisions, 'model', 'shell', 'context');

  assert.deepEqual(
    freshDetailFields(pendingRevision, revisions, { model: true, shell: true, context: true }),
    { model: false, shell: false, context: false },
  );

  const midPatchRevision = captureDetailRevision(revisions);
  assert.deepEqual(
    freshDetailFields(midPatchRevision, revisions, { model: true, shell: true, context: false }),
    { model: false, shell: false, context: false },
  );
  assert.deepEqual(
    freshDetailFields(midPatchRevision, revisions, { model: false, shell: false, context: true }),
    { model: true, shell: true, context: false },
  );
});

test('a stale poll detail cannot overwrite a saved context window while a fresh poll can', () => {
  const active = { sessionId: 's1', model: 'fast' };
  let revisions = INITIAL_DETAIL_REVISION;
  const staleRevision = captureDetailRevision(revisions);
  revisions = bumpDetailRevision(revisions, 'context');
  let contextState = applyContextWindowUpdate(
    EMPTY_CONTEXT_WINDOW_STATE,
    { update: { contextWindow: 32000, isDefault: false }, target: active },
    active,
  );

  const staleFields = freshDetailFields(staleRevision, revisions, NO_PENDING);
  assert.equal(staleFields.context, false);
  if (staleFields.context) {
    contextState = applyContextWindowUpdate(
      contextState,
      { update: { contextWindow: 128000, isDefault: true }, target: active },
      active,
    );
  }
  assert.deepEqual(contextState.update, { contextWindow: 32000, isDefault: false });

  const freshRevision = captureDetailRevision(revisions);
  assert.equal(freshDetailFields(freshRevision, revisions, NO_PENDING).context, true);
  contextState = applyContextWindowUpdate(
    contextState,
    { update: { contextWindow: 64000, isDefault: false }, target: active },
    active,
  );
  assert.deepEqual(contextState.update, { contextWindow: 64000, isDefault: false });
});

test('an SSE snapshot captured at subscription start is dropped after a newer local mutation', () => {
  let revisions = INITIAL_DETAIL_REVISION;
  const subscriptionRevision = captureDetailRevision(revisions);
  revisions = bumpDetailRevision(revisions, 'context');
  assert.equal(
    freshDetailFields(subscriptionRevision, revisions, NO_PENDING).context,
    false,
  );

  const nextSubscriptionRevision = captureDetailRevision(revisions);
  assert.equal(
    freshDetailFields(nextSubscriptionRevision, revisions, NO_PENDING).context,
    true,
  );
});

test('a detail captured before a usage or config context update cannot overwrite and a fresh detail can', () => {
  const active = { sessionId: 's1', model: 'fast' };
  for (const newerWindow of [
    { contextWindow: 32000, isDefault: false },
    { contextWindow: 64000, isDefault: true },
  ]) {
    let revisions = INITIAL_DETAIL_REVISION;
    const staleRevision = captureDetailRevision(revisions);
    const staleDetail = { contextWindow: 128000, isDefault: false };
    let contextState = applyContextWindowUpdate(
      EMPTY_CONTEXT_WINDOW_STATE,
      { update: staleDetail, target: { ...active } },
      active,
    );

    revisions = bumpDetailRevision(revisions, 'context');
    contextState = applyContextWindowUpdate(
      contextState,
      { update: newerWindow, target: { ...active } },
      active,
    );
    const staleFields = freshDetailFields(staleRevision, revisions, NO_PENDING);
    assert.equal(staleFields.context, false);
    if (staleFields.context) {
      contextState = applyContextWindowUpdate(
        contextState,
        { update: staleDetail, target: { ...active } },
        active,
      );
    }
    assert.deepEqual(contextState.update, newerWindow);

    const freshRevision = captureDetailRevision(revisions);
    assert.equal(freshDetailFields(freshRevision, revisions, NO_PENDING).context, true);
    contextState = applyContextWindowUpdate(
      contextState,
      { update: staleDetail, target: { ...active } },
      active,
    );
    assert.deepEqual(contextState.update, staleDetail);
  }
});

test('settlement invalidates a detail captured during a pending patch even when the shown value is unchanged', () => {
  let revisions = INITIAL_DETAIL_REVISION;
  let view: FieldView<string> = {
    shown: { sessionId: 's1', value: 'new' },
    persisted: 'old',
  };
  revisions = bumpDetailRevision(revisions, 'model', 'context');
  const capturedDuringPending = captureDetailRevision(revisions);
  const patch = { sessionId: 's1', value: 'new' };
  const settlement = settlePersistedField(view, patch, 'new', true);
  assert.deepEqual(settlement, { persisted: 'new' });
  view = { ...view, persisted: settlement.persisted ?? view.persisted };
  revisions = bumpDetailRevision(revisions, 'model', 'context');

  const staleFields = freshDetailFields(capturedDuringPending, revisions, NO_PENDING);
  assert.equal(staleFields.model, false);
  assert.equal(staleFields.context, false);
  if (staleFields.model) {
    view = { shown: { sessionId: 's1', value: 'old' }, persisted: 'old' };
  }
  assert.deepEqual(view, {
    shown: { sessionId: 's1', value: 'new' },
    persisted: 'new',
  });

  const freshRevision = captureDetailRevision(revisions);
  assert.deepEqual(freshDetailFields(freshRevision, revisions, NO_PENDING), {
    model: true,
    shell: true,
    context: true,
  });
});
