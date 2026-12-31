import { useState, type FormEvent } from 'react';
import {
  CUSTOM_MODEL_REF,
  agentDraftFromSettings,
  agentUpdateBody,
  isAgentDraftDirty,
} from '../state/settings';
import type { AgentDraft, FieldErrors, SettingsActions } from '../state/settingsDrafts';
import type {
  ModelOption,
  SettingsMutationFailure,
  SettingsSnapshot,
} from '../state/types';
import {
  Field,
  Notice,
  NumberInput,
  TextArea,
  Toggle,
} from './SettingsForm';
import { FormFooter, focusFirstInvalidField, type FormStatus } from './SettingsFooter';
import { SettingsModelRef } from './SettingsModelRef';
import { useDirtyReporter } from './useDirtyReporter';

interface SettingsAgentProps {
  snapshot: SettingsSnapshot;
  modelOptions: ModelOption[];
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  onDirtyChange: (dirty: boolean) => void;
}

export function SettingsAgent({
  snapshot,
  modelOptions,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  onDirtyChange,
}: SettingsAgentProps) {
  const [draft, setDraft] = useState<AgentDraft>(() => agentDraftFromSettings(snapshot.agent));
  const [fieldErrors, setFieldErrors] = useState<FieldErrors>({});
  const [serverError, setServerError] = useState<SettingsMutationFailure | null>(null);
  const [saved, setSaved] = useState(false);
  const dirty = isAgentDraftDirty(draft, snapshot.agent);
  useDirtyReporter(dirty, onDirtyChange);

  const fieldIds = (): Record<string, string> => ({
    'agent.default_model':
      draft.default_model.select === CUSTOM_MODEL_REF
        ? 'agent-default-model-custom'
        : 'agent-default-model',
    'agent.max_steps': 'agent-max-steps',
    'agent.subagents.max_depth': 'agent-subagents-max-depth',
    'agent.system_prompt': 'agent-system-prompt',
    'agent.append_system_prompt': 'agent-append-system-prompt',
    'agent.compaction.enabled': 'agent-compaction-enabled',
    'agent.compaction.reserve_tokens': 'agent-compaction-reserve',
    'agent.compaction.keep_recent_tokens': 'agent-compaction-keep',
    'agent.compaction.model':
      draft.compaction.model.select === CUSTOM_MODEL_REF
        ? 'agent-compaction-model-custom'
        : 'agent-compaction-model',
  });

  const errorFor = (field: string) =>
    fieldErrors[field] ?? (serverError?.field === field ? serverError.message : undefined);

  const updateDraft = (next: AgentDraft) => {
    setDraft(next);
    setFieldErrors({});
    setServerError(null);
    setSaved(false);
  };

  const updateCompaction = (next: AgentDraft['compaction']) =>
    updateDraft({ ...draft, compaction: next });

  const discardChanges = () => {
    setDraft(agentDraftFromSettings(snapshot.agent));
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
    const result = agentUpdateBody(draft, snapshot.revision);
    if (!result.ok) {
      setFieldErrors(result.errors);
      focusFirstInvalidField(result.errors, fieldIds());
      return;
    }
    const outcome = await actions.saveAgent(result.body);
    if (!outcome.ok) {
      setServerError(outcome.failure);
      return;
    }
    setDraft(agentDraftFromSettings(outcome.snapshot.agent));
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

  const compactionDisabled = !draft.compaction.enabled;

  return (
    <form className="settings-form" onSubmit={(event) => void handleSubmit(event)} noValidate>
      <fieldset className="settings-form-fieldset" disabled={pending}>
        <div className="settings-form-scroll">
          <div className="settings-form-grid">
            <h2 id="settings-heading-agent" className="settings-section-title" tabIndex={-1}>
              Agent
            </h2>
            {serverError && <Notice tone="danger">{serverError.message}</Notice>}
            <SettingsModelRef
            id="agent-default-model"
            label="Default model"
            emptyLabel="First available model (automatic)"
            draft={draft.default_model}
            modelOptions={modelOptions}
            error={errorFor('agent.default_model')}
            onChange={(default_model) => updateDraft({ ...draft, default_model })}
          />
          <Field
            label="Max steps"
            htmlFor="agent-max-steps"
            help="0 = no step limit"
            error={errorFor('agent.max_steps')}
          >
            <NumberInput
              id="agent-max-steps"
              value={draft.max_steps}
              invalid={Boolean(errorFor('agent.max_steps'))}
              onChange={(max_steps) => updateDraft({ ...draft, max_steps })}
            />
          </Field>
          <Field
            label="Subagent max depth"
            htmlFor="agent-subagents-max-depth"
            help="Maximum nesting depth for subagents. 1 means children cannot create subagents."
            error={errorFor('agent.subagents.max_depth')}
          >
            <NumberInput
              id="agent-subagents-max-depth"
              value={draft.subagents.max_depth}
              invalid={Boolean(errorFor('agent.subagents.max_depth'))}
              onChange={(max_depth) =>
                updateDraft({ ...draft, subagents: { ...draft.subagents, max_depth } })
              }
            />
          </Field>
          <Field
            label="System prompt"
            htmlFor="agent-system-prompt"
            help="Leave empty to use the built-in prompt (or system_prompt.md in your goru home)."
            error={errorFor('agent.system_prompt')}
          >
            <TextArea
              id="agent-system-prompt"
              rows={6}
              value={draft.system_prompt}
              onChange={(system_prompt) => updateDraft({ ...draft, system_prompt })}
            />
          </Field>
          <Field
            label="Append to system prompt"
            htmlFor="agent-append-system-prompt"
            error={errorFor('agent.append_system_prompt')}
          >
            <TextArea
              id="agent-append-system-prompt"
              rows={4}
              value={draft.append_system_prompt}
              onChange={(append_system_prompt) =>
                updateDraft({ ...draft, append_system_prompt })
              }
            />
          </Field>
          <div className="settings-group">
            <h3 className="settings-group-title">Compaction</h3>
            <Toggle
              id="agent-compaction-enabled"
              label="Enable compaction"
              checked={draft.compaction.enabled}
              help="Manual /compact still works."
              error={errorFor('agent.compaction.enabled')}
              onChange={(enabled) => updateCompaction({ ...draft.compaction, enabled })}
            />
            <Field
              label="Reserve tokens"
              htmlFor="agent-compaction-reserve"
              error={errorFor('agent.compaction.reserve_tokens')}
            >
              <NumberInput
                id="agent-compaction-reserve"
                value={draft.compaction.reserve_tokens}
                disabled={compactionDisabled}
                invalid={Boolean(errorFor('agent.compaction.reserve_tokens'))}
                onChange={(reserve_tokens) =>
                  updateCompaction({ ...draft.compaction, reserve_tokens })
                }
              />
            </Field>
            <Field
              label="Keep recent tokens"
              htmlFor="agent-compaction-keep"
              error={errorFor('agent.compaction.keep_recent_tokens')}
            >
              <NumberInput
                id="agent-compaction-keep"
                value={draft.compaction.keep_recent_tokens}
                disabled={compactionDisabled}
                invalid={Boolean(errorFor('agent.compaction.keep_recent_tokens'))}
                onChange={(keep_recent_tokens) =>
                  updateCompaction({ ...draft.compaction, keep_recent_tokens })
                }
              />
            </Field>
            <SettingsModelRef
              id="agent-compaction-model"
              label="Compaction model"
              emptyLabel="Same as the chat model"
              draft={draft.compaction.model}
              modelOptions={modelOptions}
              disabled={compactionDisabled}
              error={errorFor('agent.compaction.model')}
              onChange={(model) => updateCompaction({ ...draft.compaction, model })}
            />
          </div>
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
