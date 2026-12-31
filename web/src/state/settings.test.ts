import test from 'node:test';
import assert from 'node:assert/strict';
import {
  CUSTOM_MODEL_REF,
  OAuthFlowController,
  SnapshotGate,
  acceptSnapshotRevision,
  agentDraftFromSettings,
  agentUpdateBody,
  apiKeySummary,
  emptyModelAliasDraft,
  emptyProviderDraft,
  isAgentDraftDirty,
  isLoopbackHost,
  isModelAliasDraftDirty,
  isNonLoopbackAddr,
  isOAuthExpired,
  isProviderDraftDirty,
  isServerDraftDirty,
  isToolsDraftDirty,
  nextOAuthPollStep,
  oauthAccountSummary,
  oauthLoginDeadline,
  modelAliasCreateBody,
  modelAliasDraftFromAlias,
  modelAliasUpdateBody,
  modelContextUpdate,
  modelDeleteBlocker,
  modelDeleteSessionWarning,
  oauthPollDelayMs,
  oauthWaitingFlow,
  providerCreateBody,
  providerDeleteBlocker,
  providerDeleteSessionWarning,
  providerDraftFromProvider,
  providerTestBody,
  providerUpdateBody,
  routeProviderTestFailure,
  safeOAuthLink,
  secretWriteForDraft,
  serverAddrError,
  serverDraftFromSettings,
  serverUpdateBody,
  toolsDraftFromSettings,
  toolsUpdateBody,
  validateSettingsName,
  withProviderAuthMethod,
  withProviderType,
  type OAuthFlow,
} from './settings.ts';
import type { AgentDraft, ProviderDraft } from './settingsDrafts.ts';
import type {
  AgentSettings,
  ModelAliasSettings,
  OAuthLoginStart,
  OAuthPollOutcome,
  OAuthStartOutcome,
  ProviderSettings,
  ServerSettings,
  SettingsChangeKind,
  SettingsMutationFailure,
  SettingsMutationResult,
  SettingsSnapshot,
  ToolsSettings,
} from './types.ts';

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

function timerHarness() {
  let nextId = 1;
  const timers = new Map<number, () => void>();
  return {
    timers,
    setTimer: (callback: () => void) => {
      const id = nextId++;
      timers.set(id, callback);
      return id;
    },
    clearTimer: (handle: unknown) => {
      timers.delete(handle as number);
    },
    fire: () => {
      const callbacks = [...timers.values()];
      timers.clear();
      callbacks.forEach((callback) => callback());
    },
  };
}

const oauthLogin: OAuthLoginStart = {
  login_id: 'l1',
  user_code: 'ABCD',
  verification_uri: 'https://verify.test',
  verification_uri_complete: 'https://verify.test?code=ABCD',
  expires_in: 60,
  interval: 5,
};

function snapshotWithRevision(revision: number): SettingsSnapshot {
  return {
    revision,
    server: server(),
    providers: [provider()],
    models: [],
    agent: agent(),
    tools: tools(),
  };
}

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
      auth_method: 'api_key',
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

  const oauthSaved = provider({
    name: 'go',
    type: 'opencode-go',
    auth_method: 'oauth',
    base_url: 'https://opencode.ai/inference/go',
    oauth: { signed_in: false },
  });
  const oauthDraft = providerDraftFromProvider(oauthSaved);
  assert.equal(oauthDraft.auth_method, 'oauth');
  assert.equal(isProviderDraftDirty(oauthDraft, oauthSaved), false);
  assert.equal(isProviderDraftDirty({ ...oauthDraft, auth_method: 'api_key' }, oauthSaved), true);
  assert.equal(withProviderType(oauthDraft, 'openai').auth_method, 'api_key');
  assert.equal(withProviderType(oauthDraft, 'opencode-go').auth_method, 'oauth');
  const freshOauthDraft: ProviderDraft = {
    ...emptyProviderDraft(),
    name: 'go',
    type: 'opencode-go',
    auth_method: 'oauth',
    base_url: '',
  };
  assert.equal(isProviderDraftDirty(freshOauthDraft, null), true);
  assert.equal(isProviderDraftDirty(emptyProviderDraft(), null), false);
});

