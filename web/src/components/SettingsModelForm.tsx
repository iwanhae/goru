import { useEffect, useRef, useState, type FormEvent } from 'react';
import { ArrowLeft } from 'lucide-react';
import { errorMessage } from '../state/errors';
import {
  emptyModelAliasDraft,
  isModelAliasDraftDirty,
  modelAliasCreateBody,
  modelAliasDraftFromAlias,
  modelAliasUpdateBody,
} from '../state/settings';
import type { FieldErrors, ModelAliasDraft, SettingsActions } from '../state/settingsDrafts';
import type {
  ModelAliasSettings,
  SettingsMutationFailure,
  SettingsSnapshot,
} from '../state/types';
import { ConfirmDialog } from './ConfirmDialog';
import {
  Field,
  Notice,
  NumberInput,
  Select,
  TextInput,
} from './SettingsForm';
import { FormFooter, focusFirstInvalidField, type FormStatus } from './SettingsFooter';
import { SettingsModelBrowse, type DiscoverEntry } from './SettingsModelBrowse';
import { useDirtyReporter } from './useDirtyReporter';

interface SettingsModelFormProps {
  model: ModelAliasSettings | null;
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  onSaved: (alias: string) => void;
  onCancel: () => void;
  onDirtyChange: (dirty: boolean) => void;
}

const FIELD_IDS = {
  alias: 'model-form-alias',
  name: 'model-form-name',
  provider: 'model-form-provider',
  model: 'model-form-model',
  context_window: 'model-form-context-window',
};

