import type { ModelAliasSettings, ModelCreateBody, ModelUpdateBody } from './types.ts';
import type { DraftResult, FieldErrors, ModelAliasDraft } from './settingsDrafts.ts';
import { validateSettingsName } from './settingsSecrets.ts';

function parseInteger(raw: string): number | null {
  const value = raw.trim();
  if (!/^-?\d+$/.test(value)) return null;
  const parsed = Number(value);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

export function modelAliasDraftFromAlias(model: ModelAliasSettings): ModelAliasDraft {
  return {
    alias: model.alias,
    name: model.name,
    provider: model.provider,
    model: model.model,
    context_window: model.context_window > 0 ? String(model.context_window) : '',
  };
}

export function emptyModelAliasDraft(provider: string): ModelAliasDraft {
  return { alias: '', name: '', provider, model: '', context_window: '' };
}

function modelAliasFields(
  draft: ModelAliasDraft,
  isEdit: boolean,
): { errors: FieldErrors; fields: Omit<ModelCreateBody, 'base_revision'> | null } {
  const errors: FieldErrors = {};
  const alias = draft.alias.trim();
  if (!isEdit) {
    if (!alias) errors.alias = 'Alias is required.';
    else {
      const aliasError = validateSettingsName(alias, 'Alias');
      if (aliasError) errors.alias = aliasError;
    }
  }
  const provider = draft.provider;
  if (!provider) errors.provider = 'Choose a provider.';
  const model = draft.model.trim();
  if (!model) errors.model = 'Model ID is required.';
  const rawContext = draft.context_window.trim();
  let contextWindow = 0;
  if (rawContext) {
    const parsed = parseInteger(rawContext);
    if (parsed === null || parsed <= 0) {
      errors.context_window = 'Enter a positive whole number, or leave blank for Auto.';
    } else {
      contextWindow = parsed;
    }
  }
  if (Object.keys(errors).length > 0) return { errors, fields: null };
  return {
    errors,
    fields: { alias, name: draft.name.trim(), provider, model, context_window: contextWindow },
  };
}

export function modelAliasCreateBody(
  draft: ModelAliasDraft,
  baseRevision: number,
): DraftResult<ModelCreateBody> {
  const { errors, fields } = modelAliasFields(draft, false);
  if (!fields) return { ok: false, errors };
  return { ok: true, body: { base_revision: baseRevision, ...fields } };
}

export function modelAliasUpdateBody(
  draft: ModelAliasDraft,
  baseRevision: number,
): DraftResult<ModelUpdateBody> {
  const { errors, fields } = modelAliasFields(draft, true);
  if (!fields) return { ok: false, errors };
  return {
    ok: true,
    body: {
      base_revision: baseRevision,
      provider: fields.provider,
      model: fields.model,
      name: fields.name,
      context_window: fields.context_window,
    },
  };
}

export function isModelAliasDraftDirty(
  draft: ModelAliasDraft,
  model: ModelAliasSettings | null,
  defaultProvider = '',
): boolean {
  const baseline = model ? modelAliasDraftFromAlias(model) : emptyModelAliasDraft(defaultProvider);
  const compare = (value: ModelAliasDraft) => [
    value.alias.trim(),
    value.name.trim(),
    value.provider,
    value.model.trim(),
    value.context_window.trim(),
  ];
  const initial = compare(baseline);
  return compare(draft).some((value, index) => value !== initial[index]);
}
