import test from 'node:test';
import assert from 'node:assert/strict';
import {
  CUSTOM_MODEL_REF,
  agentDraftFromSettings,
  agentUpdateBody,
  apiKeySummary,
  emptyModelAliasDraft,
  emptyProviderDraft,
  isAgentDraftDirty,
  isLoopbackHost,
  isModelAliasDraftDirty,
  isNonLoopbackAddr,
  isProviderDraftDirty,
  isServerDraftDirty,
  isToolsDraftDirty,
  modelAliasCreateBody,
  modelAliasDraftFromAlias,
  modelAliasUpdateBody,
  modelContextUpdate,
  modelDeleteBlocker,
  modelDeleteSessionWarning,
  providerCreateBody,
  providerDeleteBlocker,
  providerDeleteSessionWarning,
  providerDraftFromProvider,
  providerTestBody,
  providerUpdateBody,
  secretWriteForDraft,
  serverAddrError,
  serverDraftFromSettings,
  serverUpdateBody,
  toolsDraftFromSettings,
  toolsUpdateBody,
  validateSettingsName,
} from './settings.ts';
import type { AgentDraft, ProviderDraft } from './settingsDrafts.ts';
import type {
  AgentSettings,
  ModelAliasSettings,
  ProviderSettings,
  ServerSettings,
  SettingsSnapshot,
  ToolsSettings,
} from './types.ts';

function provider(overrides: Partial<ProviderSettings> = {}): ProviderSettings {
  return {
    name: 'one',
    type: 'openai',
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
    ...overrides,
  };
}

function tools(): ToolsSettings {
  return { shell: { default_timeout_sec: 120, max_timeout_sec: 600, spill_retention_days: 7 } };
}

function server(overrides: Partial<ServerSettings> = {}): ServerSettings {
  return { addr: '127.0.0.1:8080', active_addr: '127.0.0.1:8080', restart_required: false, ...overrides };
}

test('secret writes reject ambiguous values and normalize environment references', () => {
  const createKey = { edit: 'replace' as const, mode: 'value' as const, value: '', env_var: '' };
  assert.deepEqual(secretWriteForDraft(createKey, false), { ok: true, value: { action: 'clear' } });
  assert.deepEqual(
    secretWriteForDraft({ ...createKey, value: '  sk-test  ' }, false),
    { ok: true, value: { action: 'set', value: 'sk-test' } },
  );
  assert.equal(secretWriteForDraft({ ...createKey, value: '${KEY}' }, false).ok, false);
  assert.equal(secretWriteForDraft({ ...createKey, value: '$KEY' }, false).ok, false);
  assert.match(
    secretWriteForDraft({ ...createKey, value: '$KEY' }, false).error ?? '',
    /Environment variable mode/,
  );
  assert.deepEqual(
    secretWriteForDraft({ ...createKey, mode: 'env', env_var: ' OPENAI_KEY ' }, false),
    { ok: true, value: { action: 'set', value: '${OPENAI_KEY}' } },
  );
  assert.equal(secretWriteForDraft({ ...createKey, mode: 'env', env_var: '1BAD' }, false).ok, false);
  assert.deepEqual(
    secretWriteForDraft({ ...createKey, edit: 'keep' }, true),
    { ok: true, value: { action: 'keep' } },
  );
  assert.deepEqual(
    secretWriteForDraft({ ...createKey, edit: 'clear' }, true),
    { ok: true, value: { action: 'clear' } },
  );
  assert.equal(secretWriteForDraft({ ...createKey, edit: 'replace', value: '' }, true).ok, false);
});

