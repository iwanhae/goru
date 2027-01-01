import { toolsUpdateBody } from '../state/settingsTools';
import { Field, Notice, NumberInput } from './SettingsForm';
import { SettingsFormFrame } from './SettingsFormChrome';
import { useSettingsContext } from './SettingsContext';
import { useSettingsForm } from './useSettingsForm';

const FIELD_IDS: Record<string, string> = {
  'tools.shell.default_timeout_sec': 'tools-default-timeout',
  'tools.shell.max_timeout_sec': 'tools-max-timeout',
  'tools.shell.spill_retention_days': 'tools-spill-retention',
};

export function SettingsTools() {
  const { state, dispatchDraft, actions } = useSettingsContext();
  const { draft, feedback } = state.tools;
  const form = useSettingsForm({
    section: 'tools',
    draft,
    feedback,
    validate: toolsUpdateBody,
    submit: (body, revision) => actions.saveTools(body, revision),
    fieldIds: () => FIELD_IDS,
    changeDraft: (next) => dispatchDraft({ type: 'updateToolsDraft', draft: next }),
    changeFeedback: (update) => dispatchDraft({ type: 'updateToolsFeedback', update }),
    discard: () => dispatchDraft({ type: 'discardToolsDraft' }),
  });

  const updateDraft = form.updateDraft;
  const errorFor = form.errorFor;

  return (
    <SettingsFormFrame
      pending={form.pending}
      onSubmit={form.handleSubmit}
      footer={form.footerProps}
    >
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
          onChange={(default_timeout_sec) => updateDraft({ ...draft, default_timeout_sec })}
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
          onChange={(spill_retention_days) => updateDraft({ ...draft, spill_retention_days })}
        />
      </Field>
    </SettingsFormFrame>
  );
}
