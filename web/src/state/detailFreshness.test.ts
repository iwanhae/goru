import test from 'node:test';
import assert from 'node:assert/strict';
import {
  EMPTY_CONTEXT_WINDOW_STATE,
  applyContextWindowUpdate,
} from './contextMetrics.ts';
import {
  INITIAL_DETAIL_FRESHNESS,
  beginContextSave,
  captureDetailRevision,
  endContextSave,
  freshFieldsForDetail,
  recordDetailContextUpdate,
  recordLocalContextUpdate,
  recordModelChange,
  recordShellChange,
} from './detailFreshness.ts';
import {
  settleFailedField,
  settlePersistedField,
  settlementEffect,
  type FieldView,
} from './optimisticField.ts';

const NO_PENDING = { model: false, shell: false };

test('initial and later reconnect snapshots on one subscription apply model and paired context coherently', () => {
  const initialTarget = { sessionId: 's1', model: 'old' };
  const reconnectTarget = { sessionId: 's1', model: 'new' };
  let freshness = INITIAL_DETAIL_FRESHNESS;
  const subscriptionRevision = captureDetailRevision(freshness);
  let contextState = EMPTY_CONTEXT_WINDOW_STATE;

  const initial = recordDetailContextUpdate(
    freshness,
    { contextWindow: 128000, isDefault: true },
    { ...initialTarget },
    { ...initialTarget },
  );
  assert.equal(initial.apply, true);
  freshness = initial.freshness;
  contextState = applyContextWindowUpdate(
    contextState,
    { update: { contextWindow: 128000, isDefault: true }, target: { ...initialTarget } },
    initialTarget,
  );
  assert.deepEqual(captureDetailRevision(freshness), subscriptionRevision);
  assert.deepEqual(contextState.update, { contextWindow: 128000, isDefault: true });

  assert.deepEqual(
    freshFieldsForDetail(freshness, 's1', subscriptionRevision, NO_PENDING),
    { model: true, shell: true, context: true },
  );
  const reconnect = recordDetailContextUpdate(
    freshness,
    { contextWindow: 64000, isDefault: false },
    { ...reconnectTarget },
    { ...reconnectTarget },
  );
  assert.equal(reconnect.apply, true);
  freshness = reconnect.freshness;
  contextState = applyContextWindowUpdate(
    contextState,
    { update: { contextWindow: 64000, isDefault: false }, target: { ...reconnectTarget } },
    reconnectTarget,
  );
  assert.deepEqual(contextState.update, { contextWindow: 64000, isDefault: false });

  const freshRevision = captureDetailRevision(freshness);
  assert.deepEqual(
    freshFieldsForDetail(freshness, 's1', freshRevision, NO_PENDING),
    { model: true, shell: true, context: true },
  );
});

test('detail captured before usage, config, or save context updates is rejected and fresh detail applies', () => {
  const active = { sessionId: 's1', model: 'fast' };
  for (const kind of ['usage', 'config', 'save'] as const) {
    let freshness = INITIAL_DETAIL_FRESHNESS;
    let contextState = EMPTY_CONTEXT_WINDOW_STATE;
    const staleRevision = captureDetailRevision(freshness);
    const staleWindow = { contextWindow: 128000, isDefault: true };
    const savedWindow = { contextWindow: 32000, isDefault: false };
    contextState = applyContextWindowUpdate(
      contextState,
      { update: staleWindow, target: { ...active } },
      active,
    );

    let updateResult;
    if (kind === 'save') {
      const saveTarget = { ...active };
      freshness = beginContextSave(freshness, saveTarget);
      updateResult = recordLocalContextUpdate(
        freshness,
        savedWindow,
        saveTarget,
        { ...active },
      );
      freshness = endContextSave(updateResult.freshness, saveTarget);
    } else {
      updateResult = recordLocalContextUpdate(
        freshness,
        savedWindow,
        { ...active },
        { ...active },
      );
      freshness = updateResult.freshness;
    }
    assert.equal(updateResult.apply, true);
    contextState = applyContextWindowUpdate(
      contextState,
      { update: savedWindow, target: { ...active } },
      active,
    );

    const staleFields = freshFieldsForDetail(freshness, 's1', staleRevision, NO_PENDING);
    assert.equal(staleFields.context, false, kind);
    if (staleFields.context) {
      contextState = applyContextWindowUpdate(
        contextState,
        { update: staleWindow, target: { ...active } },
        active,
      );
    }
    assert.deepEqual(contextState.update, savedWindow, kind);

    const freshRevision = captureDetailRevision(freshness);
    assert.equal(
      freshFieldsForDetail(freshness, 's1', freshRevision, NO_PENDING).context,
      true,
      kind,
    );
    const detailWindow = { contextWindow: 64000, isDefault: false };
    contextState = applyContextWindowUpdate(
      contextState,
      { update: detailWindow, target: { ...active } },
      active,
    );
    assert.deepEqual(contextState.update, detailWindow, kind);
  }
});

