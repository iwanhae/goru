import type { SettingsMutationFailure } from './settingsTypes.ts';

export type ProviderTestFailureRoute =
  | { kind: 'field'; field: string; message: string }
  | { kind: 'message'; message: string };

export function routeProviderTestFailure(
  failure: SettingsMutationFailure,
  fieldIds: Record<string, string>,
): ProviderTestFailureRoute {
  if (failure.field && Object.prototype.hasOwnProperty.call(fieldIds, failure.field)) {
    return { kind: 'field', field: failure.field, message: failure.message };
  }
  return { kind: 'message', message: failure.message };
}
