import test from 'node:test';
import assert from 'node:assert/strict';
import { settingsDialogDirty } from './settingsDraftStore.ts';
import {
  formStatus,
  serverErrorUpdate,
  validationFeedback,
} from './settingsForm.ts';
import { settingsInvalidation, runSettingsInvalidation } from './settingsInvalidation.ts';
import {
  drainAcceptedMutations,
  INITIAL_SETTINGS_STORE,
  settingsStoreReducer,
} from './settingsStore.ts';
import { agent, model, provider, server, settingsSnapshot } from '../../test/settingsFixtures.ts';
import type { SettingsSnapshot } from './settingsTypes.ts';

function dirtyOf(state: ReturnType<typeof settingsStoreReducer>, snap: SettingsSnapshot) {
  return settingsDialogDirty(true, state.drafts, snap);
}

test('revision acceptance ignores older snapshots and counts only accepted loads', () => {
  const rev2 = settingsSnapshot(2);
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: rev2,
  });
  assert.equal(state.snapshot?.revision, 2);
  assert.ok(state.drafts);
  assert.equal(state.stale, false);
  assert.deepEqual(state.acceptedMutations, []);
  assert.equal(state.loadGeneration, 1);

  state = settingsStoreReducer(state, { type: 'revisionConflict' });
  assert.equal(state.stale, true);
  const rejectedLoad = settingsStoreReducer(state, {
    type: 'loadAccepted',
    snapshot: settingsSnapshot(1),
  });
  assert.equal(rejectedLoad.snapshot?.revision, 2);
  assert.equal(rejectedLoad.stale, true);
  assert.equal(rejectedLoad.loadGeneration, 1);

  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: rev2,
    kind: 'provider',
  });
  assert.equal(state.stale, false);
  assert.deepEqual(state.acceptedMutations, [{ seq: 1, kind: 'provider' }]);
  assert.equal(state.loadGeneration, 1);
  const rejectedMutation = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: settingsSnapshot(1),
    kind: 'model',
  });
  assert.equal(rejectedMutation.snapshot?.revision, 2);
  assert.deepEqual(rejectedMutation.acceptedMutations, [{ seq: 1, kind: 'provider' }]);

  state = settingsStoreReducer(state, { type: 'revisionConflict' });
  state = settingsStoreReducer(state, { type: 'loadAccepted', snapshot: rev2 });
  assert.equal(state.stale, false);
  assert.equal(state.snapshot?.revision, 2);
  assert.equal(state.loadGeneration, 2);
  assert.deepEqual(state.acceptedMutations, [{ seq: 1, kind: 'provider' }]);

  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: settingsSnapshot(3),
    kind: 'model',
  });
  assert.deepEqual(state.acceptedMutations, [
    { seq: 1, kind: 'provider' },
    { seq: 2, kind: 'model' },
  ]);
  assert.equal(state.loadGeneration, 2);
  const newerLoad = settingsStoreReducer(state, {
    type: 'loadAccepted',
    snapshot: settingsSnapshot(4),
  });
  assert.equal(newerLoad.snapshot?.revision, 4);
  assert.equal(newerLoad.loadGeneration, 3);
  assert.deepEqual(newerLoad.acceptedMutations, [
    { seq: 1, kind: 'provider' },
    { seq: 2, kind: 'model' },
  ]);
});

test('two accepted mutations coalesced before drain both run invalidation in order', () => {
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: settingsSnapshot(2),
  });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: settingsSnapshot(3),
    kind: 'provider',
  });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: settingsSnapshot(4),
    kind: 'agent',
  });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: settingsSnapshot(1),
    kind: 'model',
  });
  assert.deepEqual(state.acceptedMutations, [
    { seq: 1, kind: 'provider' },
    { seq: 2, kind: 'agent' },
  ]);
  const kinds: string[] = [];
  const configCalls: Array<{ refreshModels?: boolean } | undefined> = [];
  const quotaCalls: Array<boolean | undefined> = [];
  const lastSeen = drainAcceptedMutations(state.acceptedMutations, 0, (kind) => {
    kinds.push(kind);
    runSettingsInvalidation(settingsInvalidation(kind), {
      refreshConfig: (options) => {
        configCalls.push(options);
      },
      refreshQuotas: (force) => {
        quotaCalls.push(force);
      },
    });
  });
  assert.equal(lastSeen, 2);
  assert.deepEqual(kinds, ['provider', 'agent']);
  assert.deepEqual(configCalls, [{ refreshModels: true }, { refreshModels: false }]);
  assert.deepEqual(quotaCalls, [true]);
  const repeated = drainAcceptedMutations(state.acceptedMutations, lastSeen, (kind) => {
    kinds.push(kind);
  });
  assert.equal(repeated, 2);
  assert.deepEqual(kinds, ['provider', 'agent']);
});

