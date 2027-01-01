import { CUSTOM_MODEL_REF } from '../state/settingsAgent';
import type { ModelRefDraft } from '../state/settingsDrafts';
import type { ModelOption } from '../state/types';
import { Field, Select, TextInput, type SelectOption } from './SettingsForm';

interface SettingsModelRefProps {
  id: string;
  label: string;
  emptyLabel: string;
  draft: ModelRefDraft;
  modelOptions: ModelOption[];
  disabled?: boolean;
  error?: string;
  onChange: (next: ModelRefDraft) => void;
}

export function SettingsModelRef({
  id,
  label,
  emptyLabel,
  draft,
  modelOptions,
  disabled,
  error,
  onChange,
}: SettingsModelRefProps) {
  const options: SelectOption[] = [{ value: '', label: emptyLabel }];
  const known = new Set(modelOptions.map((option) => option.id));
  for (const option of modelOptions) {
    const suffix = option.name !== option.id ? `${option.name} (${option.id})` : option.id;
    options.push({ value: option.id, label: suffix });
  }
  if (draft.select && draft.select !== CUSTOM_MODEL_REF && !known.has(draft.select)) {
    options.push({ value: draft.select, label: `${draft.select} (current)` });
  }
  options.push({ value: CUSTOM_MODEL_REF, label: 'Custom reference…' });
  const customId = `${id}-custom`;
  return (
    <Field label={label} htmlFor={id} error={error}>
      <Select
        id={id}
        value={draft.select}
        options={options}
        disabled={disabled}
        invalid={Boolean(error)}
        onChange={(select) => onChange({ ...draft, select })}
      />
      {draft.select === CUSTOM_MODEL_REF && (
        <div className="settings-subfield">
          <label className="settings-label" htmlFor={customId}>
            Custom model reference
          </label>
          <TextInput
            id={customId}
            value={draft.custom}
            placeholder="provider/model"
            mono
            disabled={disabled}
            invalid={Boolean(error)}
            onChange={(custom) => onChange({ ...draft, custom })}
          />
        </div>
      )}
    </Field>
  );
}
