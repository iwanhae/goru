import type { FieldErrors } from './settingsDrafts.ts';

export function parseInteger(raw: string): number | null {
  const value = raw.trim();
  if (!/^-?\d+$/.test(value)) return null;
  const parsed = Number(value);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

export function parseOptionalNonNegativeInteger(raw: string): number | null {
  const value = raw.trim();
  if (!value) return 0;
  if (!/^\d+$/.test(value)) return null;
  const parsed = Number(value);
  return Number.isSafeInteger(parsed) && parsed >= 0 ? parsed : null;
}

export function requireInteger(
  errors: FieldErrors,
  key: string,
  raw: string,
  min: number,
  message: string,
  max?: number,
  maxMessage?: string,
): number | null {
  const parsed = parseInteger(raw);
  if (parsed === null || parsed < min) {
    errors[key] = message;
    return null;
  }
  if (max !== undefined && parsed > max) {
    errors[key] = maxMessage ?? message;
    return null;
  }
  return parsed;
}

export const MAX_TIMEOUT_SEC = 9223372036;
export const MAX_SPILL_RETENTION_DAYS = 106751;