test('rejected mutations trigger no invalidation callbacks', () => {
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: settingsSnapshot(5),
  });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: settingsSnapshot(4),
    kind: 'provider',
  });
  assert.deepEqual(state.acceptedMutations, []);
  const kinds: string[] = [];
  const lastSeen = drainAcceptedMutations(state.acceptedMutations, 0, (kind) => {
    kinds.push(kind);
  });
  assert.equal(lastSeen, 0);
  assert.deepEqual(kinds, []);
});

test('accepted mutations refresh only affected draft baselines and keep hidden tab edits', () => {
  const rev1 = settingsSnapshot(1);
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: rev1,
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'updateAgentDraft', draft: { ...state.drafts!.agent.draft, max_steps: '20' } },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateToolsDraft',
      draft: { ...state.drafts!.tools.draft, default_timeout_sec: '90' },
    },
  });
  assert.deepEqual(dirtyOf(state, rev1), {
    providers: false,
    models: false,
    agent: true,
    tools: true,
    server: false,
  });

  const rev2 = settingsSnapshot(2, { agent: agent({ max_steps: 20 }) });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: rev2,
    kind: 'agent',
  });
  assert.equal(state.drafts!.agent.draft.max_steps, '20');
  assert.equal(dirtyOf(state, rev2).agent, false);
  assert.equal(state.drafts!.tools.draft.default_timeout_sec, '90');
  assert.equal(dirtyOf(state, rev2).tools, true);

  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'updateServerDraft', draft: ' 127.0.0.1:9090 ' },
  });
  const rev3 = settingsSnapshot(3, {
    agent: agent({ max_steps: 20 }),
    server: server({ addr: '127.0.0.1:9090' }),
  });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: rev3,
    kind: 'server',
  });
  assert.equal(state.drafts!.server.draft, '127.0.0.1:9090');
  assert.equal(dirtyOf(state, rev3).server, false);
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'updateServerFeedback', update: { fieldErrors: {}, serverError: null, saved: true } },
  });
  assert.equal(formStatus(state.drafts!.server.feedback, false, false), 'saved');

  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'openProviderEditor', target: 'one' },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateProviderDraft',
      draft: { ...state.drafts!.providers!.draft, base_url: 'https://draft.test/v1' },
    },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'openModelEditor', target: 'fast' },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateModelDraft',
      draft: { ...state.drafts!.models!.draft, model: 'draft-model' },
    },
  });
  const rev4 = settingsSnapshot(4, {
    agent: agent({ max_steps: 20 }),
    server: server({ addr: '127.0.0.1:9090' }),
    models: [model({ model: 'gpt-4o' })],
  });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: rev4,
    kind: 'model',
  });
  assert.equal(state.drafts!.models!.draft.model, 'draft-model');
  assert.equal(dirtyOf(state, rev4).models, true);
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'discardModelDraft' },
  });
  assert.equal(state.drafts!.models!.draft.model, 'gpt-4o');
  assert.equal(dirtyOf(state, rev4).models, false);
  assert.equal(state.drafts!.providers!.draft.base_url, 'https://draft.test/v1');
  assert.equal(dirtyOf(state, rev4).providers, true);
  assert.equal(state.drafts!.tools.draft.default_timeout_sec, '90');
  assert.equal(dirtyOf(state, rev4).tools, true);
  assert.equal(state.drafts!.server.feedback.saved, true);

  const rev5 = settingsSnapshot(5, {
    agent: agent({ max_steps: 20 }),
    server: server({ addr: '127.0.0.1:9090' }),
    models: [model({ model: 'gpt-4o' })],
    providers: [provider({ base_url: 'https://saved.test/v1' })],
  });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: rev5,
    kind: 'provider',
  });
  assert.equal(state.drafts!.providers!.draft.base_url, 'https://draft.test/v1');
  assert.equal(dirtyOf(state, rev5).providers, true);
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'discardProviderDraft' },
  });
  assert.equal(state.drafts!.providers!.draft.base_url, 'https://saved.test/v1');
  assert.equal(dirtyOf(state, rev5).providers, false);

  const rev6 = settingsSnapshot(6, {
    agent: agent({ max_steps: 20 }),
    server: server({ addr: '127.0.0.1:9090' }),
    models: [model({ model: 'gpt-4o' })],
    providers: [provider({ base_url: 'https://saved.test/v1', auto_discover: false })],
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'openProviderEditor', target: 'one' },
  });
  assert.equal(state.drafts!.providers!.draft.auto_discover, true);
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: rev6,
    kind: 'provider',
  });
  assert.equal(state.drafts!.providers!.draft.auto_discover, false);
  assert.equal(dirtyOf(state, rev6).providers, false);
});