test('provider drafts map blank timeouts and validate URLs before building request bodies', () => {
  const existing = provider();
  const draft = providerDraftFromProvider(existing);
  assert.equal(draft.header_timeout_sec, '');
  assert.equal(draft.chunk_idle_timeout_sec, '30');
  assert.equal(draft.api_key.edit, 'keep');
  assert.equal(isProviderDraftDirty(draft, existing), false);
  assert.equal(isProviderDraftDirty({ ...draft, header_timeout_sec: '5' }, existing), true);
  assert.equal(
    isProviderDraftDirty({ ...draft, api_key: { ...draft.api_key, value: 'ignored' } }, existing),
    false,
  );

  const create: ProviderDraft = {
    ...emptyProviderDraft(),
    name: '  two  ',
    base_url: '  https://example.com/v1  ',
    api_key: { edit: 'replace', mode: 'value', value: '', env_var: '' },
  };
  const created = providerCreateBody(create, 7);
  assert.equal(created.ok, true);
  if (created.ok) {
    assert.deepEqual(created.body, {
      base_revision: 7,
      name: 'two',
      type: 'openai',
      base_url: 'https://example.com/v1',
      auto_discover: true,
      header_timeout_sec: 0,
      chunk_idle_timeout_sec: 0,
      api_key: { action: 'clear' },
    });
  }

  const goDraft = {
    ...create,
    name: 'go',
    type: 'opencode-go' as const,
    base_url: '',
  };
  const goBody = providerCreateBody(goDraft, 1);
  assert.equal(goBody.ok, true);
  assert.equal(providerCreateBody({ ...goDraft, base_url: 'https://x.test/openai/v1' }, 1).ok, false);
  assert.equal(providerCreateBody({ ...create, base_url: '' }, 1).ok, false);
  assert.equal(providerCreateBody({ ...create, base_url: 'https://u:p@x.test/v1' }, 1).ok, false);
  assert.equal(providerCreateBody({ ...create, base_url: 'https://x.test/v1?q=1' }, 1).ok, false);
  assert.equal(providerCreateBody({ ...create, name: 'bad/name' }, 1).ok, false);
  assert.equal(providerCreateBody({ ...create, header_timeout_sec: '-1' }, 1).ok, false);
  assert.equal(providerCreateBody({ ...create, chunk_idle_timeout_sec: '1.5' }, 1).ok, false);
  assert.equal(validateSettingsName('name_1.a-b'), null);
  assert.notEqual(validateSettingsName('..'), null);
  assert.notEqual(validateSettingsName('.'), null);

  const update = providerUpdateBody(
    { ...draft, base_url: 'https://example.com/v2' },
    9,
  );
  assert.equal(update.ok, true);
  if (update.ok) {
    assert.equal('name' in update.body, false);
    assert.equal(update.body.base_revision, 9);
    assert.deepEqual(update.body.api_key, { action: 'keep' });
  }
  assert.equal(providerUpdateBody({ ...draft, api_key: { ...draft.api_key, edit: 'replace' } }, 9).ok, false);
  const testBody = providerTestBody({ ...emptyProviderDraft(), name: '', base_url: 'https://x.test/v1' }, false);
  assert.equal(testBody.ok, true);
  if (testBody.ok) assert.equal('name' in testBody.body, false);
  const editTestBody = providerTestBody(draft, true);
  assert.equal(editTestBody.ok, true);
  if (editTestBody.ok) {
    assert.equal(editTestBody.body.name, 'one');
    assert.deepEqual(editTestBody.body.api_key, { action: 'keep' });
  }
});

test('model alias drafts default blank context window to zero and validate fields', () => {
  const existing = model();
  const draft = modelAliasDraftFromAlias(existing);
  assert.equal(draft.context_window, '');
  assert.equal(isModelAliasDraftDirty(draft, existing), false);
  assert.equal(isModelAliasDraftDirty({ ...draft, model: 'other' }, existing), true);
  const fresh = emptyModelAliasDraft('one');
  assert.equal(isModelAliasDraftDirty(fresh, null, 'one'), false);
  assert.equal(isModelAliasDraftDirty({ ...fresh, provider: 'two' }, null, 'one'), true);

  const created = modelAliasCreateBody(
    { ...emptyModelAliasDraft('one'), alias: ' fast ', model: ' gpt-4o ', name: ' Fast ' },
    3,
  );
  assert.equal(created.ok, true);
  if (created.ok) {
    assert.deepEqual(created.body, {
      base_revision: 3,
      alias: 'fast',
      provider: 'one',
      model: 'gpt-4o',
      name: 'Fast',
      context_window: 0,
    });
  }
  assert.equal(
    modelAliasCreateBody({ ...emptyModelAliasDraft('one'), alias: 'fast', model: 'm', context_window: '4096' }, 1).ok,
    true,
  );
  assert.equal(
    modelAliasCreateBody({ ...emptyModelAliasDraft('one'), alias: 'fast', model: 'm', context_window: '0' }, 1).ok,
    false,
  );
  const badAlias = modelAliasCreateBody(
    { ...emptyModelAliasDraft('one'), alias: 'bad/alias', model: 'm' },
    1,
  );
  assert.equal(badAlias.ok, false);
  if (!badAlias.ok) {
    assert.match(badAlias.errors.alias, /^Alias must be/);
  }
  assert.equal(modelAliasCreateBody({ ...emptyModelAliasDraft('one'), alias: 'fast', model: '' }, 1).ok, false);
  assert.equal(modelAliasCreateBody({ ...emptyModelAliasDraft(''), alias: 'fast', model: 'm' }, 1).ok, false);
  const updated = modelAliasUpdateBody(draft, 5);
  assert.equal(updated.ok, true);
  if (updated.ok) assert.equal('alias' in updated.body, false);
  const legacyTarget = model({ alias: 'p/dynamic', provider: 'p', model: 'dynamic' });
  const legacy = modelAliasDraftFromAlias(legacyTarget);
  assert.equal(isModelAliasDraftDirty(legacy, legacyTarget, 'one'), false);
  const legacyBody = modelAliasUpdateBody(legacy, 5);
  assert.equal(legacyBody.ok, true);
  if (legacyBody.ok) assert.equal(legacyBody.body.model, 'dynamic');
});

