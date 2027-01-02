import type {
  ModelAliasSettings,
  ModelCreateBody,
  ModelUpdateBody,
  SettingsMutationResult,
} from './settingsTypes.ts';
import type {
  DraftResult,
  FieldErrors,
  ModelAliasDraft,
  SettingsActions,
} from './settingsDrafts.ts';
import { draftFieldsDiffer } from './settingsForm.ts';
import { parseInteger } from './settingsNumbers.ts';
import { validateSettingsName } from './settingsSecrets.ts';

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

function isDirectModelKey(value: string): boolean {
  const slash = value.indexOf('/');
  if (slash <= 0) return false;
  const provider = value.slice(0, slash);
  const modelId = value.slice(slash + 1);
  if (!modelId) return false;
  if (provider !== provider.trim() || modelId !== modelId.trim()) return false;
  return validateSettingsName(provider, 'Provider') === null;
}

function validateModelAliasKey(value: string): string | null {
  const aliasError = validateSettingsName(value, 'Alias');
  if (aliasError === null || isDirectModelKey(value)) return null;
  return aliasError;
}

function modelAliasFields(
  draft: ModelAliasDraft,
  isEdit: boolean,
): { errors: FieldErrors; fields: ModelCreateBody | null } {
  const errors: FieldErrors = {};
  const alias = draft.alias.trim();
  if (!isEdit) {
    if (!alias) errors.alias = 'Alias is required.';
    else {
      const aliasError = validateModelAliasKey(alias);
      if (aliasError) errors.alias = aliasError;
    }
  }
  const provider = draft.provider;
  if (!provider) errors.provider = 'Choose a provider.';
  else {
    const providerError = validateSettingsName(provider, 'Provider');
    if (providerError) errors.provider = providerError;
  }
  const model = draft.model.trim();
  if (!model) errors.model = 'Model ID is required.';
  const rawContext = draft.context_window.trim();
  let contextWindow = 0;
  if (rawContext) {
    const parsed = parseInteger(rawContext);
    if (parsed === null || parsed < 0) {
      errors.context_window = 'Enter a whole number, 0 or greater, or leave blank for Auto.';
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

function modelAliasCreateBody(draft: ModelAliasDraft): DraftResult<ModelCreateBody> {
  const { errors, fields } = modelAliasFields(draft, false);
  if (!fields) return { ok: false, errors };
  return { ok: true, body: fields };
}

function modelAliasUpdateBody(draft: ModelAliasDraft): DraftResult<ModelUpdateBody> {
  const { errors, fields } = modelAliasFields(draft, true);
  if (!fields) return { ok: false, errors };
  return {
    ok: true,
    body: {
      provider: fields.provider,
      model: fields.model,
      name: fields.name,
      context_window: fields.context_window,
    },
  };
}

type ModelAliasWrite =
  | { kind: 'create'; body: ModelCreateBody }
  | { kind: 'update'; alias: string; body: ModelUpdateBody };

export function modelAliasWriteFromDraft(
  draft: ModelAliasDraft,
  existingAlias: string | null,
  models: readonly ModelAliasSettings[],
): DraftResult<ModelAliasWrite> {
  if (existingAlias !== null) {
    const updated = modelAliasUpdateBody(draft);
    if (!updated.ok) return updated;
    return { ok: true, body: { kind: 'update', alias: existingAlias, body: updated.body } };
  }
  const created = modelAliasCreateBody(draft);
  if (!created.ok) {
    const errors: FieldErrors = { ...created.errors };
    const trimmedAlias = draft.alias.trim();
    if (!errors.alias && models.some((item) => item.alias === trimmedAlias)) {
      errors.alias = 'A model alias with this name already exists.';
    }
    return { ok: false, errors };
  }
  const trimmedAlias = draft.alias.trim();
  if (models.some((item) => item.alias === trimmedAlias)) {
    return {
      ok: false,
      errors: { alias: 'A model alias with this name already exists.' },
    };
  }
  return { ok: true, body: { kind: 'create', body: created.body } };
}

export function submitModelWrite(
  actions: Pick<SettingsActions, 'createModel' | 'updateModel'>,
  write: ModelAliasWrite,
  baseRevision: number,
): Promise<SettingsMutationResult> {
  return write.kind === 'create'
    ? actions.createModel(write.body, baseRevision)
    : actions.updateModel(write.alias, write.body, baseRevision);
}

function normalizedModelAliasDraft(draft: ModelAliasDraft): Record<string, string> {
  return {
    alias: draft.alias.trim(),
    name: draft.name.trim(),
    provider: draft.provider,
    model: draft.model.trim(),
    context_window: draft.context_window.trim(),
  };
}

export function isModelAliasDraftDirty(
  draft: ModelAliasDraft,
  model: ModelAliasSettings | null,
  defaultProvider = '',
): boolean {
  const baseline = model ? modelAliasDraftFromAlias(model) : emptyModelAliasDraft(defaultProvider);
  return draftFieldsDiffer(normalizedModelAliasDraft(draft), normalizedModelAliasDraft(baseline));
}
