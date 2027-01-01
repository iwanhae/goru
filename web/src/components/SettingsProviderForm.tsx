import { useEffect, useRef, useState } from 'react';
import { ArrowLeft, RefreshCw } from 'lucide-react';
import {
  providerDraftWrite,
  providerTestBody,
  submitProviderWrite,
  withProviderAuthMethod,
  withProviderType,
} from '../state/settingsProviders';
import { routeProviderTestFailure } from '../state/settingsTest';
import type {
  ProviderDraft,
  ProviderEditorState,
  SettingsActions,
} from '../state/settingsDrafts';
import type {
  ProviderAuthMethod,
  ProviderSettings,
  ProviderType,
  SettingsSnapshot,
} from '../state/settingsTypes';
import { ApiKeyField } from './ApiKeyField';
import { ConfirmDialog } from './ConfirmDialog';
import { ProviderOAuthField } from './ProviderOAuthField';
import { ProviderTestResult, type ProviderTestState } from './ProviderTestResult';
import { Field, Notice, NumberInput, Select, TextInput, Toggle } from './SettingsForm';
import { FormFooter } from './SettingsFooter';
import { useSettingsDrafts } from './SettingsDraftContext';
import { useSettingsForm } from './useSettingsForm';

interface SettingsProviderFormProps {
  provider: ProviderSettings | null;
  editor: ProviderEditorState;
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  onSaved: (info: {
    name: string;
    autoDiscover: boolean;
    authMethod: ProviderAuthMethod;
    needsOAuthSignIn: boolean;
  }) => void;
  onCancel: () => void;
}

function baseUrlHelp(type: ProviderType): string {
  if (type === 'opencode-go') {
    return 'Optional. Leave empty to use https://opencode.ai/inference/go. Do not use the /openai/v1 chat base.';
  }
  return 'Chat base URL, for example http://localhost:11434/v1.';
}

