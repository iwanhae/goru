import type { AgentSettings, AgentUpdateBody } from './types.ts';
import type { AgentDraft, DraftResult, FieldErrors, ModelRefDraft } from './settingsDrafts.ts';

export const CUSTOM_MODEL_REF = '__custom__';

function parseInteger(raw: string): number | null {
  const value = raw.trim();
  if (!/^-?\d+$/.test(value)) return null;
  const parsed = Number(value);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

export function modelRefValue(field: ModelRefDraft): string {
  return field.select === CUSTOM_MODEL_REF ? field.custom.trim() : field.select;
}

export function agentDraftFromSettings(agent: AgentSettings): AgentDraft {
  return {
    default_model: { select: agent.default_model, custom: '' },
    max_steps: String(agent.max_steps),
    system_prompt: agent.system_prompt,
    append_system_prompt: agent.append_system_prompt,
    compaction: {
      enabled: agent.compaction.enabled,
      reserve_tokens: String(agent.compaction.reserve_tokens),
      keep_recent_tokens: String(agent.compaction.keep_recent_tokens),
      model: { select: agent.compaction.model, custom: '' },
    },
    subagents: {
      max_depth: String(agent.subagents.max_depth),
    },
  };
}

function modelRefError(field: ModelRefDraft, key: string, errors: FieldErrors): string {
  const value = modelRefValue(field);
  if (field.select === CUSTOM_MODEL_REF && !value) {
    errors[key] = 'Enter a model reference or choose an option.';
  }
  return value;
}

export function agentUpdateBody(draft: AgentDraft, baseRevision: number): DraftResult<AgentUpdateBody> {
  const errors: FieldErrors = {};
  const defaultModel = modelRefError(draft.default_model, 'agent.default_model', errors);
  const maxSteps = parseInteger(draft.max_steps);
  if (maxSteps === null || maxSteps < 0) {
    errors['agent.max_steps'] = 'Enter a whole number, 0 or greater.';
  }
  const reserve = parseInteger(draft.compaction.reserve_tokens);
  if (reserve === null || reserve < 1) {
    errors['agent.compaction.reserve_tokens'] = 'Enter a whole number, 1 or greater.';
  }
  const keep = parseInteger(draft.compaction.keep_recent_tokens);
  if (keep === null || keep < 1) {
    errors['agent.compaction.keep_recent_tokens'] = 'Enter a whole number, 1 or greater.';
  }
  const compactionModel = modelRefError(draft.compaction.model, 'agent.compaction.model', errors);
  const maxDepth = parseInteger(draft.subagents.max_depth);
  if (maxDepth === null || maxDepth < 1) {
    errors['agent.subagents.max_depth'] = 'Enter a whole number, 1 or greater.';
  }
  if (
    Object.keys(errors).length > 0 ||
    maxSteps === null ||
    reserve === null ||
    keep === null ||
    maxDepth === null
  ) {
    return { ok: false, errors };
  }
  return {
    ok: true,
    body: {
      base_revision: baseRevision,
      default_model: defaultModel,
      max_steps: maxSteps,
      system_prompt: draft.system_prompt,
      append_system_prompt: draft.append_system_prompt,
      compaction: {
        enabled: draft.compaction.enabled,
        reserve_tokens: reserve,
        keep_recent_tokens: keep,
        model: compactionModel,
      },
      subagents: {
        max_depth: maxDepth,
      },
    },
  };
}

export function isAgentDraftDirty(draft: AgentDraft, agent: AgentSettings): boolean {
  const baseline = agentDraftFromSettings(agent);
  return (
    modelRefValue(draft.default_model) !== baseline.default_model.select ||
    draft.max_steps.trim() !== baseline.max_steps ||
    draft.system_prompt !== baseline.system_prompt ||
    draft.append_system_prompt !== baseline.append_system_prompt ||
    draft.compaction.enabled !== baseline.compaction.enabled ||
    draft.compaction.reserve_tokens.trim() !== baseline.compaction.reserve_tokens ||
    draft.compaction.keep_recent_tokens.trim() !== baseline.compaction.keep_recent_tokens ||
    modelRefValue(draft.compaction.model) !== baseline.compaction.model.select ||
    draft.subagents.max_depth.trim() !== baseline.subagents.max_depth
  );
}
