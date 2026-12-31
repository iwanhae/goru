import { useState, type FormEvent } from 'react';
import {
  isToolsDraftDirty,
  toolsDraftFromSettings,
  toolsUpdateBody,
} from '../state/settings';
import type { FieldErrors, SettingsActions, ToolsDraft } from '../state/settingsDrafts';
import type {
  SettingsMutationFailure,
  SettingsSnapshot,
} from '../state/types';
import {
  Field,
  Notice,
  NumberInput,
} from './SettingsForm';
import { FormFooter, focusFirstInvalidField, type FormStatus } from './SettingsFooter';
import { useDirtyReporter } from './useDirtyReporter';

interface SettingsToolsProps {
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  onDirtyChange: (dirty: boolean) => void;
}

const FIELD_IDS: Record<string, string> = {
  'tools.shell.default_timeout_sec': 'tools-default-timeout',
  'tools.shell.max_timeout_sec': 'tools-max-timeout',
  'tools.shell.spill_retention_days': 'tools-spill-retention',
};

export function SettingsTools({
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  onDirtyChange,
}: SettingsToolsProps) {
  const [draft, setDraft] = useState<ToolsDraft>(() => toolsDraftFromSettings(snapshot.tools));
  const [fieldErrors, setFieldErrors] = useState<FieldErrors>({});
  const [serverError, setServerError] = useState<SettingsMutationFailure | null>(null);
  const [saved, setSaved] = useState(false);
  const dirty = isToolsDraftDirty(draft, snapshot.tools);
  useDirtyReporter(dirty, onDirtyChange);

  const errorFor = (field: string) =>
    fieldErrors[field] ?? (serverError?.field === field ? serverError.message : undefined);

  const updateDraft = (next: ToolsDraft) => {
    setDraft(next);
    setFieldErrors({});
    setServerError(null);
    setSaved(false);
  };

  const discardChanges = () => {
    setDraft(toolsDraftFromSettings(snapshot.tools));
    setFieldErrors({});
    setServerError(null);
    setSaved(false);
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending || stale || !canMutate) return;
    setFieldErrors({});
    setServerError(null);
    setSaved(false);
    const result = toolsUpdateBody(draft, snapshot.revision);
    if (!result.ok) {
      setFieldErrors(result.errors);
      focusFirstInvalidField(result.errors, FIELD_IDS);
      return;
    }
    const outcome = await actions.saveTools(result.body);
    if (!outcome.ok) {
      setServerError(outcome.failure);
      return;
    }
    setDraft(toolsDraftFromSettings(outcome.snapshot.tools));
    setSaved(true);
  };

  const status: FormStatus = saving
    ? 'saving'
    : serverError
      ? 'error'
      : dirty
        ? 'dirty'
        : saved
          ? 'saved'
          : 'idle';

  return (
    <form className="settings-form" onSubmit={(event) => void handleSubmit(event)} noValidate>
      <fieldset className="settings-form-fieldset" disabled={pending}>
        <div className="settings-form-scroll">
          <div className="settings-form-grid">
            <h2 id="settings-heading-tools" className="settings-section-title" tabIndex={-1}>
              Tools
            </h2>
            {serverError && <Notice tone="danger">{serverError.message}</Notice>}
          <Field
            label="Default shell timeout (seconds)"
            htmlFor="tools-default-timeout"
            error={errorFor('tools.shell.default_timeout_sec')}
          >
            <NumberInput
              id="tools-default-timeout"
              value={draft.default_timeout_sec}
              invalid={Boolean(errorFor('tools.shell.default_timeout_sec'))}
              onChange={(default_timeout_sec) =>
                updateDraft({ ...draft, default_timeout_sec })
              }
            />
          </Field>
          <Field
            label="Maximum shell timeout (seconds)"
            htmlFor="tools-max-timeout"
            error={errorFor('tools.shell.max_timeout_sec')}
          >
            <NumberInput
              id="tools-max-timeout"
              value={draft.max_timeout_sec}
              invalid={Boolean(errorFor('tools.shell.max_timeout_sec'))}
              onChange={(max_timeout_sec) => updateDraft({ ...draft, max_timeout_sec })}
            />
          </Field>
          <Field
            label="Output spill retention (days)"
            htmlFor="tools-spill-retention"
            error={errorFor('tools.shell.spill_retention_days')}
          >
            <NumberInput
              id="tools-spill-retention"
              value={draft.spill_retention_days}
              invalid={Boolean(errorFor('tools.shell.spill_retention_days'))}
              onChange={(spill_retention_days) =>
                updateDraft({ ...draft, spill_retention_days })
              }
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
  );
}
