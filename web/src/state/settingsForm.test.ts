import test from 'node:test';
import assert from 'node:assert/strict';
import { agentDraftFromSettings, agentUpdateBody } from './settingsAgent.ts';
import {
  canSubmitSettingsForm,
  emptyFormFeedback,
  fieldError,
  formStatus,
  serverErrorUpdate,
  submitSettingsForm,
  validationFeedback,
} from './settingsForm.ts';
import { toolsDraftFromSettings, toolsUpdateBody } from './settingsTools.ts';
import { agent, tools } from '../../test/settingsFixtures.ts';
import type { SettingsMutationResult } from './settingsTypes.ts';

test('form status and field errors share one precedence and mapping contract', () => {
  const failure = { message: 'key rejected', code: 'validation_failed' as const, field: 'api_key' };
  assert.equal(formStatus(emptyFormFeedback(), false, false), 'idle');
  assert.equal(formStatus(emptyFormFeedback(), true, false), 'dirty');
  assert.equal(formStatus(emptyFormFeedback(), false, true), 'saving');
  assert.equal(formStatus(emptyFormFeedback(), true, true), 'saving');
  const failed = { fieldErrors: {}, serverError: failure, saved: false };
  const saved = { fieldErrors: {}, serverError: null, saved: true };
  assert.equal(formStatus(failed, false, false), 'error');
  assert.equal(formStatus(failed, true, false), 'error');
  assert.equal(formStatus(saved, false, false), 'saved');
  assert.equal(formStatus(saved, true, false), 'dirty');
  assert.equal(fieldError(failed, 'api_key'), 'key rejected');
  assert.equal(fieldError(failed, 'name'), undefined);
  const both = {
    fieldErrors: { name: 'Field name error' },
    serverError: { message: 'Server name error', field: 'name' },
    saved: false,
  };
  assert.equal(fieldError(both, 'name'), 'Field name error');
  const validation = validationFeedback({ name: 'Name is required.', api_key: 'bad key' });
  assert.equal(fieldError(validation, 'name'), 'Name is required.');
  assert.equal(fieldError(validation, 'api_key'), 'bad key');
  const generalFailure = {
    fieldErrors: {},
    serverError: { message: 'network down' },
    saved: false,
  };
  assert.equal(fieldError(generalFailure, 'name'), undefined);
});

test('server error updates preserve feedback changed while an operation is in flight', () => {
  const oauthUpdate = serverErrorUpdate({
    message: 'oauth failed',
    code: 'auth_failed',
    field: 'oauth',
  });
  const newer = validationFeedback({ name: 'Name is required.' });
  assert.deepEqual(oauthUpdate(newer), {
    fieldErrors: { name: 'Name is required.' },
    serverError: { message: 'oauth failed', code: 'auth_failed', field: 'oauth' },
    saved: false,
  });
  assert.deepEqual(
    serverErrorUpdate(null)({ fieldErrors: {}, serverError: null, saved: true }),
    {
      fieldErrors: {},
      serverError: null,
      saved: true,
    },
  );
});

test('form submit guards pending, stale, and read-only states before validation', async () => {
  let validated = 0;
  let submitted = 0;
  const base = {
    draft: 'draft',
    validate: () => {
      validated += 1;
      return { ok: true as const, body: 'body' };
    },
    submit: async (): Promise<SettingsMutationResult> => {
      submitted += 1;
      return { ok: true };
    },
  };
  assert.equal(canSubmitSettingsForm({ pending: false, stale: false, canMutate: true }), true);
  assert.equal(canSubmitSettingsForm({ pending: true, stale: false, canMutate: true }), false);
  assert.equal(canSubmitSettingsForm({ pending: false, stale: true, canMutate: true }), false);
  assert.equal(canSubmitSettingsForm({ pending: false, stale: false, canMutate: false }), false);
  for (const guard of [
    { pending: true, stale: false, canMutate: true },
    { pending: false, stale: true, canMutate: true },
    { pending: false, stale: false, canMutate: false },
  ]) {
    const outcome = await submitSettingsForm({ ...base, guard });
    assert.deepEqual(outcome, { kind: 'blocked' });
  }
  assert.equal(validated, 0);
  assert.equal(submitted, 0);
});

test('form submit maps validation errors, server failures, and successful saves', async () => {
  let submitted = 0;
  const guard = { pending: false, stale: false, canMutate: true };
  const invalid = await submitSettingsForm({
    draft: 'draft',
    guard,
    validate: () => ({ ok: false, errors: { name: 'Name is required.' } }),
    submit: async () => {
      submitted += 1;
      return { ok: true };
    },
  });
  assert.equal(invalid.kind, 'invalid');
  if (invalid.kind === 'invalid') {
    assert.deepEqual(invalid.errors, { name: 'Name is required.' });
    assert.deepEqual(invalid.feedback.fieldErrors, { name: 'Name is required.' });
    assert.equal(invalid.feedback.serverError, null);
  }
  assert.equal(submitted, 0);

  const failure = {
    message: 'provider is in use',
    code: 'in_use' as const,
    field: 'name',
    usedBy: ['agent.default_model'],
  };
  const failed = await submitSettingsForm({
    draft: 'draft',
    guard,
    validate: () => ({ ok: true, body: 'body' }),
    submit: async () => ({ ok: false, failure }),
  });
  assert.equal(failed.kind, 'failed');
  if (failed.kind === 'failed') {
    assert.deepEqual(failed.failure, failure);
    assert.deepEqual(failed.feedback, { fieldErrors: {}, serverError: failure, saved: false });
    assert.equal(fieldError(failed.feedback, 'name'), 'provider is in use');
  }

  const saved = await submitSettingsForm({
    draft: 'draft',
    guard,
    validate: () => ({ ok: true, body: 'body' }),
    submit: async () => ({ ok: true }),
  });
  assert.equal(saved.kind, 'saved');
  if (saved.kind === 'saved') {
    assert.deepEqual(saved.feedback, { fieldErrors: {}, serverError: null, saved: true });
  }
});

test('agent and tools forms submit normalized bodies', async () => {
  const agentDraft = { ...agentDraftFromSettings(agent()), max_steps: ' 24 ' };
  let savedAgent: unknown = null;
  const agentOutcome = await submitSettingsForm({
    draft: agentDraft,
    guard: { pending: false, stale: false, canMutate: true },
    validate: agentUpdateBody,
    submit: async (body) => {
      savedAgent = body;
      return { ok: true };
    },
  });
  assert.equal(agentOutcome.kind, 'saved');
  assert.equal((savedAgent as { max_steps: number }).max_steps, 24);

  const toolDraft = { ...toolsDraftFromSettings(tools()), spill_retention_days: ' 14 ' };
  let savedTools: unknown = null;
  const toolsOutcome = await submitSettingsForm({
    draft: toolDraft,
    guard: { pending: false, stale: false, canMutate: true },
    validate: toolsUpdateBody,
    submit: async (body) => {
      savedTools = body;
      return { ok: true };
    },
  });
  assert.equal(toolsOutcome.kind, 'saved');
  assert.equal((savedTools as { shell: { spill_retention_days: number } }).shell.spill_retention_days, 14);
});