test('draft actions track tabs, discard one section, and reload resets every draft and editor', () => {
  const rev1 = settingsSnapshot(1);
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: rev1,
  });
  assert.equal(state.drafts!.providers, null);
  assert.equal(state.drafts!.models, null);
  assert.deepEqual(dirtyOf(state, rev1), {
    providers: false,
    models: false,
    agent: false,
    tools: false,
    server: false,
  });

  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'openProviderEditor', target: null },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateProviderDraft',
      draft: {
        ...state.drafts!.providers!.draft,
        name: 'two',
        base_url: 'https://two.test/v1',
      },
    },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'openModelEditor', target: null },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateModelDraft',
      draft: { ...state.drafts!.models!.draft, alias: 'new', model: 'gpt-4o' },
    },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateAgentDraft',
      draft: { ...state.drafts!.agent.draft, max_steps: '5' },
    },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateToolsDraft',
      draft: { ...state.drafts!.tools.draft, default_timeout_sec: '60' },
    },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'updateServerDraft', draft: '0.0.0.0:8080' },
  });
  assert.deepEqual(dirtyOf(state, rev1), {
    providers: true,
    models: true,
    agent: true,
    tools: true,
    server: true,
  });

  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateToolsFeedback',
      update: {
        fieldErrors: {},
        serverError: { message: 'failed', field: 'x' },
        saved: false,
      },
    },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'discardAgentDraft' },
  });
  assert.equal(state.drafts!.agent.draft.max_steps, '12');
  assert.equal(dirtyOf(state, rev1).agent, false);
  assert.equal(dirtyOf(state, rev1).tools, true);
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'discardToolsDraft' },
  });
  assert.equal(state.drafts!.tools.draft.default_timeout_sec, '120');
  assert.deepEqual(state.drafts!.tools.feedback, {
    fieldErrors: {},
    serverError: null,
    saved: false,
  });
  assert.equal(dirtyOf(state, rev1).tools, false);
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'updateAgentFeedback', update: { fieldErrors: {}, serverError: null, saved: true } },
  });
  assert.equal(state.drafts!.agent.feedback.saved, true);
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateAgentDraft',
      draft: { ...state.drafts!.agent.draft, system_prompt: 'next' },
    },
  });
  assert.deepEqual(state.drafts!.agent.feedback, {
    fieldErrors: {},
    serverError: null,
    saved: false,
  });

  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'closeProviderEditor' },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'closeModelEditor' },
  });
  assert.equal(state.drafts!.providers, null);
  assert.equal(state.drafts!.models, null);

  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'openProviderEditor', target: 'one' },
  });
  assert.equal(dirtyOf(state, rev1).providers, false);
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateProviderDraft',
      draft: { ...state.drafts!.providers!.draft, auto_discover: false },
    },
  });
  assert.equal(dirtyOf(state, rev1).providers, true);
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'discardProviderDraft' },
  });
  assert.equal(state.drafts!.providers!.draft.auto_discover, true);
  assert.equal(dirtyOf(state, rev1).providers, false);

  const rev2 = settingsSnapshot(2, {
    agent: agent({ max_steps: 30 }),
    server: server({ addr: '0.0.0.0:9000' }),
  });
  state = settingsStoreReducer(state, { type: 'loadAccepted', snapshot: rev2 });
  assert.equal(state.drafts!.providers, null);
  assert.equal(state.drafts!.models, null);
  assert.equal(state.drafts!.agent.draft.max_steps, '30');
  assert.equal(state.drafts!.server.draft, '0.0.0.0:9000');
  assert.equal(state.drafts!.agent.feedback.saved, false);
  assert.deepEqual(dirtyOf(state, rev2), {
    providers: false,
    models: false,
    agent: false,
    tools: false,
    server: false,
  });
});

