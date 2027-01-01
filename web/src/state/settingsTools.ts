import type { ToolsSettings, ToolsUpdateBody } from './settingsTypes.ts';
import type { DraftResult, FieldErrors, ToolsDraft } from './settingsDrafts.ts';
import { draftFieldsDiffer } from './settingsForm.ts';
import { MAX_SPILL_RETENTION_DAYS, MAX_TIMEOUT_SEC, requireInteger } from './settingsNumbers.ts';

export function toolsDraftFromSettings(tools: ToolsSettings): ToolsDraft {
  return {
    default_timeout_sec: String(tools.shell.default_timeout_sec),
    max_timeout_sec: String(tools.shell.max_timeout_sec),
    spill_retention_days: String(tools.shell.spill_retention_days),
  };
}

export function toolsUpdateBody(draft: ToolsDraft): DraftResult<ToolsUpdateBody> {
  const errors: FieldErrors = {};
  const defaults = requireInteger(
    errors,
    'tools.shell.default_timeout_sec',
    draft.default_timeout_sec,
    1,
    'Enter a whole number, 1 or greater.',
    MAX_TIMEOUT_SEC,
    `Enter a whole number from 1 to ${MAX_TIMEOUT_SEC}.`,
  );
  const max = requireInteger(
    errors,
    'tools.shell.max_timeout_sec',
    draft.max_timeout_sec,
    1,
    'Enter a whole number, 1 or greater.',
    MAX_TIMEOUT_SEC,
    `Enter a whole number from 1 to ${MAX_TIMEOUT_SEC}.`,
  );
  if (defaults !== null && max !== null && max < defaults) {
    errors['tools.shell.default_timeout_sec'] =
      'Default timeout must be less than or equal to the maximum timeout.';
  }
  const days = requireInteger(
    errors,
    'tools.shell.spill_retention_days',
    draft.spill_retention_days,
    1,
    'Enter a whole number, 1 or greater.',
    MAX_SPILL_RETENTION_DAYS,
    `Enter a whole number from 1 to ${MAX_SPILL_RETENTION_DAYS}.`,
  );
  if (Object.keys(errors).length > 0 || defaults === null || max === null || days === null) {
    return { ok: false, errors };
  }
  return {
    ok: true,
    body: {
      shell: {
        default_timeout_sec: defaults,
        max_timeout_sec: max,
        spill_retention_days: days,
      },
    },
  };
}

function normalizedToolsDraft(draft: ToolsDraft): Record<string, string> {
  return {
    default_timeout_sec: draft.default_timeout_sec.trim(),
    max_timeout_sec: draft.max_timeout_sec.trim(),
    spill_retention_days: draft.spill_retention_days.trim(),
  };
}

export function isToolsDraftDirty(draft: ToolsDraft, tools: ToolsSettings): boolean {
  return draftFieldsDiffer(
    normalizedToolsDraft(draft),
    normalizedToolsDraft(toolsDraftFromSettings(tools)),
  );
}
