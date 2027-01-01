import { toolsUpdateBody } from '../state/settingsTools';
import type { SettingsActions } from '../state/settingsDrafts';
import type { SettingsSnapshot } from '../state/settingsTypes';
import { Field, Notice, NumberInput } from './SettingsForm';
import { FormFooter } from './SettingsFooter';
import { useSettingsDrafts } from './SettingsDraftContext';
import { useSettingsForm } from './useSettingsForm';

interface SettingsToolsProps {
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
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
}: SettingsToolsProps) {
  const { state, dispatchDraft, dirty } = useSettingsDrafts();
  const { draft, feedback } = state.tools;
  const dirtySection = dirty.tools;
  const form = useSettingsForm({
    draft,
    feedback,
    dirty: dirtySection,
    saving,
    pending,
    stale,
    canMutate,
    revision: snapshot.revision,
    validate: toolsUpdateBody,
    submit: (body, revision) => actions.saveTools(body, revision),
    fieldIds: () => FIELD_IDS,
    changeDraft: (next) => dispatchDraft({ type: 'updateToolsDraft', draft: next }),
    changeFeedback: (next) => dispatchDraft({ type: 'setToolsFeedback', feedback: next }),
    discard: () => dispatchDraft({ type: 'discardToolsDraft' }),
  });

  const updateDraft = form.updateDraft;
  const errorFor = form.errorFor;

  return (
    <form className="settings-form" onSubmit={(event) => void form.handleSubmit(event)} noValidate>
      <fieldset className="settings-form-fieldset" disabled={pending}>
        <div className="settings-form-scroll">
          <div className="settings-form-grid">
            <h2 id="settings-heading-tools" className="settings-section-title" tabIndex={-1}>
              Tools
            </h2>
            {feedback.serverError && <Notice tone="danger">{feedback.serverError.message}</Notice>}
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
  );
}
