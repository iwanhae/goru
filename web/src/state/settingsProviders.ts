import type {
  ProviderAuthMethod,
  ProviderCreateBody,
  ProviderSettings,
  ProviderTestBody,
  ProviderType,
  ProviderUpdateBody,
  SecretWrite,
  SettingsMutationResult,
} from './settingsTypes.ts';
import type {
  DraftResult,
  FieldErrors,
  ProviderDraft,
  SettingsActions,
} from './settingsDrafts.ts';
import { draftFieldsDiffer } from './settingsForm.ts';
import { MAX_TIMEOUT_SEC, parseOptionalNonNegativeInteger } from './settingsNumbers.ts';
import { secretWriteForDraft, validateSettingsName } from './settingsSecrets.ts';

const BASE_URL_ERROR = 'Enter an http:// or https:// URL without a username, query, or fragment.';
const OAUTH_BASE_URL = 'https://opencode.ai/inference/go';
const OAUTH_BASE_URL_ERROR = 'OpenCode account sign-in requires https://opencode.ai/inference/go.';

function timeoutInput(value: number): string {
  return value === 0 ? '' : String(value);
}

export function emptyProviderDraft(): ProviderDraft {
  return {
    name: '',
    type: 'openai',
    auth_method: 'api_key',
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
    auth_method: provider.auth_method,
    base_url: provider.base_url,
    auto_discover: provider.auto_discover,
    header_timeout_sec: timeoutInput(provider.header_timeout_sec),
    chunk_idle_timeout_sec: timeoutInput(provider.chunk_idle_timeout_sec),
    api_key: { edit: 'keep', mode: 'value', value: '', env_var: '' },
  };
}

export function withProviderType(draft: ProviderDraft, type: ProviderType): ProviderDraft {
  const next = type === 'openai' ? withProviderAuthMethod(draft, 'api_key') : draft;
  return { ...next, type };
}

