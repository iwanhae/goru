import type {
  ProviderCreateBody,
  ProviderSettings,
  ProviderTestBody,
  ProviderType,
  ProviderUpdateBody,
  SecretWrite,
} from './types.ts';
import type { DraftResult, FieldErrors, ProviderDraft } from './settingsDrafts.ts';
import { secretWriteForDraft, validateSettingsName } from './settingsSecrets.ts';

const BASE_URL_ERROR = 'Enter an http:// or https:// URL without a username, query, or fragment.';

function timeoutInput(value: number): string {
  return value === 0 ? '' : String(value);
}

export function emptyProviderDraft(): ProviderDraft {
  return {
    name: '',
    type: 'openai',
    base_url: '',
    auto_discover: true,
    header_timeout_sec: '',
    chunk_idle_timeout_sec: '',
    api_key: { edit: 'replace', mode: 'value', value: '', env_var: '' },
  };
}

export function providerDraftFromProvider(provider: ProviderSettings): ProviderDraft {
  return {
    name: provider.name,
    type: provider.type,
    base_url: provider.base_url,
    auto_discover: provider.auto_discover,
    header_timeout_sec: timeoutInput(provider.header_timeout_sec),
    chunk_idle_timeout_sec: timeoutInput(provider.chunk_idle_timeout_sec),
    api_key: { edit: 'keep', mode: 'value', value: '', env_var: '' },
  };
}

function parseOptionalNonNegativeInt(raw: string): number | null {
  const value = raw.trim();
  if (!value) return 0;
  if (!/^\d+$/.test(value)) return null;
  const parsed = Number(value);
  return Number.isSafeInteger(parsed) && parsed >= 0 ? parsed : null;
}

function baseUrlError(type: ProviderType, raw: string): string | null {
  const value = raw.trim();
  if (!value) {
    return type === 'openai' ? 'Base URL is required for OpenAI-compatible providers.' : null;
  }
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return BASE_URL_ERROR;
  }
  const validProtocol = url.protocol === 'http:' || url.protocol === 'https:';
  if (!validProtocol || !url.hostname || url.username || url.password || url.search || url.hash) {
    return BASE_URL_ERROR;
  }
  if (type === 'opencode-go' && url.pathname.replace(/\/+$/, '').endsWith('/openai/v1')) {
    return 'The opencode-go base URL must not end with /openai/v1.';
  }
  return null;
}

interface ProviderFields {
  name?: string;
  type: ProviderType;
  base_url: string;
  auto_discover: boolean;
  header_timeout_sec: number;
  chunk_idle_timeout_sec: number;
  api_key: SecretWrite;
}

function providerFieldsFromDraft(
  draft: ProviderDraft,
  isEdit: boolean,
  nameRequired: boolean,
): { errors: FieldErrors; fields: ProviderFields | null } {
  const errors: FieldErrors = {};
  let name: string;
  if (isEdit) {
    name = draft.name;
  } else {
    name = draft.name.trim();
    if (nameRequired) {
      if (!name) errors.name = 'Name is required.';
      else {
        const nameError = validateSettingsName(name);
        if (nameError) errors.name = nameError;
      }
    } else if (name) {
      const nameError = validateSettingsName(name);
      if (nameError) errors.name = nameError;
    }
  }
  if (draft.type !== 'openai' && draft.type !== 'opencode-go') {
    errors.type = 'Choose a provider type.';
  }
  const urlError = baseUrlError(draft.type, draft.base_url);
  if (urlError) errors.base_url = urlError;
  const header = parseOptionalNonNegativeInt(draft.header_timeout_sec);
  if (header === null) errors.header_timeout_sec = 'Enter a whole number of seconds, 0 or greater.';
  const idle = parseOptionalNonNegativeInt(draft.chunk_idle_timeout_sec);
  if (idle === null) errors.chunk_idle_timeout_sec = 'Enter a whole number of seconds, 0 or greater.';
  const secret = secretWriteForDraft(draft.api_key, isEdit);
  if (!secret.ok) errors.api_key = secret.error ?? 'Enter a valid API key.';
  if (Object.keys(errors).length > 0 || header === null || idle === null || !secret.ok || !secret.value) {
    return { errors, fields: null };
  }
  return {
    errors,
    fields: {
      ...(name ? { name } : {}),
      type: draft.type,
      base_url: draft.base_url.trim(),
      auto_discover: draft.auto_discover,
      header_timeout_sec: header,
      chunk_idle_timeout_sec: idle,
      api_key: secret.value,
    },
  };
}

export function providerCreateBody(
  draft: ProviderDraft,
  baseRevision: number,
): DraftResult<ProviderCreateBody> {
  const { errors, fields } = providerFieldsFromDraft(draft, false, true);
  if (!fields || !fields.name) return { ok: false, errors };
  return { ok: true, body: { base_revision: baseRevision, name: fields.name, ...fields } };
}

export function providerUpdateBody(
  draft: ProviderDraft,
  baseRevision: number,
): DraftResult<ProviderUpdateBody> {
  const { errors, fields } = providerFieldsFromDraft(draft, true, false);
  if (!fields) return { ok: false, errors };
  return {
    ok: true,
    body: {
      base_revision: baseRevision,
      type: fields.type,
      base_url: fields.base_url,
      auto_discover: fields.auto_discover,
      header_timeout_sec: fields.header_timeout_sec,
      chunk_idle_timeout_sec: fields.chunk_idle_timeout_sec,
      api_key: fields.api_key,
    },
  };
}

export function providerTestBody(draft: ProviderDraft, isEdit: boolean): DraftResult<ProviderTestBody> {
  const { errors, fields } = providerFieldsFromDraft(draft, isEdit, false);
  if (!fields) return { ok: false, errors };
  const { name, ...rest } = fields;
  return { ok: true, body: name ? { name, ...rest } : rest };
}

function normalizedProviderDraft(draft: ProviderDraft): Record<string, unknown> {
  const keeping = draft.api_key.edit === 'keep';
  return {
    name: draft.name.trim(),
    type: draft.type,
    base_url: draft.base_url.trim(),
    auto_discover: draft.auto_discover,
    header_timeout_sec: draft.header_timeout_sec.trim(),
    chunk_idle_timeout_sec: draft.chunk_idle_timeout_sec.trim(),
    api_key_mode: keeping ? '' : draft.api_key.mode,
    api_key_value: keeping ? '' : draft.api_key.value.trim(),
    api_key_env: keeping ? '' : draft.api_key.env_var.trim(),
  };
}

export function isProviderDraftDirty(draft: ProviderDraft, provider: ProviderSettings | null): boolean {
  if (!provider) {
    const initial = normalizedProviderDraft(emptyProviderDraft());
    const current = normalizedProviderDraft(draft);
    return Object.keys(initial).some((key) => initial[key] !== current[key]);
  }
  const initial = normalizedProviderDraft(providerDraftFromProvider(provider));
  const current = normalizedProviderDraft(draft);
  if (Object.keys(initial).some((key) => initial[key] !== current[key])) return true;
  return draft.api_key.edit !== 'keep';
}