test('a detail requested while a model or shell patch is pending cannot overwrite the optimistic value', () => {
  let freshness = INITIAL_DETAIL_FRESHNESS;
  const beforePatch = captureDetailRevision(freshness);
  freshness = recordModelChange(freshness, 'local');
  freshness = recordShellChange(freshness, 'local');

  assert.deepEqual(
    freshFieldsForDetail(freshness, 's1', beforePatch, { model: true, shell: true }),
    { model: false, shell: false, context: false },
  );

  const duringPatch = captureDetailRevision(freshness);
  assert.deepEqual(
    freshFieldsForDetail(freshness, 's1', duringPatch, { model: true, shell: true }),
    { model: false, shell: false, context: false },
  );
  assert.deepEqual(
    freshFieldsForDetail(freshness, 's1', duringPatch, { model: false, shell: false }),
    { model: true, shell: true, context: true },
  );
});

test('settlement with unchanged shown value invalidates detail captured during a pending patch', () => {
  let freshness = INITIAL_DETAIL_FRESHNESS;
  let modelView: FieldView<string> = {
    shown: { sessionId: 's1', value: 'new' },
    persisted: 'old',
  };
  freshness = recordModelChange(freshness, 'local');
  const modelRevision = captureDetailRevision(freshness);
  const modelSettlement = settlePersistedField(
    modelView,
    { sessionId: 's1', value: 'new' },
    'new',
    true,
  );
  assert.deepEqual(modelSettlement, { persisted: 'new' });
  const modelEffect = settlementEffect(modelSettlement);
  assert.equal(modelEffect.notifyUnchanged, true);
  modelView = {
    ...modelView,
    persisted: modelEffect.persisted ?? modelView.persisted,
  };
  if (modelEffect.notifyUnchanged) {
    freshness = recordModelChange(freshness, 'settlement');
  }
  const active = { sessionId: 's1', model: 'new' };
  const contextResult = recordLocalContextUpdate(
    freshness,
    { contextWindow: 64000, isDefault: false },
    { ...active },
    { ...active },
  );
  freshness = contextResult.freshness;
  assert.deepEqual(modelView, {
    shown: { sessionId: 's1', value: 'new' },
    persisted: 'new',
  });
  const staleModel = freshFieldsForDetail(freshness, 's1', modelRevision, NO_PENDING);
  assert.equal(staleModel.model, false);
  assert.equal(staleModel.context, false);
  const freshModel = captureDetailRevision(freshness);
  assert.deepEqual(
    freshFieldsForDetail(freshness, 's1', freshModel, NO_PENDING),
    { model: true, shell: true, context: true },
  );

  let shellFreshness = INITIAL_DETAIL_FRESHNESS;
  let shellView: FieldView<string> = {
    shown: { sessionId: 's1', value: 'sh' },
    persisted: 'bash',
  };
  shellFreshness = recordShellChange(shellFreshness, 'local');
  const shellRevision = captureDetailRevision(shellFreshness);
  const shellSettlement = settlePersistedField(
    shellView,
    { sessionId: 's1', value: 'sh' },
    'sh',
    true,
    true,
  );
  assert.deepEqual(shellSettlement, { persisted: 'sh', shown: 'sh' });
  const shellEffect = settlementEffect(shellSettlement);
  assert.equal(shellEffect.shown, 'sh');
  shellView = {
    shown: { sessionId: 's1', value: shellEffect.shown ?? shellView.shown.value },
    persisted: shellEffect.persisted ?? shellView.persisted,
  };
  if (shellEffect.shown !== undefined || shellEffect.notifyUnchanged) {
    shellFreshness = recordShellChange(shellFreshness, 'settlement');
  }
  assert.deepEqual(shellView, {
    shown: { sessionId: 's1', value: 'sh' },
    persisted: 'sh',
  });
  assert.equal(
    freshFieldsForDetail(shellFreshness, 's1', shellRevision, NO_PENDING).shell,
    false,
  );
  const freshShell = captureDetailRevision(shellFreshness);
  assert.equal(
    freshFieldsForDetail(shellFreshness, 's1', freshShell, NO_PENDING).shell,
    true,
  );
});

test('a rejected patch rolls back the shown value without accepting stale detail captured before it', () => {
  const view: FieldView<'m1' | 'm2'> = {
    shown: { sessionId: 's1', value: 'm2' },
    persisted: 'm1',
  };
  const settlement = settleFailedField(view, { sessionId: 's1', value: 'm2' });
  assert.deepEqual(settlement, { shown: 'm1' });
  const effect = settlementEffect(settlement);
  assert.equal(effect.shown, 'm1');
  assert.deepEqual(
    { shown: { sessionId: 's1', value: effect.shown ?? view.shown.value }, persisted: view.persisted },
    { shown: { sessionId: 's1', value: 'm1' }, persisted: 'm1' },
  );
  let freshness = INITIAL_DETAIL_FRESHNESS;
  freshness = recordModelChange(freshness, 'local');
  const revision = captureDetailRevision(freshness);
  if (effect.shown !== undefined || effect.notifyUnchanged) {
    freshness = recordModelChange(freshness, 'settlement');
  }
  assert.deepEqual(
    freshFieldsForDetail(freshness, 's1', revision, NO_PENDING),
    { model: false, shell: true, context: false },
  );
  const freshRevision = captureDetailRevision(freshness);
  assert.deepEqual(
    freshFieldsForDetail(freshness, 's1', freshRevision, NO_PENDING),
    { model: true, shell: true, context: true },
  );
});