test('agent conversion keeps custom text isolated and validates numeric fields', () => {
  const base = agent();
  const draft = agentDraftFromSettings(base);
  assert.equal(isAgentDraftDirty(draft, base), false);
  const withCustomLeftover: AgentDraft = {
    ...draft,
    default_model: { select: 'gpt-4o', custom: 'ignored/model' },
  };
  const body = agentUpdateBody(withCustomLeftover, 2);
  assert.equal(body.ok, true);
  if (body.ok) assert.equal(body.body.default_model, 'gpt-4o');

  const custom = agentUpdateBody(
    {
      ...draft,
      default_model: { select: CUSTOM_MODEL_REF, custom: ' provider/model ' },
      compaction: { ...draft.compaction, model: { select: CUSTOM_MODEL_REF, custom: 'p/m' } },
    },
    4,
  );
  assert.equal(custom.ok, true);
  if (custom.ok) {
    assert.equal(custom.body.default_model, 'provider/model');
    assert.equal(custom.body.compaction.model, 'p/m');
  }
  assert.equal(
    agentUpdateBody({ ...draft, default_model: { select: CUSTOM_MODEL_REF, custom: '' } }, 1).ok,
    false,
  );
  assert.equal(
    agentUpdateBody({ ...draft, compaction: { ...draft.compaction, reserve_tokens: '0' } }, 1).ok,
    false,
  );
  assert.equal(
    agentUpdateBody({ ...draft, compaction: { ...draft.compaction, keep_recent_tokens: '1.5' } }, 1).ok,
    false,
  );
  assert.equal(agentUpdateBody({ ...draft, max_steps: '-1' }, 1).ok, false);
  const disabled = agentUpdateBody(
    { ...draft, compaction: { ...draft.compaction, enabled: false } },
    1,
  );
  assert.equal(disabled.ok, true);
  if (disabled.ok) {
    assert.equal(disabled.body.compaction.enabled, false);
    assert.equal(disabled.body.compaction.reserve_tokens, 16384);
  }
  assert.equal(
    isAgentDraftDirty({ ...draft, default_model: { select: 'gpt-4o', custom: 'leftover' } }, base),
    true,
  );
  assert.equal(
    isAgentDraftDirty(
      { ...draft, default_model: { select: draft.default_model.select, custom: 'leftover' } },
      base,
    ),
    false,
  );
});

test('tools drafts reject non-positive values and enforce maximum >= default', () => {
  const base = tools();
  const draft = toolsDraftFromSettings(base);
  assert.equal(isToolsDraftDirty(draft, base), false);
  assert.equal(isToolsDraftDirty({ ...draft, default_timeout_sec: '90' }, base), true);
  assert.equal(toolsUpdateBody(draft, 1).ok, true);
  const lessThanDefault = toolsUpdateBody(
    { ...draft, default_timeout_sec: '600', max_timeout_sec: '120' },
    1,
  );
  assert.equal(lessThanDefault.ok, false);
  if (!lessThanDefault.ok) {
    assert.notEqual(lessThanDefault.errors['tools.shell.default_timeout_sec'], undefined);
    assert.equal(lessThanDefault.errors['tools.shell.max_timeout_sec'], undefined);
  }
  assert.equal(toolsUpdateBody({ ...draft, default_timeout_sec: '0' }, 1).ok, false);
  assert.equal(toolsUpdateBody({ ...draft, max_timeout_sec: '-2' }, 1).ok, false);
  assert.equal(toolsUpdateBody({ ...draft, spill_retention_days: '1.5' }, 1).ok, false);
});

