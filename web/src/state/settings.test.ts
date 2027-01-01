import test from 'node:test';
import assert from 'node:assert/strict';
import {
  agentDraftFromSettings,
  agentUpdateBody,
  isAgentDraftDirty,
} from './settingsAgent.ts';
import { modelContextUpdate } from './settingsContext.ts';
import {
  apiKeySummary,
  deleteBlockerAction,
  deleteSessionWarning,
  modelDeleteBlocker,
  providerDeleteBlocker,
} from './settingsDelete.ts';
import { runSettingsInvalidation, settingsInvalidation } from './settingsInvalidation.ts';
import {
  emptyModelAliasDraft,
  isModelAliasDraftDirty,
  modelAliasDraftFromAlias,
  modelAliasWriteFromDraft,
} from './settingsModels.ts';
import { oauthAccountSummary, safeOAuthLink } from './settingsOAuth.ts';
import {
  emptyProviderDraft,
  isProviderDraftDirty,
  providerDraftFromProvider,
  providerDraftWrite,
  providerTestBody,
  withProviderAuthMethod,
  withProviderType,
} from './settingsProviders.ts';
import { validateSettingsName, secretWriteForDraft } from './settingsSecrets.ts';
import {
  isNonLoopbackAddr,
  isServerDraftDirty,
  serverDraftFromSettings,
  serverSavedMessage,
  serverUpdateBody,
} from './settingsServer.ts';
import { routeProviderTestFailure } from './settingsTest.ts';
import {
  agent,
  model,
  provider,
  server,
  tools,
} from '../../test/settingsFixtures.ts';
import {
  isToolsDraftDirty,
  toolsDraftFromSettings,
  toolsUpdateBody,
} from './settingsTools.ts';
import type { DraftResult, ProviderDraft } from './settingsDrafts.ts';
import type { SettingsSnapshot } from './settingsTypes.ts';

function expectBody<T>(result: DraftResult<T>): T {
  assert.equal(result.ok, true);
  if (!result.ok) throw new Error('expected ok result');
  return result.body;
}

test('secret writes stay write-only and normalize environment references', () => {
  const key = { edit: 'replace' as const, mode: 'value' as const, value: '', env_var: '' };
  assert.deepEqual(secretWriteForDraft(key, false), { ok: true, value: { action: 'clear' } });
  assert.deepEqual(
    secretWriteForDraft({ ...key, value: '  sk-test  ' }, false),
    { ok: true, value: { action: 'set', value: 'sk-test' } },
  );
  assert.deepEqual(secretWriteForDraft({ ...key, value: '${KEY}' }, false), {
    ok: true,
    value: { action: 'set', value: '${KEY}' },
  });
  for (const badRef of ['$KEY', '${}', '${BAD-NAME}', '${NAME}suffix', '${ NAME }']) {
    const result = secretWriteForDraft({ ...key, value: badRef }, false);
    assert.equal(result.ok, false, badRef);
    assert.match(result.error ?? '', /environment reference must be \$\{NAME\}/, badRef);
  }
  for (const control of ['key\nbreak', 'key\x7fbreak', 'key\u0000break']) {
    const result = secretWriteForDraft({ ...key, value: control }, false);
    assert.equal(result.ok, false);
    assert.match(result.error ?? '', /control characters/);
  }
  assert.deepEqual(
    secretWriteForDraft({ ...key, mode: 'env', env_var: ' OPENAI_KEY ' }, false),
    { ok: true, value: { action: 'set', value: '${OPENAI_KEY}' } },
  );
  assert.equal(secretWriteForDraft({ ...key, mode: 'env', env_var: '1BAD' }, false).ok, false);
  assert.deepEqual(
    secretWriteForDraft({ ...key, edit: 'keep' }, true),
    { ok: true, value: { action: 'keep' } },
  );
  assert.deepEqual(
    secretWriteForDraft({ ...key, edit: 'clear' }, true),
    { ok: true, value: { action: 'clear' } },
  );
  assert.equal(secretWriteForDraft({ ...key, value: '' }, true).ok, false);
});

