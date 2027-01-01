import type { SecretWrite } from './settingsTypes.ts';
import type { ApiKeyDraft } from './settingsDrafts.ts';

const NAME_RULE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;
const ENV_REFERENCE = /^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$/;

function containsControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return true;
  }
  return false;
}

interface SecretWriteResult {
  ok: boolean;
  value?: SecretWrite;
  error?: string;
}

export function validateSettingsName(value: string, noun = 'Name'): string | null {
  if (NAME_RULE.test(value)) return null;
  return `${noun} must be 1-64 letters, digits, ".", "_" or "-", starting with a letter or digit.`;
}

export function secretWriteForDraft(apiKey: ApiKeyDraft, isEdit: boolean): SecretWriteResult {
  if (isEdit && apiKey.edit === 'keep') return { ok: true, value: { action: 'keep' } };
  if (isEdit && apiKey.edit === 'clear') return { ok: true, value: { action: 'clear' } };
  if (apiKey.mode === 'env') {
    const name = apiKey.env_var.trim();
    if (!ENV_NAME.test(name)) {
      return {
        ok: false,
        error:
          'Environment variable names must start with a letter or underscore and use only letters, digits, and underscores.',
      };
    }
    return { ok: true, value: { action: 'set', value: '${' + name + '}' } };
  }
  const value = apiKey.value.trim();
  if (value.startsWith('$')) {
    const match = ENV_REFERENCE.exec(value);
    if (!match) {
      return {
        ok: false,
        error: 'API key environment reference must be ${NAME} with a valid variable name.',
      };
    }
    return { ok: true, value: { action: 'set', value: `\${${match[1]}}` } };
  }
  if (containsControlChar(value)) {
    return { ok: false, error: 'API key must not contain control characters.' };
  }
  if (isEdit && !value) {
    return { ok: false, error: 'Enter a new API key or choose Keep current.' };
  }
  if (!value) return { ok: true, value: { action: 'clear' } };
  return { ok: true, value: { action: 'set', value } };
}
