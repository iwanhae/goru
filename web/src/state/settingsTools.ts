import type { ToolsSettings, ToolsUpdateBody } from './types.ts';
import type { DraftResult, FieldErrors, ToolsDraft } from './settingsDrafts.ts';

function parseInteger(raw: string): number | null {
  const value = raw.trim();
  if (!/^-?\d+$/.test(value)) return null;
  const parsed = Number(value);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

export function toolsDraftFromSettings(tools: ToolsSettings): ToolsDraft {
  return {
    default_timeout_sec: String(tools.shell.default_timeout_sec),
    max_timeout_sec: String(tools.shell.max_timeout_sec),
    spill_retention_days: String(tools.shell.spill_retention_days),
  };
}

export function toolsUpdateBody(draft: ToolsDraft, baseRevision: number): DraftResult<ToolsUpdateBody> {
  const errors: FieldErrors = {};
  const defaults = parseInteger(draft.default_timeout_sec);
  if (defaults === null || defaults < 1) {
    errors['tools.shell.default_timeout_sec'] = 'Enter a whole number, 1 or greater.';
  }
  const max = parseInteger(draft.max_timeout_sec);
  if (max === null || max < 1) {
    errors['tools.shell.max_timeout_sec'] = 'Enter a whole number, 1 or greater.';
  } else if (defaults !== null && defaults >= 1 && max < defaults) {
    errors['tools.shell.default_timeout_sec'] =
      'Default timeout must be less than or equal to the maximum timeout.';
  }
  const days = parseInteger(draft.spill_retention_days);
  if (days === null || days < 1) {
    errors['tools.shell.spill_retention_days'] = 'Enter a whole number, 1 or greater.';
  }
  if (Object.keys(errors).length > 0 || defaults === null || max === null || days === null) {
    return { ok: false, errors };
  }
  return {
    ok: true,
    body: {
      base_revision: baseRevision,
      shell: {
        default_timeout_sec: defaults,
        max_timeout_sec: max,
        spill_retention_days: days,
      },
    },
  };
}

export function isToolsDraftDirty(draft: ToolsDraft, tools: ToolsSettings): boolean {
  const baseline = toolsDraftFromSettings(tools);
  return (
    draft.default_timeout_sec.trim() !== baseline.default_timeout_sec ||
    draft.max_timeout_sec.trim() !== baseline.max_timeout_sec ||
    draft.spill_retention_days.trim() !== baseline.spill_retention_days
  );
}
