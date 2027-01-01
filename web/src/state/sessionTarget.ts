import type { Config } from './types.ts';

export interface SessionTarget {
  sessionId: string | null;
  model: string;
}


export function effectiveSessionModel(
  shownModel: string,
  defaultModel: string | null | undefined,
): string {
  return shownModel || defaultModel || '';
}

export function sessionTargetFor(
  sessionId: string | null,
  shownModel: string,
  config: Config | null,
): SessionTarget {
  return {
    sessionId,
    model: effectiveSessionModel(shownModel, config?.default_model),
  };
}

export function sameSessionTarget(a: SessionTarget, b: SessionTarget): boolean {
  return a.sessionId === b.sessionId && a.model === b.model;
}