test('server address validation and loopback detection cover host and port edge cases', () => {
  for (const valid of [
    ':8080',
    '127.0.0.1:8080',
    '[::1]:8080',
    '[fe80::1]:8080',
    '[localhost]:8080',
    '[127.0.0.1]:80',
    'localhost:80',
    '0.0.0.0:80',
    'example.com:8080',
    '01.2.3.4:8080',
    '127.0.0.999:8080',
  ]) {
    assert.equal(serverAddrError(valid), null, valid);
  }
  for (const invalid of [
    '',
    'localhost',
    'localhost:0',
    'localhost:65536',
    'localhost:http',
    '::1:8080',
    '[::1%lo]:8080',
    '[::::]:80',
    '[localhost:8080',
    'http://localhost:8080',
    'bad host:8080',
    'localhost.:8080',
  ]) {
    assert.notEqual(serverAddrError(invalid), null, invalid);
  }

  assert.equal(isLoopbackHost('localhost'), true);
  assert.equal(isLoopbackHost('127.0.0.1'), true);
  assert.equal(isLoopbackHost('127.8.9.10'), true);
  assert.equal(isLoopbackHost('::1'), true);
  assert.equal(isLoopbackHost('0.0.0.0'), false);
  assert.equal(isLoopbackHost('::'), false);
  assert.equal(isLoopbackHost('192.168.1.2'), false);
  assert.equal(isLoopbackHost('example.com'), false);
  assert.equal(isNonLoopbackAddr(':8080'), true);
  assert.equal(isNonLoopbackAddr('0.0.0.0:8080'), true);
  assert.equal(isNonLoopbackAddr('[::]:8080'), true);
  assert.equal(isNonLoopbackAddr('example.com:80'), true);
  assert.equal(isNonLoopbackAddr('[::1]:8080'), false);
  assert.equal(isNonLoopbackAddr('127.0.0.1:8080'), false);
  assert.equal(isNonLoopbackAddr('localhost:8080'), false);

  const current = server();
  assert.equal(serverDraftFromSettings(current), '127.0.0.1:8080');
  assert.equal(isServerDraftDirty(' 127.0.0.1:8080 ', current), false);
  assert.equal(isServerDraftDirty('0.0.0.0:8080', current), true);
  assert.equal(serverUpdateBody(' 127.0.0.1:9000 ', 8).ok, true);
  assert.equal(serverUpdateBody('nope', 8).ok, false);
});

test('delete blockers distinguish hard references, last provider, and session warnings', () => {
  assert.equal(modelDeleteBlocker(model()), null);
  const referencedModel = modelDeleteBlocker(
    model({ alias: 'fast', referenced_by: ['agent.default_model'] }),
  );
  assert.deepEqual(referencedModel, {
    title: 'Can\'t delete model alias "fast"',
    message: 'Used by agent.default_model. Change it in Agent settings first.',
    actions: ['agent'],
  });

  const last = providerDeleteBlocker(provider({ name: 'only' }), [provider({ name: 'only' })]);
  assert.deepEqual(last, {
    title: 'Can\'t delete provider "only"',
    message: 'At least one provider is required.',
    actions: [],
  });
  const providerBlocked = providerDeleteBlocker(
    provider({
      name: 'p',
      model_aliases: ['a', 'b'],
      referenced_by: ['agent.default_model', 'models.a', 'models.b'],
    }),
    [provider({ name: 'p' }), provider({ name: 'q' })],
  );
  assert.equal(providerBlocked?.actions.join(','), 'models,agent');
  assert.match(providerBlocked?.message ?? '', /Used by model aliases: a, b\. Delete those aliases first\./);
  assert.match(providerBlocked?.message ?? '', /Used by agent\.default_model\. Change it in Agent settings first\./);
  assert.equal(
    providerDeleteBlocker(provider({ name: 'p' }), [provider({ name: 'p' }), provider({ name: 'q' })]),
    null,
  );

  assert.equal(modelDeleteSessionWarning(model()), null);
  assert.match(
    modelDeleteSessionWarning(model({ session_count: 2 })) ?? '',
    /^2 saved sessions still use this model\. Their next message will fail until you choose another model in those sessions\.$/,
  );
  assert.match(
    modelDeleteSessionWarning(model({ session_count: 1 })) ?? '',
    /^1 saved session still uses this model\. Its next message will fail until you choose another model in that session\.$/,
  );
  assert.match(
    providerDeleteSessionWarning(provider({ session_count: 1 })) ?? '',
    /^1 saved session still uses this provider\. Its next message will fail until you choose another provider in that session\.$/,
  );
  assert.match(
    modelDeleteBlocker(model({ alias: 'p/dynamic', referenced_by: ['agent.default_model'] }))?.title ?? '',
    /"p\/dynamic"/,
  );
  assert.deepEqual(apiKeySummary({ configured: false }), { text: 'Key: not set', warning: null });
  assert.deepEqual(apiKeySummary({ configured: true, source: 'inline' }), {
    text: 'Key: stored in config',
    warning: null,
  });
  assert.deepEqual(
    apiKeySummary({ configured: true, source: 'env', env_var: 'KEY', env_present: false }),
    { text: 'Key: ${KEY}', warning: 'Environment variable is not set' },
  );
});

