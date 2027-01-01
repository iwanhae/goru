import type { AgentSettings, AgentUpdateBody } from './settingsTypes.ts';
import type { AgentDraft, DraftResult, FieldErrors, ModelRefDraft } from './settingsDrafts.ts';
import { draftFieldsDiffer } from './settingsForm.ts';
import { requireInteger } from './settingsNumbers.ts';

export const CUSTOM_MODEL_REF = '__custom__';

function modelRefValue(field: ModelRefDraft): string {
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

export function agentUpdateBody(draft: AgentDraft): DraftResult<AgentUpdateBody> {
  const errors: FieldErrors = {};
  const defaultModel = modelRefError(draft.default_model, 'agent.default_model', errors);
  const maxSteps = requireInteger(
    errors,
    'agent.max_steps',
    draft.max_steps,
    0,
    'Enter a whole number, 0 or greater.',
  );
  const maxDepth = requireInteger(
    errors,
    'agent.subagents.max_depth',
    draft.subagents.max_depth,
    1,
    'Enter a whole number, 1 or greater.',
  );
  const reserve = requireInteger(
    errors,
    'agent.compaction.reserve_tokens',
    draft.compaction.reserve_tokens,
    1,
    'Enter a whole number, 1 or greater.',
  );
  const keep = requireInteger(
    errors,
    'agent.compaction.keep_recent_tokens',
    draft.compaction.keep_recent_tokens,
    1,
    'Enter a whole number, 1 or greater.',
  );
  const compactionModel = modelRefError(
    draft.compaction.model,
    'agent.compaction.model',
    errors,
  );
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

function normalizedAgentDraft(draft: AgentDraft): Record<string, string> {
  return {
    default_model: modelRefValue(draft.default_model),
    max_steps: draft.max_steps.trim(),
    system_prompt: draft.system_prompt,
    append_system_prompt: draft.append_system_prompt,
    compaction_enabled: String(draft.compaction.enabled),
    reserve_tokens: draft.compaction.reserve_tokens.trim(),
    keep_recent_tokens: draft.compaction.keep_recent_tokens.trim(),
    compaction_model: modelRefValue(draft.compaction.model),
    max_depth: draft.subagents.max_depth.trim(),
  };
}

export function isAgentDraftDirty(draft: AgentDraft, agent: AgentSettings): boolean {
  return draftFieldsDiffer(
    normalizedAgentDraft(draft),
    normalizedAgentDraft(agentDraftFromSettings(agent)),
  );
}
