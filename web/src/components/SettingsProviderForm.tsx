import { useEffect, useRef, useState, type FormEvent } from 'react';
import { ArrowLeft, RefreshCw } from 'lucide-react';
import {
  emptyProviderDraft,
  isProviderDraftDirty,
  providerCreateBody,
  providerDraftFromProvider,
  providerTestBody,
  providerUpdateBody,
} from '../state/settings';
import type { FieldErrors, ProviderDraft, SettingsActions } from '../state/settingsDrafts';
import type {
  DiscoveredModel,
  ProviderSettings,
  ProviderType,
  SettingsMutationFailure,
  SettingsMutationResult,
  SettingsSnapshot,
} from '../state/types';
import { ApiKeyField } from './ApiKeyField';
import { ConfirmDialog } from './ConfirmDialog';
import {
  Field,
  Notice,
  NumberInput,
  Select,
  TextInput,
  Toggle,
} from './SettingsForm';
import { FormFooter, focusFirstInvalidField, type FormStatus } from './SettingsFooter';
import { useDirtyReporter } from './useDirtyReporter';

interface SettingsProviderFormProps {
  provider: ProviderSettings | null;
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  onSaved: (info: { name: string; autoDiscover: boolean }) => void;
  onCancel: () => void;
  onDirtyChange: (dirty: boolean) => void;
}

type TestState =
  | { status: 'idle' }
  | { status: 'loading' }
  | { status: 'success'; models: DiscoveredModel[] }
  | { status: 'empty' }
  | { status: 'failure'; error: string };

function baseUrlHelp(type: ProviderType): string {
  if (type === 'opencode-go') {
    return 'Optional. Leave empty to use https://opencode.ai/inference/go. Do not use the /openai/v1 chat base.';
  }
  return 'Chat base URL, for example http://localhost:11434/v1.';
}