test('oauth provider bodies emit null api_key and require the default endpoint', () => {
  const base: ProviderDraft = {
    ...emptyProviderDraft(),
    name: 'go',
    type: 'opencode-go',
    auth_method: 'oauth',
    base_url: '',
  };
  const created = providerCreateBody(base, 3);
  assert.equal(created.ok, true);
  if (created.ok) {
    assert.deepEqual(created.body, {
      base_revision: 3,
      name: 'go',
      type: 'opencode-go',
      auth_method: 'oauth',
      base_url: '',
      auto_discover: true,
      header_timeout_sec: 0,
      chunk_idle_timeout_sec: 0,
      api_key: null,
    });
  }
  assert.equal(
    providerCreateBody({ ...base, base_url: ' https://opencode.ai/inference/go/ ' }, 1).ok,
    true,
  );
  const wrongUrl = providerCreateBody({ ...base, base_url: 'https://x.test/v1' }, 1);
  assert.equal(wrongUrl.ok, false);
  if (!wrongUrl.ok) {
    assert.equal(
      wrongUrl.errors.base_url,
      'OpenCode account sign-in requires https://opencode.ai/inference/go.',
    );
  }
  const openaiOauth = providerCreateBody({ ...base, type: 'openai' }, 1);
  assert.equal(openaiOauth.ok, false);
  if (!openaiOauth.ok) assert.match(openaiOauth.errors.auth_method ?? '', /API key/);
  const update = providerUpdateBody({ ...base, base_url: 'https://opencode.ai/inference/go' }, 5);
  assert.equal(update.ok, true);
  if (update.ok) {
    assert.equal(update.body.auth_method, 'oauth');
    assert.equal(update.body.api_key, null);
  }
  const testBody = providerTestBody(base, true);
  assert.equal(testBody.ok, true);
  if (testBody.ok) {
    assert.equal(testBody.body.auth_method, 'oauth');
    assert.equal(testBody.body.api_key, null);
  }
  const badKeyDraft: ProviderDraft = {
    ...base,
    api_key: { edit: 'replace', mode: 'value', value: '$BAD', env_var: '' },
  };
  const skippedKey = providerTestBody(badKeyDraft, false);
  assert.equal(skippedKey.ok, true);
});