export function withProviderAuthMethod(
  draft: ProviderDraft,
  authMethod: ProviderAuthMethod,
): ProviderDraft {
  if (authMethod === draft.auth_method) return draft;
  if (authMethod === 'oauth') return { ...draft, auth_method: 'oauth' };
  return {
    ...draft,
    auth_method: 'api_key',
    api_key: { edit: 'replace', mode: 'value', value: '', env_var: '' },
  };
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
  const authority = value
    .replace(/^[A-Za-z][A-Za-z0-9+.-]*:\/\//, '')
    .split(/[/?#]/, 1)[0];
  const validProtocol = url.protocol === 'http:' || url.protocol === 'https:';
  if (
    !validProtocol ||
    !url.hostname ||
    url.username ||
    url.password ||
    authority.includes('@') ||
    value.includes('?') ||
    value.includes('#') ||
    url.search ||
    url.hash
  ) {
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
  auth_method: ProviderAuthMethod;
  base_url: string;
  auto_discover: boolean;
  header_timeout_sec: number;
  chunk_idle_timeout_sec: number;
  api_key: SecretWrite | null;
}

function providerFieldsFromDraft(
  draft: ProviderDraft,
  isEdit: boolean,
  nameRequired: boolean,
): { errors: FieldErrors; fields: ProviderFields | null } {
  const errors: FieldErrors = {};
  const name = isEdit ? draft.name : draft.name.trim();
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
  if (draft.type !== 'openai' && draft.type !== 'opencode-go') {
    errors.type = 'Choose a provider type.';
  }
  if (draft.auth_method !== 'api_key' && draft.auth_method !== 'oauth') {
    errors.auth_method = 'Choose an authentication method.';
  } else if (draft.type === 'openai' && draft.auth_method !== 'api_key') {
    errors.auth_method = 'OpenAI-compatible providers require API key authentication.';
  } else if (draft.auth_method === 'oauth' && draft.type !== 'opencode-go') {
    errors.auth_method = 'OpenCode account sign-in is only available for opencode-go providers.';
  }
  if (draft.auth_method === 'oauth') {
    const base = draft.base_url.trim().replace(/\/+$/, '');
    if (base && base !== OAUTH_BASE_URL) errors.base_url = OAUTH_BASE_URL_ERROR;
  } else {
    const urlError = baseUrlError(draft.type, draft.base_url);
    if (urlError) errors.base_url = urlError;
  }
  const header = parseOptionalNonNegativeInteger(draft.header_timeout_sec);
  if (header === null || header > MAX_TIMEOUT_SEC) {
    errors.header_timeout_sec =
      header === null
        ? 'Enter a whole number of seconds, 0 or greater.'
        : `Enter a whole number of seconds up to ${MAX_TIMEOUT_SEC}.`;
  }
  const idle = parseOptionalNonNegativeInteger(draft.chunk_idle_timeout_sec);
  if (idle === null || idle > MAX_TIMEOUT_SEC) {
    errors.chunk_idle_timeout_sec =
      idle === null
        ? 'Enter a whole number of seconds, 0 or greater.'
        : `Enter a whole number of seconds up to ${MAX_TIMEOUT_SEC}.`;
  }
  let apiKey: SecretWrite | null = null;
  if (draft.auth_method === 'api_key') {
    const secret = secretWriteForDraft(draft.api_key, isEdit);
    if (!secret.ok) errors.api_key = secret.error ?? 'Enter a valid API key.';
    else if (secret.value) apiKey = secret.value;
  }
  const apiKeyMissing = draft.auth_method === 'api_key' && apiKey === null;
  if (Object.keys(errors).length > 0 || header === null || idle === null || apiKeyMissing) {
    return { errors, fields: null };
  }
  return {
    errors,
    fields: {
      ...(name ? { name } : {}),
      type: draft.type,
      auth_method: draft.auth_method,
      base_url: draft.base_url.trim(),
      auto_discover: draft.auto_discover,
      header_timeout_sec: header,
      chunk_idle_timeout_sec: idle,
      api_key: apiKey,
    },
  };
}

function providerCreateBody(draft: ProviderDraft): DraftResult<ProviderCreateBody> {
  const { errors, fields } = providerFieldsFromDraft(draft, false, true);
  if (!fields || !fields.name) return { ok: false, errors };
  return { ok: true, body: { name: fields.name, ...fields } };
}

function providerUpdateBody(draft: ProviderDraft): DraftResult<ProviderUpdateBody> {
  const { errors, fields } = providerFieldsFromDraft(draft, true, false);
  if (!fields) return { ok: false, errors };
  return {
    ok: true,
    body: {
      type: fields.type,
      auth_method: fields.auth_method,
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

type ProviderWrite =
  | { kind: 'create'; body: ProviderCreateBody }
  | { kind: 'update'; name: string; body: ProviderUpdateBody };

export function providerDraftWrite(
  draft: ProviderDraft,
  existingName: string | null,
): DraftResult<ProviderWrite> {
  if (existingName === null) {
    const created = providerCreateBody(draft);
    if (!created.ok) return created;
    return { ok: true, body: { kind: 'create', body: created.body } };
  }
  const updated = providerUpdateBody(draft);
  if (!updated.ok) return updated;
  return { ok: true, body: { kind: 'update', name: existingName, body: updated.body } };
}

export function submitProviderWrite(
  actions: Pick<SettingsActions, 'createProvider' | 'updateProvider'>,
  write: ProviderWrite,
  baseRevision: number,
): Promise<SettingsMutationResult> {
  return write.kind === 'create'
    ? actions.createProvider(write.body, baseRevision)
    : actions.updateProvider(write.name, write.body, baseRevision);
}

function normalizedProviderDraft(draft: ProviderDraft): Record<string, unknown> {
  const ignoringKey = draft.auth_method === 'oauth' || draft.api_key.edit === 'keep';
  return {
    name: draft.name.trim(),
    type: draft.type,
    auth_method: draft.auth_method,
    base_url: draft.base_url.trim(),
    auto_discover: draft.auto_discover,
    header_timeout_sec: draft.header_timeout_sec.trim(),
    chunk_idle_timeout_sec: draft.chunk_idle_timeout_sec.trim(),
    api_key_mode: ignoringKey ? '' : draft.api_key.mode,
    api_key_value: ignoringKey ? '' : draft.api_key.value.trim(),
    api_key_env: ignoringKey ? '' : draft.api_key.env_var.trim(),
  };
}

export function isProviderDraftDirty(draft: ProviderDraft, provider: ProviderSettings | null): boolean {
  if (!provider) {
    return draftFieldsDiffer(
      normalizedProviderDraft(emptyProviderDraft()),
      normalizedProviderDraft(draft),
    );
  }
  const changed = draftFieldsDiffer(
    normalizedProviderDraft(providerDraftFromProvider(provider)),
    normalizedProviderDraft(draft),
  );
  if (changed) return true;
  return draft.auth_method !== 'oauth' && draft.api_key.edit !== 'keep';
}