export function SettingsProviderForm({
  provider,
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  onSaved,
  onCancel,
  onDirtyChange,
}: SettingsProviderFormProps) {
  const isEdit = Boolean(provider);
  const backRef = useRef<HTMLButtonElement | null>(null);
  useEffect(() => {
    backRef.current?.focus();
  }, []);
  const [draft, setDraft] = useState<ProviderDraft>(() =>
    provider ? providerDraftFromProvider(provider) : emptyProviderDraft(),
  );
  const [fieldErrors, setFieldErrors] = useState<FieldErrors>({});
  const [serverError, setServerError] = useState<SettingsMutationFailure | null>(null);
  const [testState, setTestState] = useState<TestState>({ status: 'idle' });
  const [leaveConfirm, setLeaveConfirm] = useState(false);
  const testSeqRef = useRef(0);
  const dirty = isProviderDraftDirty(draft, provider);
  useDirtyReporter(dirty, onDirtyChange);

  const errorFor = (field: string) =>
    fieldErrors[field] ?? (serverError?.field === field ? serverError.message : undefined);

  const fieldIds = () => ({
    name: 'provider-form-name',
    type: 'provider-form-type',
    base_url: 'provider-form-base-url',
    header_timeout_sec: 'provider-form-header-timeout',
    chunk_idle_timeout_sec: 'provider-form-chunk-timeout',
    api_key:
      !isEdit || draft.api_key.edit === 'replace'
        ? draft.api_key.mode === 'value'
          ? 'provider-api-key-value'
          : 'provider-api-key-env'
        : 'provider-api-key-action',
  });

  const updateDraft = (next: ProviderDraft) => {
    testSeqRef.current += 1;
    setTestState({ status: 'idle' });
    setDraft(next);
    setFieldErrors({});
    setServerError(null);
  };

  const discardChanges = () => {
    testSeqRef.current += 1;
    setDraft(provider ? providerDraftFromProvider(provider) : emptyProviderDraft());
    setFieldErrors({});
    setServerError(null);
    setTestState({ status: 'idle' });
  };

  const attemptCancel = () => {
    if (pending) return;
    if (dirty) {
      setLeaveConfirm(true);
      return;
    }
    onCancel();
  };

  const runTest = async () => {
    const validation = providerTestBody(draft, isEdit);
    if (!validation.ok) {
      setFieldErrors(validation.errors);
      setServerError(null);
      focusFirstInvalidField(validation.errors, fieldIds());
      return;
    }
    const seq = testSeqRef.current + 1;
    testSeqRef.current = seq;
    setTestState({ status: 'loading' });
    const outcome = await actions.testProvider(validation.body);
    if (seq !== testSeqRef.current) return;
    if (!outcome.ok) {
      if (outcome.failure.field) {
        const errors = { [outcome.failure.field]: outcome.failure.message };
        setFieldErrors(errors);
        setServerError(null);
        setTestState({ status: 'idle' });
        focusFirstInvalidField(errors, fieldIds());
        return;
      }
      setTestState({ status: 'failure', error: outcome.failure.message });
      return;
    }
    const result = outcome.result;
    if (!result.ok) {
      setTestState({ status: 'failure', error: result.error });
    } else if (result.models.length === 0) {
      setTestState({ status: 'empty' });
    } else {
      setTestState({ status: 'success', models: result.models });
    }
  };

  const handleResult = (
    outcome: SettingsMutationResult,
    name: string,
    autoDiscover: boolean,
  ) => {
    if (outcome.ok) {
      onDirtyChange(false);
      onSaved({ name, autoDiscover });
      return;
    }
    setServerError(outcome.failure);
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending || stale || !canMutate) return;
    setFieldErrors({});
    setServerError(null);
    if (provider) {
      const result = providerUpdateBody(draft, snapshot.revision);
      if (!result.ok) {
        setFieldErrors(result.errors);
        focusFirstInvalidField(result.errors, fieldIds());
        return;
      }
      const outcome = await actions.updateProvider(provider.name, result.body);
      handleResult(outcome, provider.name, draft.auto_discover);
      return;
    }
    const result = providerCreateBody(draft, snapshot.revision);
    if (!result.ok) {
      setFieldErrors(result.errors);
      focusFirstInvalidField(result.errors, fieldIds());
      return;
    }
    const outcome = await actions.createProvider(result.body);
    handleResult(outcome, result.body.name, draft.auto_discover);
  };

  const status: FormStatus = saving
    ? 'saving'
    : serverError
      ? 'error'
      : dirty
        ? 'dirty'
        : 'idle';

  return (
    <>
      <form className="settings-form" onSubmit={(event) => void handleSubmit(event)} noValidate>
        <fieldset className="settings-form-fieldset" disabled={pending}>
          <div className="settings-form-scroll">
            <div className="settings-form-grid">
              <button
                ref={backRef}
                type="button"
                className="settings-link-btn"
                disabled={pending}
                onClick={attemptCancel}
              >
                <ArrowLeft size={14} aria-hidden="true" />
                <span>Providers</span>
              </button>
            {serverError && <Notice tone="danger">{serverError.message}</Notice>}
            <Field
              label="Name"
              htmlFor="provider-form-name"
              help={isEdit ? 'The provider name cannot be changed.' : 'Letters, digits, ".", "_" or "-".'}
              error={errorFor('name')}
            >
              <TextInput
                id="provider-form-name"
                value={draft.name}
                disabled={isEdit}
                mono
                invalid={Boolean(errorFor('name'))}
                onChange={(name) => updateDraft({ ...draft, name })}
              />
            </Field>
            <Field label="Type" htmlFor="provider-form-type" error={errorFor('type')}>
              <Select
                id="provider-form-type"
                value={draft.type}
                options={[
                  { value: 'openai', label: 'openai' },
                  { value: 'opencode-go', label: 'opencode-go' },
                ]}
                invalid={Boolean(errorFor('type'))}
                onChange={(type) => updateDraft({ ...draft, type: type as ProviderType })}
              />
            </Field>
            <Field
              label="Base URL"
              htmlFor="provider-form-base-url"
              help={baseUrlHelp(draft.type)}
              error={errorFor('base_url')}
            >
              <TextInput
                id="provider-form-base-url"
                value={draft.base_url}
                mono
                placeholder={
                  draft.type === 'opencode-go'
                    ? 'https://opencode.ai/inference/go'
                    : 'http://localhost:11434/v1'
                }
                invalid={Boolean(errorFor('base_url'))}
                onChange={(base_url) => updateDraft({ ...draft, base_url })}
              />
            </Field>
            <Toggle
              label="Discover models automatically"
              checked={draft.auto_discover}
              onChange={(auto_discover) => updateDraft({ ...draft, auto_discover })}
            />
            <Field
              label="Header timeout (seconds)"
              htmlFor="provider-form-header-timeout"
              help="Optional override. Leave blank to use the client default."
              error={errorFor('header_timeout_sec')}
            >
              <NumberInput
                id="provider-form-header-timeout"
                value={draft.header_timeout_sec}
                invalid={Boolean(errorFor('header_timeout_sec'))}
                onChange={(header_timeout_sec) => updateDraft({ ...draft, header_timeout_sec })}
              />
            </Field>
            <Field
              label="Chunk idle timeout (seconds)"
              htmlFor="provider-form-chunk-timeout"
              help="Optional override. Leave blank to use the client default."
              error={errorFor('chunk_idle_timeout_sec')}
            >
              <NumberInput
                id="provider-form-chunk-timeout"
                value={draft.chunk_idle_timeout_sec}
                invalid={Boolean(errorFor('chunk_idle_timeout_sec'))}
                onChange={(chunk_idle_timeout_sec) =>
                  updateDraft({ ...draft, chunk_idle_timeout_sec })
                }
              />
            </Field>
            <ApiKeyField
              apiKey={draft.api_key}
              current={provider ? provider.api_key : null}
              isEdit={isEdit}
              error={errorFor('api_key')}
              onChange={(api_key) => updateDraft({ ...draft, api_key })}
            />
            <div className="settings-test-row">
              <button
                type="button"
                className="settings-btn settings-btn-secondary"
                disabled={testState.status === 'loading'}
                onClick={() => void runTest()}
              >
                Test connection
              </button>
            </div>
            {testState.status === 'loading' && (
              <div className="settings-test-loading" role="status">
                <RefreshCw size={13} className="spin" />
                <span>Testing connection…</span>
              </div>
            )}
            {testState.status === 'success' && (
              <Notice tone="success">
                <div>
                  Connected. {testState.models.length}{' '}
                  {testState.models.length === 1 ? 'model' : 'models'} available.
                </div>
                <div className="settings-test-models">
                  {testState.models.slice(0, 6).map((model) => (
                    <span key={model.id} className="settings-mono">
                      {model.id}
                    </span>
                  ))}
                  {testState.models.length > 6 && (
                    <span>+{testState.models.length - 6} more</span>
                  )}
                </div>
              </Notice>
            )}
            {testState.status === 'empty' && (
              <Notice tone="warning">
                Connected, but no models were returned. You can still save and enter a model ID
                manually.
              </Notice>
            )}
            {testState.status === 'failure' && (
              <Notice tone="danger">Connection failed: {testState.error}</Notice>
            )}
            </div>
          </div>
        </fieldset>
        <FormFooter
          status={status}
          error={serverError?.message}
          dirty={dirty}
          pending={pending}
          canMutate={canMutate}
          stale={stale}
          saveLabel="Save changes"
          onDiscard={discardChanges}
        />
      </form>
      {leaveConfirm && (
        <ConfirmDialog
          title="Discard unsaved changes?"
          message="Leaving this provider form will discard your changes."
          pending={pending}
          actions={[
            { label: 'Keep editing', variant: 'secondary', onClick: () => setLeaveConfirm(false) },
            {
              label: 'Discard changes',
              variant: 'danger',
              onClick: () => {
                if (pending) return;
                setLeaveConfirm(false);
                onDirtyChange(false);
                onCancel();
              },
            },
          ]}
          onClose={() => setLeaveConfirm(false)}
        />
      )}
    </>
  );
}
