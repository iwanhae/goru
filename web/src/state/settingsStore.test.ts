import test from 'node:test';
import assert from 'node:assert/strict';
import {
  settingsDirtySections,
} from './settingsDraftStore.ts';
import { formStatus, savedFeedback, serverFailureFeedback } from './settingsForm.ts';
import {
  INITIAL_SETTINGS_STORE,
  settingsStoreReducer,
  type SettingsStoreState,
} from './settingsStore.ts';
import type {
  AgentSettings,
  ModelAliasSettings,
  ProviderSettings,
  ServerSettings,
  SettingsSnapshot,
  ToolsSettings,
} from './settingsTypes.ts';

function provider(overrides: Partial<ProviderSettings> = {}): ProviderSettings {
  return {
    name: 'one',
    type: 'openai',
    auth_method: 'api_key',
    base_url: 'http://localhost:11434/v1',
    auto_discover: true,
    header_timeout_sec: 0,
    chunk_idle_timeout_sec: 30,
    api_key: { configured: true, source: 'inline' },
    model_aliases: [],
    referenced_by: [],
    session_count: 0,
    ...overrides,
  };
}

function model(overrides: Partial<ModelAliasSettings> = {}): ModelAliasSettings {
  return {
    alias: 'fast',
    provider: 'one',
    model: 'gpt-4o-mini',
    name: '',
    context_window: 0,
    effective_context_window: 128000,
    referenced_by: [],
    session_count: 0,
    ...overrides,
  };
}

function agent(overrides: Partial<AgentSettings> = {}): AgentSettings {
  return {
    default_model: '',
    max_steps: 12,
    system_prompt: '',
    append_system_prompt: '',
    compaction: { enabled: true, reserve_tokens: 16384, keep_recent_tokens: 20000, model: '' },
    subagents: { max_depth: 1 },
    ...overrides,
  };
}

function tools(): ToolsSettings {
  return { shell: { default_timeout_sec: 120, max_timeout_sec: 600, spill_retention_days: 7 } };
}

function server(overrides: Partial<ServerSettings> = {}): ServerSettings {
  return { addr: '127.0.0.1:8080', active_addr: '127.0.0.1:8080', restart_required: false, ...overrides };
}

function snapshot(revision: number, overrides: Partial<SettingsSnapshot> = {}): SettingsSnapshot {
  return {
    revision,
    server: server(),
    providers: [provider()],
    models: [model()],
    agent: agent(),
    tools: tools(),
    ...overrides,
  };
}

function dirtyOf(state: SettingsStoreState, snap: SettingsSnapshot) {
  assert.ok(state.drafts);
  return settingsDirtySections(state.drafts, snap);
}

test('revision acceptance ignores older snapshots, accepts equal or newer ones, and clears stale', () => {
  const rev2 = snapshot(2);
  let state = settingsStoreReducer(INITIAL_SETTINGS_STORE, {
    type: 'loadAccepted',
    snapshot: rev2,
  });
  assert.equal(state.snapshot?.revision, 2);
  assert.ok(state.drafts);
  assert.equal(state.stale, false);
  assert.equal(state.acceptedMutation, null);

  state = settingsStoreReducer(state, { type: 'revisionConflict' });
  assert.equal(state.stale, true);
  const rejectedLoad = settingsStoreReducer(state, {
    type: 'loadAccepted',
    snapshot: snapshot(1),
  });
  assert.equal(rejectedLoad, state);
  assert.equal(rejectedLoad.stale, true);

  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: rev2,
    kind: 'provider',
  });
  assert.equal(state.stale, false);
  assert.deepEqual(state.acceptedMutation, { seq: 1, kind: 'provider' });
  const rejectedMutation = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: snapshot(1),
    kind: 'model',
  });
  assert.equal(rejectedMutation, state);

  state = settingsStoreReducer(state, { type: 'revisionConflict' });
  assert.equal(state.stale, true);
  state = settingsStoreReducer(state, { type: 'loadAccepted', snapshot: rev2 });
  assert.equal(state.stale, false);
  assert.equal(state.snapshot?.revision, 2);
  assert.equal(state.acceptedMutation?.seq, 1);

  state = settingsStoreReducer(state, {
    type: 'mutationAccepted',
    snapshot: snapshot(3),
    kind: 'model',
  });
  assert.deepEqual(state.acceptedMutation, { seq: 2, kind: 'model' });
  const newerLoad = settingsStoreReducer(state, {
    type: 'loadAccepted',
    snapshot: snapshot(4),
  });
  assert.equal(newerLoad.snapshot?.revision, 4);
  assert.deepEqual(newerLoad.acceptedMutation, { seq: 2, kind: 'model' });
});

test('accepted mutations refresh only affected draft baselines and keep hidden tab edits', () => {
  const rev1 = snapshot(1);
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

  const rev2 = snapshot(2, { agent: agent({ max_steps: 20 }) });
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
  const rev3 = snapshot(3, {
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
    action: { type: 'setServerFeedback', feedback: savedFeedback() },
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
  const rev4 = snapshot(4, {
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

  const rev5 = snapshot(5, {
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
  const rev6 = snapshot(6, {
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
  const rev1 = snapshot(1);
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
      type: 'setToolsFeedback',
      feedback: serverFailureFeedback({ message: 'failed', field: 'x' }),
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
    action: { type: 'setAgentFeedback', feedback: savedFeedback() },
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

  const rev2 = snapshot(2, {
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