test('model context updates use the snapshot model entry or the fallback value', () => {
  const snapshot: SettingsSnapshot = {
    revision: 1,
    server: server(),
    providers: [provider()],
    models: [
      model({ alias: 'fast', context_window: 64000, effective_context_window: 64000 }),
      model({ alias: 'p/dynamic', context_window: 0, effective_context_window: 128000 }),
    ],
    agent: agent(),
    tools: tools(),
  };
  assert.deepEqual(modelContextUpdate(snapshot, 'fast', 32000), {
    contextWindow: 64000,
    isDefault: false,
  });
  assert.deepEqual(modelContextUpdate(snapshot, 'p/dynamic', 32000), {
    contextWindow: 128000,
    isDefault: true,
  });
  assert.deepEqual(modelContextUpdate(snapshot, 'missing', 32000), {
    contextWindow: 32000,
    isDefault: false,
  });
});

test('legacy provider names bypass edit validation and keep raw leading and trailing spaces', () => {
  const legacy = provider({ name: ' legacy ', base_url: 'https://example.com/v1' });
  const draft = providerDraftFromProvider(legacy);
  assert.equal(draft.name, ' legacy ');
  assert.equal(isProviderDraftDirty(draft, legacy), false);

  const update = providerUpdateBody(draft, 4);
  assert.equal(update.ok, true);
  if (update.ok) {
    assert.equal('name' in update.body, false);
    assert.equal(update.body.base_revision, 4);
  }

  const editKeep = providerTestBody(draft, true);
  assert.equal(editKeep.ok, true);
  if (editKeep.ok) {
    assert.equal(editKeep.body.name, ' legacy ');
    assert.deepEqual(editKeep.body.api_key, { action: 'keep' });
  }
  const clearDraft: ProviderDraft = {
    ...draft,
    api_key: { edit: 'clear', mode: 'value', value: '', env_var: '' },
  };
  const editClear = providerTestBody(clearDraft, true);
  assert.equal(editClear.ok, true);
  if (editClear.ok) {
    assert.equal(editClear.body.name, ' legacy ');
    assert.deepEqual(editClear.body.api_key, { action: 'clear' });
  }
  const setDraft: ProviderDraft = {
    ...draft,
    api_key: { edit: 'replace', mode: 'value', value: 'key', env_var: '' },
  };
  const editSet = providerTestBody(setDraft, true);
  assert.equal(editSet.ok, true);
  if (editSet.ok) {
    assert.equal(editSet.body.name, ' legacy ');
    assert.deepEqual(editSet.body.api_key, { action: 'set', value: 'key' });
  }

  const spaced = providerDraftFromProvider(provider({ name: 'legacy provider' }));
  const spacedTest = providerTestBody(spaced, true);
  assert.equal(spacedTest.ok, true);
  if (spacedTest.ok) assert.equal(spacedTest.body.name, 'legacy provider');

  const newDraft: ProviderDraft = {
    ...emptyProviderDraft(),
    name: 'bad name',
    base_url: 'https://example.com/v1',
  };
  const newTest = providerTestBody(newDraft, false);
  assert.equal(newTest.ok, false);
  if (!newTest.ok) assert.notEqual(newTest.errors.name, undefined);
  assert.equal(providerCreateBody(newDraft, 1).ok, false);
});

test('model aliases preserve raw legacy provider keys with surrounding spaces', () => {
  const target = model({ alias: 'fast', provider: ' legacy ', model: 'm' });
  const draft = modelAliasDraftFromAlias(target);
  assert.equal(isModelAliasDraftDirty(draft, target), false);
  const updated = modelAliasUpdateBody(draft, 2);
  assert.equal(updated.ok, true);
  if (updated.ok) assert.equal(updated.body.provider, ' legacy ');

  const created = modelAliasCreateBody(
    { ...emptyModelAliasDraft(' legacy '), alias: 'fresh', model: 'm' },
    3,
  );
  assert.equal(created.ok, true);
  if (created.ok) assert.equal(created.body.provider, ' legacy ');
});