test('feedback updaters reduce against current feedback instead of a stale render snapshot', () => {
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: settingsSnapshot(1),
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'openProviderEditor', target: 'one' },
  });
  const inFlightOAuthUpdate = serverErrorUpdate({
    message: 'oauth failed',
    code: 'auth_failed',
    field: 'oauth',
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: {
      type: 'updateProviderFeedback',
      update: validationFeedback({ name: 'Name is required.' }),
    },
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'updateProviderFeedback', update: inFlightOAuthUpdate },
  });
  assert.deepEqual(state.drafts!.providers!.feedback, {
    fieldErrors: { name: 'Name is required.' },
    serverError: { message: 'oauth failed', code: 'auth_failed', field: 'oauth' },
    saved: false,
  });
});

test('dialog dirty state hides unsaved changes while settings are not ready', () => {
  const rev1 = settingsSnapshot(1);
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: rev1,
  });
  state = settingsStoreReducer(state, {
    type: 'draft',
    action: { type: 'updateAgentDraft', draft: { ...state.drafts!.agent.draft, max_steps: '77' } },
  });
  assert.equal(settingsDialogDirty(true, state.drafts, rev1).agent, true);
  assert.deepEqual(settingsDialogDirty(true, state.drafts, rev1), {
    providers: false,
    models: false,
    agent: true,
    tools: false,
    server: false,
  });
  assert.deepEqual(settingsDialogDirty(false, state.drafts, rev1), {
    providers: false,
    models: false,
    agent: false,
    tools: false,
    server: false,
  });
  assert.deepEqual(settingsDialogDirty(true, null, rev1), {
    providers: false,
    models: false,
    agent: false,
    tools: false,
    server: false,
  });
});


test('accepted mutation queue can be pruned after draining without losing order or sequence', () => {
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: settingsSnapshot(1),
  });
  const kinds: string[] = [];
  const expected: string[] = [];
  let lastSeen = 0;
  for (let index = 0; index < 50; index++) {
    const kind = index % 2 === 0 ? 'provider' : 'model';
    expected.push(kind);
    state = settingsStoreReducer(state, {
      type: 'mutationAccepted',
      snapshot: settingsSnapshot(index + 2),
      kind,
    });
    assert.equal(state.acceptedMutations.length, 1);
    lastSeen = drainAcceptedMutations(state.acceptedMutations, lastSeen, (notified) => {
      kinds.push(notified);
    });
    state = settingsStoreReducer(state, {
      type: 'pruneAcceptedMutations',
      throughSeq: lastSeen,
    });
    assert.deepEqual(state.acceptedMutations, []);
  }
  assert.equal(lastSeen, 50);
  assert.deepEqual(kinds, expected);

  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: settingsSnapshot(100),
    kind: 'agent',
  });
  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: settingsSnapshot(101),
    kind: 'tools',
  });
  assert.deepEqual(state.acceptedMutations, [
    { seq: 51, kind: 'agent' },
    { seq: 52, kind: 'tools' },
  ]);
  const partial = settingsStoreReducer(state, {
    type: 'pruneAcceptedMutations',
    throughSeq: 51,
  });
  assert.deepEqual(partial.acceptedMutations, [{ seq: 52, kind: 'tools' }]);
  assert.equal(settingsStoreReducer(partial, {
    type: 'pruneAcceptedMutations',
    throughSeq: 51,
  }), partial);
});
