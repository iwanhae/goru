import { AlertTriangle } from 'lucide-react';
import { apiKeySummary } from '../state/settingsDelete';
import type { ApiKeyDraft, ApiKeyEditAction, ApiKeyMode } from '../state/settingsDrafts';
import type { ApiKeyView } from '../state/settingsTypes';
import { Field, Notice, Segmented, TextInput } from './SettingsForm';

interface ApiKeyFieldProps {
  apiKey: ApiKeyDraft;
  current: ApiKeyView | null;
  isEdit: boolean;
  error?: string;
  onChange: (next: ApiKeyDraft) => void;
}

const EDIT_OPTIONS = [
  { value: 'keep', label: 'Keep current' },
  { value: 'replace', label: 'Replace key' },
  { value: 'clear', label: 'Clear key' },
];

const MODE_OPTIONS = [
  { value: 'value', label: 'Value' },
  { value: 'env', label: 'Environment variable' },
];

export function ApiKeyField({ apiKey, current, isEdit, error, onChange }: ApiKeyFieldProps) {
  const summary = apiKeySummary(current);
  const editOptions =
    current?.configured || apiKey.edit === 'keep'
      ? EDIT_OPTIONS
      : EDIT_OPTIONS.filter((option) => option.value !== 'keep');

  const changeAction = (edit: string) => {
    if (edit === 'keep' || edit === 'clear') {
      onChange({ edit, mode: 'value', value: '', env_var: '' });
      return;
    }
    onChange({ ...apiKey, edit: edit as ApiKeyEditAction });
  };

  const changeMode = (mode: string) => {
    if (mode === apiKey.mode) return;
    onChange({ ...apiKey, mode: mode as ApiKeyMode, value: '', env_var: '' });
  };

  const renderValue = () => (
    <Field
      label="API key value"
      htmlFor="provider-api-key-value"
      help={isEdit ? 'Stored in config.' : 'Optional. Stored in config.'}
      error={error}
    >
      <TextInput
        id="provider-api-key-value"
        type="password"
        autoComplete="new-password"
        spellCheck={false}
        value={apiKey.value}
        onChange={(value) => onChange({ ...apiKey, value })}
      />
    </Field>
  );

  const renderEnv = () => (
    <Field
      label="Environment variable"
      htmlFor="provider-api-key-env"
      help="Enter the variable name. goru stores ${NAME} and reads the key from the environment."
      error={error}
    >
      <TextInput
        id="provider-api-key-env"
        value={apiKey.env_var}
        placeholder="OPENAI_API_KEY"
        spellCheck={false}
        onChange={(env_var) => onChange({ ...apiKey, env_var })}
      />
    </Field>
  );

  const hasKeyInput = !isEdit || apiKey.edit === 'replace';

  return (
    <div className="settings-field">
      <span className="settings-label">API key</span>
      <div className="settings-api-key">
        {isEdit && (
          <div className="settings-key-summary">
            <span className="settings-mono">{summary.text}</span>
            {summary.warning && (
              <span className="settings-key-warning">
                <AlertTriangle size={12} aria-hidden="true" />
                {summary.warning}
              </span>
            )}
          </div>
        )}
        {isEdit && (
          <Segmented
            label="API key action"
            value={apiKey.edit}
            options={editOptions}
            onChange={changeAction}
          />
        )}
        {isEdit && apiKey.edit === 'clear' && (
          <Notice tone="info">The stored key will be removed when you save.</Notice>
        )}
        {hasKeyInput && (
          <>
            <Segmented
              label="Key source"
              value={apiKey.mode}
              options={MODE_OPTIONS}
              onChange={changeMode}
            />
            {apiKey.mode === 'value' ? renderValue() : renderEnv()}
          </>
        )}
        {!hasKeyInput && error && (
          <div className="settings-field-error" role="alert">
            {error}
          </div>
        )}
      </div>
      <div className="settings-help">Keys are write-only. goru never displays a stored key.</div>
    </div>
  );
}