test('provider validation builds create and update writes and rejects invalid input', () => {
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

  const createDraft: ProviderDraft = {
    ...emptyProviderDraft(),
    name: '  two  ',
    base_url: '  https://example.com/v1  ',
  };
  const created = expectBody(providerDraftWrite(createDraft, null));
  assert.equal(created.kind, 'create');
  if (created.kind === 'create') {
    assert.deepEqual(created.body, {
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

  const goDraft: ProviderDraft = { ...createDraft, name: 'go', type: 'opencode-go', base_url: '' };
  assert.equal(providerDraftWrite(goDraft, null).ok, true);
  assert.equal(providerDraftWrite({ ...goDraft, base_url: 'https://x.test/openai/v1' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, base_url: '' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, base_url: 'https://u:p@x.test/v1' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, base_url: 'https://x.test/v1?q=1' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, base_url: 'https://x.test/v1?' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, base_url: 'https://x.test/v1#' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, base_url: 'https://@x.test/v1' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, name: 'bad/name' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, header_timeout_sec: '-1' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, chunk_idle_timeout_sec: '1.5' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, header_timeout_sec: '9223372036' }, null).ok, true);
  assert.equal(providerDraftWrite({ ...createDraft, header_timeout_sec: '9223372037' }, null).ok, false);
  assert.equal(providerDraftWrite({ ...createDraft, chunk_idle_timeout_sec: '9223372036' }, null).ok, true);
  assert.equal(providerDraftWrite({ ...createDraft, chunk_idle_timeout_sec: '9223372037' }, null).ok, false);
  assert.equal(validateSettingsName('name_1.a-b'), null);
  const nameRule =
    'Name must be 1-64 letters, digits, ".", "_" or "-", starting with a letter or digit.';
  assert.equal(validateSettingsName('..'), nameRule);
  assert.equal(validateSettingsName('.'), nameRule);

  const updated = expectBody(providerDraftWrite({ ...draft, base_url: 'https://example.com/v2' }, 'one'));
  assert.equal(updated.kind, 'update');
  if (updated.kind === 'update') {
    assert.equal(updated.name, 'one');
    assert.equal('name' in updated.body, false);
    assert.deepEqual(updated.body.api_key, { action: 'keep' });
  }
  const replaceKey = providerDraftWrite(
    { ...draft, api_key: { ...draft.api_key, edit: 'replace' } },
    'one',
  );
  assert.equal(replaceKey.ok, false);
  const testBody = expectBody(
    providerTestBody({ ...emptyProviderDraft(), name: '', base_url: 'https://x.test/v1' }, false),
  );
  assert.equal('name' in testBody, false);
  const editTestBody = expectBody(providerTestBody(draft, true));
  assert.equal(editTestBody.name, 'one');
  assert.deepEqual(editTestBody.api_key, { action: 'keep' });
});

test('provider auth methods enforce oauth endpoints and hidden api key draft rules', () => {
  const savedOAuth = provider({
    name: 'go',
    type: 'opencode-go',
    auth_method: 'oauth',
    base_url: 'https://opencode.ai/inference/go',
    oauth: { signed_in: false },
  });
  const oauthDraft = providerDraftFromProvider(savedOAuth);
  assert.equal(isProviderDraftDirty(oauthDraft, savedOAuth), false);
  const switched = withProviderAuthMethod(oauthDraft, 'api_key');
  assert.deepEqual(switched.api_key, {
    edit: 'replace',
    mode: 'value',
    value: '',
    env_var: '',
  });
  assert.equal(isProviderDraftDirty(switched, savedOAuth), true);
  const backToOAuth = withProviderAuthMethod(switched, 'oauth');
  assert.equal(isProviderDraftDirty(backToOAuth, savedOAuth), false);
  const hiddenKey = { edit: 'replace' as const, mode: 'env' as const, value: '', env_var: 'KEY' };
  const hiddenEdit = { ...oauthDraft, api_key: hiddenKey };
  assert.equal(isProviderDraftDirty(hiddenEdit, savedOAuth), false);
  const update = expectBody(providerDraftWrite(hiddenEdit, 'go'));
  assert.equal(update.kind, 'update');
  if (update.kind === 'update') {
    assert.equal(update.body.auth_method, 'oauth');
    assert.equal(update.body.api_key, null);
  }
  const created = expectBody(
    providerDraftWrite(
      {
        ...emptyProviderDraft(),
        name: 'go',
        type: 'opencode-go',
        auth_method: 'oauth',
        base_url: '',
        api_key: hiddenKey,
      },
      null,
    ),
  );
  assert.equal(created.kind, 'create');
  if (created.kind === 'create') assert.equal(created.body.api_key, null);
  const wrongUrl = providerDraftWrite(
    { ...emptyProviderDraft(), name: 'go', type: 'opencode-go', auth_method: 'oauth', base_url: 'https://x.test/v1' },
    null,
  );
  assert.equal(wrongUrl.ok, false);
  if (!wrongUrl.ok) {
    assert.equal(
      wrongUrl.errors.base_url,
      'OpenCode account sign-in requires https://opencode.ai/inference/go.',
    );
  }
  const openAiOauth = providerDraftWrite(
    { ...emptyProviderDraft(), name: 'bad', type: 'openai', auth_method: 'oauth', base_url: 'https://x.test/v1' },
    null,
  );
  assert.equal(openAiOauth.ok, false);
  if (!openAiOauth.ok) assert.match(openAiOauth.errors.auth_method ?? '', /API key/);
  const apiKeyGo = provider({
    name: 'go',
    type: 'opencode-go',
    auth_method: 'api_key',
    base_url: 'https://example.com/v1',
  });
  const apiKeyDraft = providerDraftFromProvider(apiKeyGo);
  const editedKey = { edit: 'replace' as const, mode: 'env' as const, value: '', env_var: 'OPENAI_KEY' };
  const preserved = withProviderType({ ...apiKeyDraft, api_key: editedKey }, 'openai');
  assert.equal(preserved.type, 'openai');
  assert.equal(preserved.auth_method, 'api_key');
  assert.deepEqual(preserved.api_key, editedKey);
  const toGo = withProviderType(emptyProviderDraft(), 'opencode-go');
  assert.equal(toGo.type, 'opencode-go');
  assert.equal(toGo.auth_method, 'api_key');
  const oauthToOpenAi = withProviderType(oauthDraft, 'openai');
  assert.equal(oauthToOpenAi.type, 'openai');
  assert.equal(oauthToOpenAi.auth_method, 'api_key');
  assert.deepEqual(oauthToOpenAi.api_key, {
    edit: 'replace',
    mode: 'value',
    value: '',
    env_var: '',
  });
  const legacyGo = provider({
    name: ' legacy go ',
    type: 'opencode-go',
    auth_method: 'oauth',
    base_url: 'https://opencode.ai/inference/go',
    oauth: { signed_in: true },
  });
  const legacyDraft = providerDraftFromProvider(legacyGo);
  assert.equal(isProviderDraftDirty(legacyDraft, legacyGo), false);
  assert.equal(providerDraftWrite(legacyDraft, ' legacy go ').ok, false);
  assert.equal(providerTestBody(legacyDraft, true).ok, false);
});

test('model alias validation builds writes, rejects duplicates, and tracks dirtiness', () => {
  const existing = model();
  const draft = modelAliasDraftFromAlias(existing);
  assert.equal(isModelAliasDraftDirty(draft, existing), false);
  assert.equal(isModelAliasDraftDirty({ ...draft, model: 'other' }, existing), true);
  const fresh = emptyModelAliasDraft('one');
  assert.equal(isModelAliasDraftDirty(fresh, null, 'one'), false);
  assert.equal(isModelAliasDraftDirty({ ...fresh, provider: 'two' }, null, 'one'), true);

  const created = expectBody(
    modelAliasWriteFromDraft(
      { ...emptyModelAliasDraft('one'), alias: ' fast ', model: ' gpt-4o ', name: ' Fast ' },
      null,
      [],
    ),
  );
  assert.equal(created.kind, 'create');
  if (created.kind === 'create') {
    assert.deepEqual(created.body, {
      alias: 'fast',
      provider: 'one',
      model: 'gpt-4o',
      name: 'Fast',
      context_window: 0,
    });
  }
  assert.equal(
    modelAliasWriteFromDraft(
      { ...emptyModelAliasDraft('one'), alias: 'fast', model: 'm', context_window: '4096' },
      null,
      [],
    ).ok,
    true,
  );
  const zeroContext = expectBody(
    modelAliasWriteFromDraft(
      { ...emptyModelAliasDraft('one'), alias: 'fast', model: 'm', context_window: '0' },
      null,
      [],
    ),
  );
  assert.equal(zeroContext.kind, 'create');
  if (zeroContext.kind === 'create') assert.equal(zeroContext.body.context_window, 0);
  assert.equal(
    modelAliasWriteFromDraft(
      { ...emptyModelAliasDraft('one'), alias: 'fast', model: 'm', context_window: '-1' },
      null,
      [],
    ).ok,
    false,
  );
  const badAlias = modelAliasWriteFromDraft(
    { ...emptyModelAliasDraft('one'), alias: 'bad alias', model: 'm' },
    null,
    [],
  );
  assert.equal(badAlias.ok, false);
  if (!badAlias.ok) assert.match(badAlias.errors.alias, /^Alias must be/);
  for (const directKey of ['p/dynamic', 'p/org/model', 'ghost/model']) {
    const direct = expectBody(
      modelAliasWriteFromDraft(
        { ...emptyModelAliasDraft('one'), alias: ` ${directKey} `, model: 'm' },
        null,
        [],
      ),
    );
    assert.equal(direct.kind, 'create');
    if (direct.kind === 'create') assert.equal(direct.body.alias, directKey);
  }
  for (const invalidKey of ['p/', '/model', 'p/ dynamic', 'p /dynamic', 'bad name/model']) {
    const invalid = modelAliasWriteFromDraft(
      { ...emptyModelAliasDraft('one'), alias: invalidKey, model: 'm' },
      null,
      [],
    );
    assert.equal(invalid.ok, false, invalidKey);
    if (!invalid.ok) assert.match(invalid.errors.alias ?? '', /^Alias must be /, invalidKey);
  }
  assert.equal(
    modelAliasWriteFromDraft({ ...emptyModelAliasDraft('one'), alias: 'fast', model: '' }, null, []).ok,
    false,
  );
  assert.equal(
    modelAliasWriteFromDraft({ ...emptyModelAliasDraft(''), alias: 'fast', model: 'm' }, null, []).ok,
    false,
  );
  const duplicate = modelAliasWriteFromDraft(
    { ...emptyModelAliasDraft('one'), alias: 'fast', model: 'm' },
    null,
    [model({ alias: 'fast' })],
  );
  assert.equal(duplicate.ok, false);
  if (!duplicate.ok) assert.match(duplicate.errors.alias ?? '', /already exists/);
  const updated = expectBody(modelAliasWriteFromDraft(draft, 'fast', [existing]));
  assert.equal(updated.kind, 'update');
  if (updated.kind === 'update') {
    assert.equal(updated.alias, 'fast');
    assert.equal('alias' in updated.body, false);
  }
  const legacyTarget = model({ alias: 'fast', provider: ' legacy ', model: 'm' });
  assert.equal(
    modelAliasWriteFromDraft(modelAliasDraftFromAlias(legacyTarget), 'fast', [legacyTarget]).ok,
    false,
  );
});

test('agent validation handles custom model refs and numeric field errors', () => {
  const base = agent();
  const draft = agentDraftFromSettings(base);
  assert.equal(isAgentDraftDirty(draft, base), false);
  const fixedWithLeftover = { ...draft, default_model: { select: 'gpt-4o', custom: 'ignored/model' } };
  const body = expectBody(agentUpdateBody(fixedWithLeftover));
  assert.equal(body.default_model, 'gpt-4o');
  const custom = expectBody(
    agentUpdateBody({
      ...draft,
      default_model: { select: '__custom__', custom: ' provider/model ' },
      compaction: { ...draft.compaction, model: { select: '__custom__', custom: 'p/m' } },
    }),
  );
  assert.equal(custom.default_model, 'provider/model');
  assert.equal(custom.compaction.model, 'p/m');
  assert.equal(
    agentUpdateBody({ ...draft, default_model: { select: '__custom__', custom: '' } }).ok,
    false,
  );
  assert.equal(
    agentUpdateBody({ ...draft, compaction: { ...draft.compaction, reserve_tokens: '0' } }).ok,
    false,
  );
  assert.equal(
    agentUpdateBody({ ...draft, compaction: { ...draft.compaction, keep_recent_tokens: '1.5' } })
      .ok,
    false,
  );
  assert.equal(agentUpdateBody({ ...draft, max_steps: '-1' }).ok, false);
  const maxDepth = expectBody(agentUpdateBody({ ...draft, subagents: { max_depth: ' 3 ' } }));
  assert.equal(maxDepth.subagents.max_depth, 3);
  for (const invalid of ['0', '-1', '', '1.5']) {
    const result = agentUpdateBody({ ...draft, subagents: { ...draft.subagents, max_depth: invalid } });
    assert.equal(result.ok, false, `max_depth ${JSON.stringify(invalid)} must be rejected`);
    if (!result.ok) {
      assert.equal(
        result.errors['agent.subagents.max_depth'],
        'Enter a whole number, 1 or greater.',
      );
    }
  }
  const bothInvalid = agentUpdateBody({
    ...draft,
    subagents: { ...draft.subagents, max_depth: '0' },
    compaction: { ...draft.compaction, reserve_tokens: '0' },
  });
  assert.equal(bothInvalid.ok, false);
  if (!bothInvalid.ok) {
    assert.equal(bothInvalid.errors['agent.subagents.max_depth'] !== undefined, true);
    assert.equal(bothInvalid.errors['agent.compaction.reserve_tokens'] !== undefined, true);
  }
  assert.equal(isAgentDraftDirty({ ...draft, subagents: { max_depth: '2' } }, base), true);
  assert.equal(
    isAgentDraftDirty({ ...draft, default_model: { select: draft.default_model.select, custom: 'leftover' } }, base),
    false,
  );
});

test('tools validation enforces positive values and maximum >= default', () => {
  const base = tools();
  const draft = toolsDraftFromSettings(base);
  assert.equal(isToolsDraftDirty(draft, base), false);
  assert.equal(isToolsDraftDirty({ ...draft, default_timeout_sec: '90' }, base), true);
  assert.equal(toolsUpdateBody(draft).ok, true);
  const lessThanDefault = toolsUpdateBody({
    ...draft,
    default_timeout_sec: '600',
    max_timeout_sec: '120',
  });
  assert.equal(lessThanDefault.ok, false);
  if (!lessThanDefault.ok) {
    assert.equal(
      lessThanDefault.errors['tools.shell.default_timeout_sec'],
      'Default timeout must be less than or equal to the maximum timeout.',
    );
    assert.equal(lessThanDefault.errors['tools.shell.max_timeout_sec'], undefined);
  }
  assert.equal(toolsUpdateBody({ ...draft, default_timeout_sec: '0' }).ok, false);
  assert.equal(toolsUpdateBody({ ...draft, max_timeout_sec: '-2' }).ok, false);
  assert.equal(toolsUpdateBody({ ...draft, spill_retention_days: '1.5' }).ok, false);
  assert.equal(
    toolsUpdateBody({
      ...draft,
      default_timeout_sec: '9223372036',
      max_timeout_sec: '9223372036',
    }).ok,
    true,
  );
  assert.equal(
    toolsUpdateBody({
      ...draft,
      default_timeout_sec: '9223372037',
      max_timeout_sec: '9223372037',
    }).ok,
    false,
  );
  assert.equal(
    toolsUpdateBody({ ...draft, default_timeout_sec: '120', max_timeout_sec: '9223372037' }).ok,
    false,
  );
  assert.equal(toolsUpdateBody({ ...draft, spill_retention_days: '106751' }).ok, true);
  assert.equal(toolsUpdateBody({ ...draft, spill_retention_days: '106752' }).ok, false);
});

test('server validation accepts host:port forms and rejects malformed addresses', () => {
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
    assert.equal(serverUpdateBody(valid).ok, true, valid);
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
    '127.0.0.1:+80',
    'user@host:80',
    '-bad:80',
    'bad-:80',
    `${'a'.repeat(64)}:80`,
  ]) {
    const result = serverUpdateBody(invalid);
    assert.equal(result.ok, false, invalid);
    if (!result.ok) {
      assert.equal(
        result.errors.addr,
        'Addr must be host:port with port 1-65535; use [::1]:8080 for IPv6.',
      );
    }
  }
  const current = server();
  assert.equal(serverDraftFromSettings(current), '127.0.0.1:8080');
  assert.equal(isServerDraftDirty(' 127.0.0.1:8080 ', current), false);
  assert.equal(isServerDraftDirty('127.0.0.1:08080', current), false);
  assert.equal(isServerDraftDirty('0.0.0.0:8080', current), true);
  assert.equal(isServerDraftDirty('not-an-addr', current), true);
  assert.deepEqual(serverUpdateBody(' 127.0.0.1:9000 '), {
    ok: true,
    body: { addr: '127.0.0.1:9000' },
  });
  assert.deepEqual(serverUpdateBody('127.0.0.1:08080'), {
    ok: true,
    body: { addr: '127.0.0.1:8080' },
  });
  assert.deepEqual(serverUpdateBody('[localhost]:08080'), {
    ok: true,
    body: { addr: 'localhost:8080' },
  });
  assert.deepEqual(serverUpdateBody('[::1]:08080'), {
    ok: true,
    body: { addr: '[::1]:8080' },
  });
});

test('loopback detection covers 127/8 and warns for private non-loopback addresses', () => {
  assert.equal(isNonLoopbackAddr(':8080'), true);
  assert.equal(isNonLoopbackAddr('0.0.0.0:8080'), true);
  assert.equal(isNonLoopbackAddr('[::]:8080'), true);
  assert.equal(isNonLoopbackAddr('example.com:80'), true);
  assert.equal(isNonLoopbackAddr('192.168.1.2:8080'), true);
  assert.equal(isNonLoopbackAddr('[::1]:8080'), false);
  assert.equal(isNonLoopbackAddr('127.0.0.1:8080'), false);
  assert.equal(isNonLoopbackAddr('127.8.9.10:8080'), false);
  assert.equal(isNonLoopbackAddr('localhost:8080'), false);
});

test('server saved message reports restart warnings and no-restart saves', () => {
  assert.equal(serverSavedMessage(server()), 'Saved.');
  assert.equal(
    serverSavedMessage(
      server({ addr: '0.0.0.0:9000', active_addr: '127.0.0.1:8080', restart_required: true }),
    ),
    'Saved. Restart goru to listen on 0.0.0.0:9000. This server is still listening on 127.0.0.1:8080.',
  );
});

test('delete blockers, action mapping, session warnings, and key summaries stay coherent', () => {
  assert.equal(modelDeleteBlocker(model()), null);
  assert.deepEqual(modelDeleteBlocker(model({ alias: 'fast', referenced_by: ['agent.default_model'] })), {
    title: 'Can\'t delete model alias "fast"',
    message: 'Used by agent.default_model. Change it in Agent settings first.',
    actions: ['agent'],
  });
  assert.deepEqual(providerDeleteBlocker(provider({ name: 'only' }), [provider({ name: 'only' })]), {
    title: 'Can\'t delete provider "only"',
    message: 'At least one provider is required.',
    actions: [],
  });
  const blocked = providerDeleteBlocker(
    provider({
      name: 'p',
      model_aliases: ['a', 'b'],
      referenced_by: ['agent.default_model', 'models.a', 'models.b'],
    }),
    [provider({ name: 'p' }), provider({ name: 'q' })],
  );
  assert.equal(blocked?.actions.join(','), 'models,agent');
  assert.match(blocked?.message ?? '', /Used by model aliases: a, b\. Delete those aliases first\./);
  assert.match(blocked?.message ?? '', /Used by agent\.default_model\. Change it in Agent settings first\./);
  assert.equal(
    providerDeleteBlocker(provider({ name: 'p' }), [provider({ name: 'p' }), provider({ name: 'q' })]),
    null,
  );
  assert.deepEqual(deleteBlockerAction('models'), { label: 'Open Models', section: 'models' });
  assert.deepEqual(deleteBlockerAction('agent'), { label: 'Open Agent settings', section: 'agent' });
  assert.equal(deleteSessionWarning(0, 'model'), null);
  assert.equal(
    deleteSessionWarning(2, 'model'),
    '2 saved sessions still use this model. Their next message will fail until you choose another model in those sessions.',
  );
  assert.equal(
    deleteSessionWarning(1, 'model'),
    '1 saved session still uses this model. Its next message will fail until you choose another model in that session.',
  );
  assert.equal(
    deleteSessionWarning(1, 'provider'),
    '1 saved session still uses this provider. Its next message will fail until you choose another provider in that session.',
  );
  assert.deepEqual(apiKeySummary({ configured: false }), { text: 'Key: not set', warning: null });
  assert.deepEqual(apiKeySummary({ configured: true, source: 'inline' }), {
    text: 'Key: stored in config',
    warning: null,
  });
  assert.deepEqual(apiKeySummary({ configured: true, source: 'env', env_var: 'KEY', env_present: false }), {
    text: 'Key: ${KEY}',
    warning: 'Environment variable is not set',
  });
});

test('model context updates resolve snapshot entries or use the fallback', () => {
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

test('oauth link safety, account summaries, and test error routing hold contracts', () => {
  const base = { verification_uri_complete: '', verification_uri: 'https://verify.test/code' };
  assert.equal(safeOAuthLink(base), 'https://verify.test/code');
  assert.equal(
    safeOAuthLink({ ...base, verification_uri_complete: 'http://localhost:3000/device' }),
    'http://localhost:3000/device',
  );
  assert.equal(safeOAuthLink({ ...base, verification_uri_complete: 'javascript:alert(1)' }), null);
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
});

test('settings invalidation dispatches config and quota refreshes with the expected arguments', () => {
  const calls = (kind: Parameters<typeof settingsInvalidation>[0]) => {
    const configCalls: Array<{ refreshModels?: boolean } | undefined> = [];
    const quotaCalls: Array<boolean | undefined> = [];
    runSettingsInvalidation(settingsInvalidation(kind), {
      refreshConfig: (options) => {
        configCalls.push(options);
      },
      refreshQuotas: (force) => {
        quotaCalls.push(force);
      },
    });
    return { configCalls, quotaCalls };
  };
  assert.deepEqual(calls('provider'), {
    configCalls: [{ refreshModels: true }],
    quotaCalls: [true],
  });
  assert.deepEqual(calls('model'), {
    configCalls: [{ refreshModels: true }],
    quotaCalls: [],
  });
  assert.deepEqual(calls('agent'), {
    configCalls: [{ refreshModels: false }],
    quotaCalls: [],
  });
  assert.deepEqual(calls('tools'), { configCalls: [], quotaCalls: [] });
  assert.deepEqual(calls('server'), { configCalls: [], quotaCalls: [] });
});