export function SettingsModelForm({
  model,
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  onSaved,
  onCancel,
  onDirtyChange,
}: SettingsModelFormProps) {
  const isEdit = Boolean(model);
  const defaultProvider = snapshot.providers[0]?.name ?? '';
  const backRef = useRef<HTMLButtonElement | null>(null);
  useEffect(() => {
    backRef.current?.focus();
  }, []);
  const [draft, setDraft] = useState<ModelAliasDraft>(() =>
    model ? modelAliasDraftFromAlias(model) : emptyModelAliasDraft(defaultProvider),
  );
  const [fieldErrors, setFieldErrors] = useState<FieldErrors>({});
  const [serverError, setServerError] = useState<SettingsMutationFailure | null>(null);
  const [browseOpen, setBrowseOpen] = useState(false);
  const [cache, setCache] = useState<Record<string, DiscoverEntry>>({});
  const [leaveConfirm, setLeaveConfirm] = useState(false);
  const discoverSeqRef = useRef(0);
  const dirty = isModelAliasDraftDirty(draft, model, defaultProvider);
  useDirtyReporter(dirty, onDirtyChange);

  const errorFor = (field: string) =>
    fieldErrors[field] ?? (serverError?.field === field ? serverError.message : undefined);

  const updateDraft = (next: ModelAliasDraft) => {
    setDraft(next);
    setFieldErrors({});
    setServerError(null);
  };

  const initialDraft = () =>
    model ? modelAliasDraftFromAlias(model) : emptyModelAliasDraft(defaultProvider);

  const discardChanges = () => {
    discoverSeqRef.current += 1;
    setDraft(initialDraft());
    setCache({});
    setBrowseOpen(false);
    setFieldErrors({});
    setServerError(null);
  };

  const attemptCancel = () => {
    if (pending) return;
    if (dirty) {
      setLeaveConfirm(true);
      return;
    }
    onCancel();
  };

  const changeProvider = (provider: string) => {
    discoverSeqRef.current += 1;
    setCache({});
    setBrowseOpen(false);
    updateDraft({ ...draft, provider });
  };

  const loadDiscover = async (provider: string) => {
    const seq = discoverSeqRef.current + 1;
    discoverSeqRef.current = seq;
    setCache((prev) => ({ ...prev, [provider]: { status: 'loading' } }));
    try {
      const result = await actions.discoverProvider(provider);
      if (seq !== discoverSeqRef.current) return;
      setCache((prev) => ({
        ...prev,
        [provider]: result.ok
          ? { status: 'success', models: result.models }
          : { status: 'error', message: result.error },
      }));
    } catch (err) {
      if (seq !== discoverSeqRef.current) return;
      setCache((prev) => ({
        ...prev,
        [provider]: { status: 'error', message: errorMessage(err) },
      }));
    }
  };

  const toggleBrowse = () => {
    if (browseOpen) {
      setBrowseOpen(false);
      return;
    }
    if (!draft.provider) return;
    setBrowseOpen(true);
    if (!cache[draft.provider]) void loadDiscover(draft.provider);
  };

  const handleCreate = async () => {
    const result = modelAliasCreateBody(draft, snapshot.revision);
    const errors: FieldErrors = result.ok ? {} : { ...result.errors };
    const trimmedAlias = draft.alias.trim();
    if (!errors.alias && snapshot.models.some((item) => item.alias === trimmedAlias)) {
      errors.alias = 'A model alias with this name already exists.';
    }
    if (!result.ok || Object.keys(errors).length > 0) {
      setFieldErrors(errors);
      setServerError(null);
      focusFirstInvalidField(errors, FIELD_IDS);
      return;
    }
    const outcome = await actions.createModel(result.body);
    if (outcome.ok) {
      onDirtyChange(false);
      onSaved(trimmedAlias);
      return;
    }
    setServerError(outcome.failure);
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending || stale || !canMutate) return;
    setFieldErrors({});
    setServerError(null);
    if (model) {
      const result = modelAliasUpdateBody(draft, snapshot.revision);
      if (!result.ok) {
        setFieldErrors(result.errors);
        focusFirstInvalidField(result.errors, FIELD_IDS);
        return;
      }
      const outcome = await actions.updateModel(model.alias, result.body);
      if (outcome.ok) {
        onDirtyChange(false);
        onSaved(model.alias);
        return;
      }
      setServerError(outcome.failure);
      return;
    }
    await handleCreate();
  };

  const status: FormStatus = saving
    ? 'saving'
    : serverError
      ? 'error'
      : dirty
        ? 'dirty'
        : 'idle';

  const entry = cache[draft.provider];
  const browseLoading = browseOpen && (!entry || entry.status === 'loading');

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
                <span>Models</span>
              </button>
              {serverError && <Notice tone="danger">{serverError.message}</Notice>}
              <Field
                label="Alias"
                htmlFor="model-form-alias"
                help={isEdit ? 'The alias cannot be changed.' : 'Letters, digits, ".", "_" or "-".'}
                error={errorFor('alias')}
              >
                <TextInput
                  id="model-form-alias"
                  value={draft.alias}
                  disabled={isEdit}
                  mono
                  onChange={(alias) => updateDraft({ ...draft, alias })}
                />
              </Field>
              <Field
                label="Display name"
                htmlFor="model-form-name"
                help="Optional. Defaults to the alias."
                error={errorFor('name')}
              >
                <TextInput
                  id="model-form-name"
                  value={draft.name}
                  onChange={(name) => updateDraft({ ...draft, name })}
                />
              </Field>
              <Field label="Provider" htmlFor="model-form-provider" error={errorFor('provider')}>
                <Select
                  id="model-form-provider"
                  value={draft.provider}
                  options={snapshot.providers.map((provider) => ({
                    value: provider.name,
                    label: provider.name,
                  }))}
                  onChange={changeProvider}
                />
              </Field>
              <Field
                label="Model"
                htmlFor="model-form-model"
                help="Enter a model ID or browse the provider's models."
                error={errorFor('model')}
              >
                <div className="settings-model-row">
                  <TextInput
                    id="model-form-model"
                    value={draft.model}
                    mono
                    onChange={(value) => updateDraft({ ...draft, model: value })}
                  />
                  <button
                    type="button"
                    className="settings-btn settings-btn-secondary"
                    disabled={!draft.provider}
                    onClick={toggleBrowse}
                  >
                    {browseOpen ? 'Hide models' : 'Browse models'}
                  </button>
                </div>
              </Field>
              {browseOpen && (
                <SettingsModelBrowse
                  entry={entry}
                  loading={browseLoading}
                  onRefresh={() => void loadDiscover(draft.provider)}
                  onSelect={(modelId) => {
                    updateDraft({ ...draft, model: modelId });
                    setBrowseOpen(false);
                  }}
                />
              )}
              <Field
                label="Context window"
                htmlFor="model-form-context-window"
                help={
                  model
                    ? draft.context_window.trim() === ''
                      ? `Auto (currently ${model.effective_context_window.toLocaleString('en-US')})`
                      : `Leave blank for Auto (currently ${model.effective_context_window.toLocaleString('en-US')}).`
                    : 'Leave blank for Auto.'
                }
                error={errorFor('context_window')}
              >
                <NumberInput
                  id="model-form-context-window"
                  value={draft.context_window}
                  placeholder="Auto"
                  onChange={(context_window) => updateDraft({ ...draft, context_window })}
                />
              </Field>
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
          message="Leaving this model alias form will discard your changes."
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
