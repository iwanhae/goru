import test from 'node:test';
import assert from 'node:assert/strict';
import { agentDraftFromSettings, agentUpdateBody } from './settingsAgent.ts';
import {
  canSubmitSettingsForm,
  emptyFormFeedback,
  fieldError,
  formStatus,
  savedFeedback,
  serverFailureFeedback,
  submitSettingsForm,
  validationFeedback,
} from './settingsForm.ts';
import { toolsDraftFromSettings, toolsUpdateBody } from './settingsTools.ts';
import type {
  AgentSettings,
  SettingsMutationResult,
  ToolsSettings,
} from './settingsTypes.ts';

function agent(): AgentSettings {
  return {
    default_model: '',
    max_steps: 12,
    system_prompt: '',
    append_system_prompt: '',
    compaction: { enabled: true, reserve_tokens: 16384, keep_recent_tokens: 20000, model: '' },
    subagents: { max_depth: 1 },
  };
}

function tools(): ToolsSettings {
  return { shell: { default_timeout_sec: 120, max_timeout_sec: 600, spill_retention_days: 7 } };
}

test('form status and field errors share one precedence and mapping contract', () => {
  const failure = { message: 'key rejected', code: 'validation_failed' as const, field: 'api_key' };
  assert.equal(formStatus(emptyFormFeedback(), false, false), 'idle');
  assert.equal(formStatus(emptyFormFeedback(), true, false), 'dirty');
  assert.equal(formStatus(emptyFormFeedback(), false, true), 'saving');
  assert.equal(formStatus(emptyFormFeedback(), true, true), 'saving');
  const failed = serverFailureFeedback(failure);
  assert.equal(formStatus(failed, false, false), 'error');
  assert.equal(formStatus(failed, true, false), 'error');
  assert.equal(formStatus(savedFeedback(), false, false), 'saved');
  assert.equal(formStatus(savedFeedback(), true, false), 'dirty');
  assert.equal(fieldError(failed, 'api_key'), 'key rejected');
  assert.equal(fieldError(failed, 'name'), undefined);
  const validation = validationFeedback({ name: 'Name is required.', api_key: 'bad key' });
  assert.equal(fieldError(validation, 'name'), 'Name is required.');
  assert.equal(fieldError(validation, 'api_key'), 'bad key');
  const generalFailure = serverFailureFeedback({ message: 'network down' });
  assert.equal(fieldError(generalFailure, 'name'), undefined);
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

test('agent and tools forms validate and submit normalized bodies', async () => {
  const draft = { ...agentDraftFromSettings(agent()), max_steps: ' 24 ' };
  let savedAgent: unknown = null;
  const agentOutcome = await submitSettingsForm({
    draft,
    guard: { pending: false, stale: false, canMutate: true },
    validate: agentUpdateBody,
    submit: async (body) => {
      savedAgent = body;
      return { ok: true };
    },
  });
  assert.equal(agentOutcome.kind, 'saved');
  assert.equal((savedAgent as { max_steps: number }).max_steps, 24);

  const toolDraft = toolsDraftFromSettings(tools());
  let toolSubmitted = 0;
  const invalidTools = await submitSettingsForm({
    draft: { ...toolDraft, default_timeout_sec: '900' },
    guard: { pending: false, stale: false, canMutate: true },
    validate: toolsUpdateBody,
    submit: async () => {
      toolSubmitted += 1;
      return { ok: true };
    },
  });
  assert.equal(invalidTools.kind, 'invalid');
  assert.equal(toolSubmitted, 0);
  let savedTools: unknown = null;
  const toolsOutcome = await submitSettingsForm({
    draft: { ...toolDraft, spill_retention_days: ' 14 ' },
    guard: { pending: false, stale: false, canMutate: true },
    validate: toolsUpdateBody,
    submit: async (body) => {
      savedTools = body;
      return { ok: true };
    },
  });
  assert.equal(toolsOutcome.kind, 'saved');
  assert.deepEqual((savedTools as { shell: { spill_retention_days: number } }).shell.spill_retention_days, 14);
});