export function SettingsProviderForm({
  provider,
  editor,
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  onSaved,
  onCancel,
}: SettingsProviderFormProps) {
  const isEdit = Boolean(provider);
  const { dispatchDraft, dirty } = useSettingsDrafts();
  const dirtySection = dirty.providers;
  const backRef = useRef<HTMLButtonElement | null>(null);
  useEffect(() => {
    backRef.current?.focus();
  }, []);
  const [testState, setTestState] = useState<ProviderTestState>({ status: 'idle' });
  const [leaveConfirm, setLeaveConfirm] = useState(false);
  const testSeqRef = useRef(0);
  const { draft, feedback } = editor;
  const oauthNeedsSignIn =
    draft.auth_method === 'oauth' &&
    !(provider?.auth_method === 'oauth' && provider.oauth?.signed_in);

  const fieldIds = (value: ProviderDraft) => ({
    name: 'provider-form-name',
    type: 'provider-form-type',
    auth_method: 'provider-form-auth-method',
    base_url: 'provider-form-base-url',
    header_timeout_sec: 'provider-form-header-timeout',
    chunk_idle_timeout_sec: 'provider-form-chunk-timeout',
    api_key:
      !isEdit || value.api_key.edit === 'replace'
        ? value.api_key.mode === 'value'
          ? 'provider-api-key-value'
          : 'provider-api-key-env'
        : 'provider-api-key-action',
  });

  const changeDraft = (next: ProviderDraft) => {
    testSeqRef.current += 1;
    setTestState({ status: 'idle' });
    dispatchDraft({ type: 'updateProviderDraft', draft: next });
  };

  const discard = () => {
    testSeqRef.current += 1;
    setTestState({ status: 'idle' });
    dispatchDraft({ type: 'discardProviderDraft' });
  };

  const form = useSettingsForm({
    draft,
    feedback,
    dirty: dirtySection,
    saving,
    pending,
    stale,
    canMutate,
    revision: snapshot.revision,
    validate: (value) => providerDraftWrite(value, provider?.name ?? null),
    submit: (write, revision) => submitProviderWrite(actions, write, revision),
    fieldIds,
    changeDraft,
    changeFeedback: (next) => dispatchDraft({ type: 'setProviderFeedback', feedback: next }),
    discard,
    onSaved: () => {
      onSaved({
        name: provider?.name ?? draft.name.trim(),
        autoDiscover: draft.auto_discover,
        authMethod: draft.auth_method,
        needsOAuthSignIn: oauthNeedsSignIn,
      });
    },
  });

  const errorFor = form.errorFor;

  const attemptCancel = () => {
    if (pending) return;
    if (dirtySection) {
      setLeaveConfirm(true);
      return;
    }
    onCancel();
  };

  const runTest = async () => {
    const validation = providerTestBody(draft, isEdit);
    if (!validation.ok) {
      form.reportFieldErrors(validation.errors);
      return;
    }
    const seq = testSeqRef.current + 1;
    testSeqRef.current = seq;
    setTestState({ status: 'loading' });
    const outcome = await actions.testProvider(validation.body);
    if (seq !== testSeqRef.current) return;
    if (!outcome.ok) {
      const route = routeProviderTestFailure(outcome.failure, fieldIds(draft));
      if (route.kind === 'field') {
        setTestState({ status: 'idle' });
        form.reportFieldErrors({ [route.field]: route.message });
        return;
      }
      setTestState({ status: 'failure', error: route.message });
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

  const updateDraft = form.updateDraft;

  return (
    <>
      <form className="settings-form" onSubmit={(event) => void form.handleSubmit(event)} noValidate>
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
              {feedback.serverError && (
                <Notice tone="danger">{feedback.serverError.message}</Notice>
              )}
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
                  onChange={(type) => updateDraft(withProviderType(draft, type as ProviderType))}
                />
              </Field>
              {draft.type === 'opencode-go' && (
                <div className="settings-oauth-auth">
                  <Field
                    label="Authentication"
                    htmlFor="provider-form-auth-method"
                    help="Use an OpenCode account for the default opencode-go endpoint, or enter an API key."
                    error={errorFor('auth_method')}
                  >
                    <Select
                      id="provider-form-auth-method"
                      value={draft.auth_method}
                      options={[
                        { value: 'api_key', label: 'API key' },
                        { value: 'oauth', label: 'OpenCode account' },
                      ]}
                      invalid={Boolean(errorFor('auth_method'))}
                      onChange={(value) =>
                        updateDraft(
                          withProviderAuthMethod(draft, value === 'oauth' ? 'oauth' : 'api_key'),
                        )
                      }
                    />
                  </Field>
                </div>
              )}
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
                  onChange={(header_timeout_sec) =>
                    updateDraft({ ...draft, header_timeout_sec })
                  }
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
              {draft.auth_method === 'api_key' ? (
                <ApiKeyField
                  apiKey={draft.api_key}
                  current={provider ? provider.api_key : null}
                  isEdit={isEdit}
                  error={errorFor('api_key')}
                  onChange={(api_key) => updateDraft({ ...draft, api_key })}
                />
              ) : (
                <ProviderOAuthField
                  provider={provider}
                  actions={actions}
                  revision={snapshot.revision}
                  pending={pending}
                  stale={stale}
                  canMutate={canMutate}
                  dirty={dirtySection}
                  onError={form.setServerError}
                />
              )}
              <div className="settings-test-row settings-oauth-test">
                <button
                  type="button"
                  className="settings-btn settings-btn-secondary"
                  disabled={testState.status === 'loading' || oauthNeedsSignIn}
                  onClick={() => void runTest()}
                >
                  Test connection
                </button>
                {oauthNeedsSignIn && (
                  <span className="settings-help">
                    Save and sign in with your OpenCode account to test this provider.
                  </span>
                )}
              </div>
              {testState.status === 'loading' && (
                <div className="settings-test-loading" role="status">
                  <RefreshCw size={13} className="spin" />
                  <span>Testing connection…</span>
                </div>
              )}
              <ProviderTestResult state={testState} />
            </div>
          </div>
        </fieldset>
        <FormFooter
          status={form.status}
          error={feedback.serverError?.message}
          dirty={dirtySection}
          pending={pending}
          canMutate={canMutate}
          stale={stale}
          saveLabel="Save changes"
          onDiscard={form.discardChanges}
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