test('oauth login helpers clamp poll intervals, track deadlines, and choose orgs', () => {
  assert.equal(oauthPollDelayMs(5), 5000);
  assert.equal(oauthPollDelayMs(0), 1000);
  assert.equal(oauthPollDelayMs(0.5), 1000);
  const login = {
    login_id: 'l1',
    user_code: 'ABCD',
    verification_uri: 'https://verify.test',
    verification_uri_complete: 'https://verify.test?code=ABCD',
    expires_in: 60,
    interval: 5,
  };
  assert.equal(oauthLoginDeadline(login, 1000), 61000);
  const flow = oauthWaitingFlow(login, 1000);
  if (flow.phase !== 'waiting') return;
  assert.equal(flow.deadline, 61000);
  assert.equal(isOAuthExpired(flow.deadline, 60999), false);
  assert.equal(isOAuthExpired(flow.deadline, 61000), true);
  const pending = nextOAuthPollStep(flow, { status: 'pending', interval: 2 }, 2000);
  assert.deepEqual(pending, { kind: 'wait', flow, delayMs: 2000 });
  const orgs = [
    { id: 'o2', name: 'Org Two' },
    { id: 'o1', name: 'Org One' },
  ];
  const choose = nextOAuthPollStep(flow, { status: 'choose_org', orgs }, 2000);
  assert.equal(choose.kind, 'choose');
  if (choose.kind === 'choose' && choose.flow.phase === 'choosing') {
    assert.deepEqual(choose.flow.orgs, orgs);
    assert.deepEqual(choose.flow.orgs.map((org) => org.id), ['o2', 'o1']);
  }
  const expired = nextOAuthPollStep(flow, { status: 'pending', interval: 1 }, 61000);
  assert.deepEqual(expired, { kind: 'expired', flow: { phase: 'expired' } });
  const expiredChoose = nextOAuthPollStep(flow, { status: 'choose_org', orgs }, 61000);
  assert.deepEqual(expiredChoose, { kind: 'expired', flow: { phase: 'expired' } });
  const snapshot: SettingsSnapshot = {
    revision: 2,
    server: server(),
    providers: [provider()],
    models: [],
    agent: agent(),
    tools: tools(),
  };
  const complete = nextOAuthPollStep(flow, { status: 'complete', snapshot }, 61000);
  assert.deepEqual(complete, { kind: 'complete' });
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
  const maxDepth = agentUpdateBody(
    { ...draft, subagents: { ...draft.subagents, max_depth: ' 3 ' } },
    1,
  );
  assert.equal(maxDepth.ok, true);
  if (maxDepth.ok) assert.equal(maxDepth.body.subagents.max_depth, 3);
  for (const invalid of ['0', '-1', '', '1.5']) {
    const result = agentUpdateBody(
      { ...draft, subagents: { ...draft.subagents, max_depth: invalid } },
      1,
    );
    assert.equal(result.ok, false, `max_depth ${JSON.stringify(invalid)} must be rejected`);
    if (!result.ok) {
      assert.notEqual(result.errors['agent.subagents.max_depth'], undefined);
    }
  }
  const bothInvalid = agentUpdateBody(
    {
      ...draft,
      subagents: { ...draft.subagents, max_depth: '0' },
      compaction: { ...draft.compaction, reserve_tokens: '0' },
    },
    1,
  );
  assert.equal(bothInvalid.ok, false);
  if (!bothInvalid.ok) {
    assert.deepEqual(Object.keys(bothInvalid.errors), [
      'agent.subagents.max_depth',
      'agent.compaction.reserve_tokens',
    ]);
  }
  assert.equal(
    isAgentDraftDirty({ ...draft, subagents: { max_depth: '2' } }, base),
    true,
  );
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

test('auth method switches reset hidden api key drafts and ignore oauth key fields', () => {
  const savedOAuth = provider({
    name: 'go',
    type: 'opencode-go',
    auth_method: 'oauth',
    base_url: 'https://opencode.ai/inference/go',
    oauth: { signed_in: false },
  });
  const oauthDraft = providerDraftFromProvider(savedOAuth);
  const switched = withProviderAuthMethod(oauthDraft, 'api_key');
  assert.equal(switched.auth_method, 'api_key');
  assert.deepEqual(switched.api_key, {
    edit: 'replace',
    mode: 'value',
    value: '',
    env_var: '',
  });
  assert.equal(isProviderDraftDirty(switched, savedOAuth), true);
  const backToOAuth = withProviderAuthMethod(switched, 'oauth');
  assert.equal(backToOAuth.auth_method, 'oauth');
  assert.equal(isProviderDraftDirty(backToOAuth, savedOAuth), false);
  const hiddenKey = { edit: 'replace' as const, mode: 'env' as const, value: '', env_var: 'KEY' };
  const hiddenEdit = { ...oauthDraft, api_key: hiddenKey };
  assert.equal(isProviderDraftDirty(hiddenEdit, savedOAuth), false);
  const update = providerUpdateBody(hiddenEdit, 2);
  assert.equal(update.ok, true);
  if (update.ok) {
    assert.equal(update.body.auth_method, 'oauth');
    assert.equal(update.body.api_key, null);
  }
  const created = providerCreateBody(
    {
      ...emptyProviderDraft(),
      name: 'go',
      type: 'opencode-go',
      auth_method: 'oauth',
      base_url: '',
      api_key: hiddenKey,
    },
    1,
  );
  assert.equal(created.ok, true);
  if (created.ok) assert.equal(created.body.api_key, null);
});

test('auth method and type changes enforce oauth endpoint and dirty transitions', () => {
  const goApiKey = provider({
    name: 'go',
    type: 'opencode-go',
    auth_method: 'api_key',
    base_url: 'https://example.com/v1',
  });
  const draft = providerDraftFromProvider(goApiKey);
  assert.equal(isProviderDraftDirty(draft, goApiKey), false);
  const oauthDraft = withProviderAuthMethod(draft, 'oauth');
  assert.equal(isProviderDraftDirty(oauthDraft, goApiKey), true);
  const blocked = providerCreateBody(oauthDraft, 1);
  assert.equal(blocked.ok, false);
  if (!blocked.ok) {
    assert.equal(
      blocked.errors.base_url,
      'OpenCode account sign-in requires https://opencode.ai/inference/go.',
    );
  }
  assert.equal(providerUpdateBody(oauthDraft, 2).ok, false);
  assert.equal(providerTestBody(oauthDraft, true).ok, false);
  const emptyBase = { ...oauthDraft, base_url: '' };
  assert.equal(providerCreateBody(emptyBase, 1).ok, true);
  const update = providerUpdateBody(emptyBase, 2);
  assert.equal(update.ok, true);
  if (update.ok) {
    assert.equal(update.body.auth_method, 'oauth');
    assert.equal(update.body.api_key, null);
  }
  const testBody = providerTestBody(emptyBase, true);
  assert.equal(testBody.ok, true);
  if (testBody.ok) {
    assert.equal(testBody.body.auth_method, 'oauth');
    assert.equal(testBody.body.api_key, null);
  }
  assert.equal(
    providerCreateBody({ ...oauthDraft, base_url: 'https://opencode.ai/inference/go/' }, 1).ok,
    true,
  );
  const openaiDraft = { ...emptyProviderDraft(), name: 'x', base_url: 'https://x.test/v1' };
  const goDraft = withProviderType(openaiDraft, 'opencode-go');
  assert.equal(goDraft.type, 'opencode-go');
  assert.equal(goDraft.auth_method, 'api_key');
  const oauthGo = {
    ...emptyProviderDraft(),
    name: 'go',
    type: 'opencode-go' as const,
    auth_method: 'oauth' as const,
    base_url: '',
  };
  const oauthToOpenai = withProviderType(
    { ...oauthGo, api_key: { edit: 'keep', mode: 'env', value: '', env_var: 'KEY' } },
    'openai',
  );
  assert.equal(oauthToOpenai.auth_method, 'api_key');
  assert.equal(oauthToOpenai.type, 'openai');
  assert.deepEqual(oauthToOpenai.api_key, {
    edit: 'replace',
    mode: 'value',
    value: '',
    env_var: '',
  });
  const editedKey = {
    edit: 'replace' as const,
    mode: 'env' as const,
    value: '',
    env_var: 'OPENAI_KEY',
  };
  const apiKeyOpenai = withProviderType(
    { ...providerDraftFromProvider(goApiKey), api_key: editedKey },
    'openai',
  );
  assert.equal(apiKeyOpenai.auth_method, 'api_key');
  assert.equal(apiKeyOpenai.type, 'openai');
  assert.deepEqual(apiKeyOpenai.api_key, editedKey);
  assert.equal(isProviderDraftDirty(apiKeyOpenai, goApiKey), true);
  const savedOauth = provider({
    name: 'go',
    type: 'opencode-go',
    auth_method: 'oauth',
    base_url: 'https://opencode.ai/inference/go',
    oauth: { signed_in: false },
  });
  const savedOauthOpenai = withProviderType(providerDraftFromProvider(savedOauth), 'openai');
  assert.equal(savedOauthOpenai.auth_method, 'api_key');
  assert.equal(savedOauthOpenai.api_key.edit, 'replace');
  assert.equal(isProviderDraftDirty(savedOauthOpenai, savedOauth), true);
});

test('legacy provider names survive oauth draft round-trips and bodies', () => {
  const legacy = provider({
    name: ' legacy go ',
    type: 'opencode-go',
    auth_method: 'oauth',
    base_url: 'https://opencode.ai/inference/go',
    oauth: { signed_in: true, org_name: 'Org' },
  });
  const draft = providerDraftFromProvider(legacy);
  assert.equal(draft.name, ' legacy go ');
  assert.equal(draft.auth_method, 'oauth');
  assert.equal(isProviderDraftDirty(draft, legacy), false);
  const update = providerUpdateBody(draft, 6);
  assert.equal(update.ok, true);
  if (update.ok) {
    assert.equal('name' in update.body, false);
    assert.equal(update.body.auth_method, 'oauth');
    assert.equal(update.body.api_key, null);
  }
  const testBody = providerTestBody(draft, true);
  assert.equal(testBody.ok, true);
  if (testBody.ok) {
    assert.equal(testBody.body.name, ' legacy go ');
    assert.equal(testBody.body.auth_method, 'oauth');
    assert.equal(testBody.body.api_key, null);
  }
});

test('oauth link, account summary, test failure routing, and snapshot guards enforce contracts', () => {
  const base = { verification_uri_complete: '', verification_uri: 'https://verify.test/code' };
  assert.equal(safeOAuthLink(base), 'https://verify.test/code');
  assert.equal(
    safeOAuthLink({ ...base, verification_uri_complete: 'http://localhost:3000/device' }),
    'http://localhost:3000/device',
  );
  assert.equal(
    safeOAuthLink({ ...base, verification_uri_complete: 'javascript:alert(1)' }),
    null,
  );
  assert.equal(
    safeOAuthLink({
      verification_uri_complete: 'data:text/html,hi',
      verification_uri: 'data:text/html,hi',
    }),
    null,
  );
  assert.equal(safeOAuthLink({ verification_uri_complete: 'not a url', verification_uri: '' }), null);
  assert.equal(safeOAuthLink({ verification_uri_complete: '', verification_uri: '' }), null);
  assert.equal(oauthAccountSummary(undefined), 'Account: not signed in');
  assert.equal(oauthAccountSummary({ signed_in: false }), 'Account: not signed in');
  assert.equal(oauthAccountSummary({ signed_in: true }), 'Account: signed in');
  assert.equal(
    oauthAccountSummary({ signed_in: true, org_name: 'Org', org_id: 'org-1' }),
    'Account: signed in - Org (org-1)',
  );
  const fields = { name: 'provider-form-name', api_key: 'provider-api-key-value' };
  assert.deepEqual(routeProviderTestFailure({ message: 'bad key', field: 'api_key' }, fields), {
    kind: 'field',
    field: 'api_key',
    message: 'bad key',
  });
  assert.deepEqual(routeProviderTestFailure({ message: 'oauth failed', field: 'oauth' }, fields), {
    kind: 'message',
    message: 'oauth failed',
  });
  assert.deepEqual(routeProviderTestFailure({ message: 'network' }, fields), {
    kind: 'message',
    message: 'network',
  });
  assert.equal(acceptSnapshotRevision(null, 1), true);
  assert.equal(acceptSnapshotRevision(2, 2), true);
  assert.equal(acceptSnapshotRevision(2, 3), true);
  assert.equal(acceptSnapshotRevision(3, 2), false);
});

test('snapshot gate clears stale and notifies only on accepted snapshots, including equal reloads', () => {
  const gate = new SnapshotGate();
  const snap = (revision: number): SettingsSnapshot => ({
    revision,
    server: server(),
    providers: [provider()],
    models: [],
    agent: agent(),
    tools: tools(),
  });
  const events: string[] = [];
  const effects = {
    setSnapshot: (snapshot: SettingsSnapshot) => events.push(`set:${snapshot.revision}`),
    clearStale: () => events.push('clear'),
    onChanged: (kind: SettingsChangeKind) => events.push(`changed:${kind}`),
  };
  assert.equal(gate.accept(snap(2), 'provider', effects), true);
  assert.deepEqual(events, ['set:2', 'clear', 'changed:provider']);
  events.length = 0;
  assert.equal(gate.accept(snap(1), 'provider', effects), false);
  assert.deepEqual(events, []);
  assert.equal(gate.accept(snap(2), undefined, effects), true);
  assert.deepEqual(events, ['set:2', 'clear']);
  events.length = 0;
  assert.equal(gate.accept(snap(3), undefined, effects), true);
  assert.deepEqual(events, ['set:3', 'clear']);
});

test('oauth flow controller cancels on context change and ignores stale poll responses', async () => {
  const cancelCalls: Array<[string, string]> = [];
  const pollCalls: Array<[string, string]> = [];
  const flows: OAuthFlow[] = [];
  const timers = timerHarness();
  let pollResolve!: (outcome: OAuthPollOutcome) => void;
  const controller = new OAuthFlowController({
    actions: {
      startProviderOAuth: () => Promise.resolve<OAuthStartOutcome>({ ok: true, login: oauthLogin }),
      pollProviderOAuth: (name, loginId) => {
        pollCalls.push([name, loginId]);
        return new Promise<OAuthPollOutcome>((resolve) => {
          pollResolve = resolve;
        });
      },
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
      selectProviderOAuthOrg: () =>
        Promise.resolve<SettingsMutationResult>({ ok: false, failure: { message: 'unused' } }),
    },
    onChange: (flow) => flows.push(flow),
    onError: () => undefined,
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  controller.activate();
  controller.setContext({ name: 'go', type: 'opencode-go', authMethod: 'oauth' });
  controller.start();
  await flush();
  timers.fire();
  assert.deepEqual(pollCalls, [['go', 'l1']]);
  controller.setContext({ name: 'other', type: 'opencode-go', authMethod: 'oauth' });
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  const flowCount = flows.length;
  pollResolve({ ok: true, status: { status: 'pending', interval: 1 } });
  await flush();
  assert.equal(flows.length, flowCount);
  assert.equal(timers.timers.size, 0);
  assert.equal(flows[flows.length - 1].phase, 'idle');
});

test('oauth flow controller cancels in-flight starts after disposal', async () => {
  let startResolve!: (outcome: OAuthStartOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  const flows: OAuthFlow[] = [];
  const timers = timerHarness();
  const controller = new OAuthFlowController({
    actions: {
      startProviderOAuth: () =>
        new Promise<OAuthStartOutcome>((resolve) => {
          startResolve = resolve;
        }),
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({ ok: true, status: { status: 'pending', interval: 5 } }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
      selectProviderOAuthOrg: () =>
        Promise.resolve<SettingsMutationResult>({ ok: false, failure: { message: 'unused' } }),
    },
    onChange: (flow) => flows.push(flow),
    onError: () => undefined,
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  controller.activate();
  controller.setContext({ name: 'go', type: 'opencode-go', authMethod: 'oauth' });
  controller.start();
  assert.equal(flows[flows.length - 1].phase, 'starting');
  controller.dispose();
  startResolve({ ok: true, login: oauthLogin });
  await flush();
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  assert.equal(flows.some((flow) => flow.phase === 'waiting'), false);
  assert.equal(timers.timers.size, 0);
});

test('oauth flow controller waits for cancel, keeps flow on failure, and expires login', async () => {
  let cancelResolve!: (failure: SettingsMutationFailure | null) => void;
  const cancelCalls: Array<[string, string]> = [];
  const errors: Array<SettingsMutationFailure | null> = [];
  const flows: OAuthFlow[] = [];
  const timers = timerHarness();
  let now = 1000;
  const controller = new OAuthFlowController({
    actions: {
      startProviderOAuth: () => Promise.resolve<OAuthStartOutcome>({ ok: true, login: oauthLogin }),
      pollProviderOAuth: () => Promise.resolve<OAuthPollOutcome>({ ok: true, status: { status: 'pending', interval: 5 } }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return new Promise<SettingsMutationFailure | null>((resolve) => {
          cancelResolve = resolve;
        });
      },
      selectProviderOAuthOrg: () =>
        Promise.resolve<SettingsMutationResult>({ ok: false, failure: { message: 'unused' } }),
    },
    onChange: (flow) => flows.push(flow),
    onError: (failure) => errors.push(failure),
    now: () => now,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  controller.activate();
  controller.setContext({ name: 'go', type: 'opencode-go', authMethod: 'oauth' });
  controller.start();
  await flush();
  const firstCancel = controller.cancel();
  cancelResolve({ code: 'in_use', message: 'provider is busy' });
  await firstCancel;
  assert.deepEqual(errors[errors.length - 1], { code: 'in_use', message: 'provider is busy' });
  assert.equal(flows[flows.length - 1].phase, 'waiting');
  assert.equal(timers.timers.size, 1);
  const secondCancel = controller.cancel();
  cancelResolve(null);
  await secondCancel;
  assert.equal(flows[flows.length - 1].phase, 'idle');
  assert.equal(cancelCalls.length, 2);
  controller.dispose();
  await flush();
  assert.equal(cancelCalls.length, 2);
  const disposable = new OAuthFlowController({
    actions: {
      startProviderOAuth: () => Promise.resolve<OAuthStartOutcome>({ ok: true, login: oauthLogin }),
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({ ok: true, status: { status: 'pending', interval: 5 } }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
      selectProviderOAuthOrg: () =>
        Promise.resolve<SettingsMutationResult>({ ok: false, failure: { message: 'unused' } }),
    },
    onChange: () => undefined,
    onError: () => undefined,
    now: () => now,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  disposable.activate();
  disposable.setContext({ name: 'go', type: 'opencode-go', authMethod: 'oauth' });
  disposable.start();
  await flush();
  now = 61000;
  timers.fire();
  assert.equal(cancelCalls[cancelCalls.length - 1][1], 'l1');
  disposable.dispose();
});

test('oauth flow controller finishes choosing on org success without cleanup cancel', async () => {
  const selectCalls: Array<[string, string, string]> = [];
  const cancelCalls: Array<[string, string]> = [];
  const errors: Array<SettingsMutationFailure | null> = [];
  const flows: OAuthFlow[] = [];
  const timers = timerHarness();
  const controller = new OAuthFlowController({
    actions: {
      startProviderOAuth: () => Promise.resolve<OAuthStartOutcome>({ ok: true, login: oauthLogin }),
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({
          ok: true,
          status: { status: 'choose_org', orgs: [{ id: 'org-1', name: 'Org One' }] },
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
      selectProviderOAuthOrg: (name, loginId, orgId) => {
        selectCalls.push([name, loginId, orgId]);
        return Promise.resolve<SettingsMutationResult>({
          ok: true,
          snapshot: snapshotWithRevision(4),
        });
      },
    },
    onChange: (flow) => flows.push(flow),
    onError: (failure) => errors.push(failure),
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  controller.activate();
  controller.setContext({ name: 'go', type: 'opencode-go', authMethod: 'oauth' });
  controller.start();
  await flush();
  timers.fire();
  await flush();
  assert.equal(flows[flows.length - 1].phase, 'choosing');
  await controller.selectOrg('org-1');
  assert.deepEqual(selectCalls, [['go', 'l1', 'org-1']]);
  assert.equal(flows[flows.length - 1].phase, 'idle');
  assert.equal(errors[errors.length - 1], null);
  assert.equal(timers.timers.size, 0);
  controller.dispose();
  assert.deepEqual(cancelCalls, []);
});

test('oauth flow controller retains choosing on org failure and allows retry', async () => {
  let attempts = 0;
  const selectCalls: Array<[string, string, string]> = [];
  const cancelCalls: Array<[string, string]> = [];
  const errors: Array<SettingsMutationFailure | null> = [];
  const flows: OAuthFlow[] = [];
  const timers = timerHarness();
  const controller = new OAuthFlowController({
    actions: {
      startProviderOAuth: () => Promise.resolve<OAuthStartOutcome>({ ok: true, login: oauthLogin }),
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({
          ok: true,
          status: {
            status: 'choose_org',
            orgs: [
              { id: 'org-1', name: 'Org One' },
              { id: 'org-2', name: 'Org Two' },
            ],
          },
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
      selectProviderOAuthOrg: (name, loginId, orgId) => {
        selectCalls.push([name, loginId, orgId]);
        attempts += 1;
        if (attempts === 1) {
          return Promise.resolve<SettingsMutationResult>({
            ok: false,
            failure: { message: 'org rejected' },
          });
        }
        return Promise.resolve<SettingsMutationResult>({
          ok: true,
          snapshot: snapshotWithRevision(5),
        });
      },
    },
    onChange: (flow) => flows.push(flow),
    onError: (failure) => errors.push(failure),
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  controller.activate();
  controller.setContext({ name: 'go', type: 'opencode-go', authMethod: 'oauth' });
  controller.start();
  await flush();
  timers.fire();
  await flush();
  await controller.selectOrg('org-1');
  assert.deepEqual(errors[errors.length - 1], { message: 'org rejected' });
  assert.equal(flows[flows.length - 1].phase, 'choosing');
  assert.equal(timers.timers.size, 1);
  await controller.selectOrg('org-1');
  assert.deepEqual(selectCalls, [
    ['go', 'l1', 'org-1'],
    ['go', 'l1', 'org-1'],
  ]);
  assert.equal(flows[flows.length - 1].phase, 'idle');
  assert.equal(errors[errors.length - 1], null);
  assert.equal(timers.timers.size, 0);
  controller.dispose();
  assert.deepEqual(cancelCalls, []);
});

test('oauth flow controller expires during in-flight org selection and discards stale result', async () => {
  let selectResolve!: (outcome: SettingsMutationResult) => void;
  const cancelCalls: Array<[string, string]> = [];
  const flows: OAuthFlow[] = [];
  const timers = timerHarness();
  const controller = new OAuthFlowController({
    actions: {
      startProviderOAuth: () => Promise.resolve<OAuthStartOutcome>({ ok: true, login: oauthLogin }),
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({
          ok: true,
          status: { status: 'choose_org', orgs: [{ id: 'org-1', name: 'Org One' }] },
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
      selectProviderOAuthOrg: () =>
        new Promise<SettingsMutationResult>((resolve) => {
          selectResolve = resolve;
        }),
    },
    onChange: (flow) => flows.push(flow),
    onError: () => undefined,
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  controller.activate();
  controller.setContext({ name: 'go', type: 'opencode-go', authMethod: 'oauth' });
  controller.start();
  await flush();
  timers.fire();
  await flush();
  const selection = controller.selectOrg('org-1');
  assert.equal(flows[flows.length - 1].phase, 'choosing');
  timers.fire();
  assert.equal(flows[flows.length - 1].phase, 'expired');
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  const flowCount = flows.length;
  selectResolve({ ok: true, snapshot: snapshotWithRevision(6) });
  await selection;
  assert.equal(flows.length, flowCount);
  assert.equal(flows[flows.length - 1].phase, 'expired');
  assert.equal(timers.timers.size, 0);
  controller.dispose();
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
});

test('oauth flow controller reschedules choosing expiry after cancel failure', async () => {
  let cancelResolve!: (failure: SettingsMutationFailure | null) => void;
  const cancelCalls: Array<[string, string]> = [];
  const errors: Array<SettingsMutationFailure | null> = [];
  const flows: OAuthFlow[] = [];
  const timers = timerHarness();
  let now = 1000;
  const controller = new OAuthFlowController({
    actions: {
      startProviderOAuth: () => Promise.resolve<OAuthStartOutcome>({ ok: true, login: oauthLogin }),
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({
          ok: true,
          status: { status: 'choose_org', orgs: [{ id: 'org-1', name: 'Org One' }] },
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return new Promise<SettingsMutationFailure | null>((resolve) => {
          cancelResolve = resolve;
        });
      },
      selectProviderOAuthOrg: () =>
        Promise.resolve<SettingsMutationResult>({ ok: false, failure: { message: 'unused' } }),
    },
    onChange: (flow) => flows.push(flow),
    onError: (failure) => errors.push(failure),
    now: () => now,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  controller.activate();
  controller.setContext({ name: 'go', type: 'opencode-go', authMethod: 'oauth' });
  controller.start();
  await flush();
  timers.fire();
  await flush();
  assert.equal(flows[flows.length - 1].phase, 'choosing');
  assert.equal(timers.timers.size, 1);
  const canceling = controller.cancel();
  assert.equal(timers.timers.size, 0);
  cancelResolve({ code: 'in_use', message: 'provider is busy' });
  await canceling;
  assert.deepEqual(errors[errors.length - 1], { code: 'in_use', message: 'provider is busy' });
  assert.equal(flows[flows.length - 1].phase, 'choosing');
  assert.equal(timers.timers.size, 1);
  now = 61000;
  timers.fire();
  assert.equal(flows[flows.length - 1].phase, 'expired');
  assert.equal(cancelCalls.length, 2);
  controller.dispose();
  assert.equal(cancelCalls.length, 2);
});
