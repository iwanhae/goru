import type {
  DraftResult,
  FieldErrors,
  FormFeedback,
} from './settingsDrafts.ts';
import type {
  SettingsMutationFailure,
  SettingsMutationResult,
} from './settingsTypes.ts';

export type FormStatus = 'idle' | 'dirty' | 'saving' | 'saved' | 'error';

interface FormGuard {
  pending: boolean;
  stale: boolean;
  canMutate: boolean;
}

export function emptyFormFeedback(): FormFeedback {
  return { fieldErrors: {}, serverError: null, saved: false };
}

export function validationFeedback(errors: FieldErrors): FormFeedback {
  return { fieldErrors: { ...errors }, serverError: null, saved: false };
}

export function serverFailureFeedback(failure: SettingsMutationFailure): FormFeedback {
  return { fieldErrors: {}, serverError: failure, saved: false };
}

function withServerError(
  feedback: FormFeedback,
  failure: SettingsMutationFailure | null,
): FormFeedback {
  return { ...feedback, serverError: failure, saved: failure ? false : feedback.saved };
}

export function serverErrorUpdate(
  failure: SettingsMutationFailure | null,
): (feedback: FormFeedback) => FormFeedback {
  return (feedback) => withServerError(feedback, failure);
}

export function savedFeedback(): FormFeedback {
  return { fieldErrors: {}, serverError: null, saved: true };
}

export function fieldError(feedback: FormFeedback, field: string): string | undefined {
  return (
    feedback.fieldErrors[field] ??
    (feedback.serverError?.field === field ? feedback.serverError.message : undefined)
  );
}

export function formStatus(
  feedback: FormFeedback,
  dirty: boolean,
  saving: boolean,
): FormStatus {
  if (saving) return 'saving';
  if (feedback.serverError) return 'error';
  if (dirty) return 'dirty';
  if (feedback.saved) return 'saved';
  return 'idle';
}

export function canSubmitSettingsForm(guard: FormGuard): boolean {
  return !guard.pending && !guard.stale && guard.canMutate;
}

export function draftFieldsDiffer(
  initial: Record<string, unknown>,
  current: Record<string, unknown>,
): boolean {
  return Object.keys(initial).some((key) => initial[key] !== current[key]);
}

interface SettingsSubmitOptions<TDraft, TBody> {
  draft: TDraft;
  guard: FormGuard;
  validate: (draft: TDraft) => DraftResult<TBody>;
  submit: (body: TBody) => Promise<SettingsMutationResult>;
}

type SettingsSubmitOutcome =
  | { kind: 'blocked' }
  | { kind: 'invalid'; errors: FieldErrors; feedback: FormFeedback }
  | { kind: 'failed'; failure: SettingsMutationFailure; feedback: FormFeedback }
  | { kind: 'saved'; feedback: FormFeedback };

export async function submitSettingsForm<TDraft, TBody>(
  options: SettingsSubmitOptions<TDraft, TBody>,
): Promise<SettingsSubmitOutcome> {
  if (!canSubmitSettingsForm(options.guard)) return { kind: 'blocked' };
  const result = options.validate(options.draft);
  if (!result.ok) {
    return { kind: 'invalid', errors: result.errors, feedback: validationFeedback(result.errors) };
  }
  const outcome = await options.submit(result.body);
  if (!outcome.ok) {
    return {
      kind: 'failed',
      failure: outcome.failure,
      feedback: serverFailureFeedback(outcome.failure),
    };
  }
  return { kind: 'saved', feedback: savedFeedback() };
}
