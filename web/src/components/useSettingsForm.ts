import { type FormEvent } from 'react';
import {
  canSubmitSettingsForm,
  emptyFormFeedback,
  fieldError,
  formStatus,
  submitSettingsForm,
  validationFeedback,
  withServerError,
} from '../state/settingsForm';
import type {
  DraftResult,
  FieldErrors,
  FormFeedback,
} from '../state/settingsDrafts';
import type {
  SettingsMutationFailure,
  SettingsMutationResult,
} from '../state/settingsTypes';
import { focusFirstInvalidField } from './SettingsFooter';

interface SettingsFormOptions<TDraft, TBody> {
  draft: TDraft;
  feedback: FormFeedback;
  dirty: boolean;
  saving: boolean;
  pending: boolean;
  stale: boolean;
  canMutate: boolean;
  revision: number;
  validate: (draft: TDraft) => DraftResult<TBody>;
  submit: (body: TBody, revision: number) => Promise<SettingsMutationResult>;
  fieldIds: (draft: TDraft) => Record<string, string>;
  changeDraft: (draft: TDraft) => void;
  changeFeedback: (feedback: FormFeedback) => void;
  discard: () => void;
  onSaved?: () => void;
}

export function useSettingsForm<TDraft, TBody>(options: SettingsFormOptions<TDraft, TBody>) {
  const { draft, feedback } = options;
  const status = formStatus(feedback, options.dirty, options.saving);

  const errorFor = (field: string) => fieldError(feedback, field);

  const updateDraft = (next: TDraft) => options.changeDraft(next);

  const discardChanges = () => options.discard();

  const reportFieldErrors = (errors: FieldErrors) => {
    options.changeFeedback(validationFeedback(errors));
    focusFirstInvalidField(errors, options.fieldIds(draft));
  };

  const setServerError = (failure: SettingsMutationFailure | null) => {
    options.changeFeedback(withServerError(feedback, failure));
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    const guard = {
      pending: options.pending,
      stale: options.stale,
      canMutate: options.canMutate,
    };
    if (!canSubmitSettingsForm(guard)) return;
    options.changeFeedback(emptyFormFeedback());
    const outcome = await submitSettingsForm({
      draft,
      guard,
      validate: options.validate,
      submit: (body) => options.submit(body, options.revision),
    });
    if (outcome.kind === 'blocked') return;
    options.changeFeedback(outcome.feedback);
    if (outcome.kind === 'invalid') {
      focusFirstInvalidField(outcome.errors, options.fieldIds(draft));
      return;
    }
    if (outcome.kind === 'saved') options.onSaved?.();
  };

  return {
    status,
    errorFor,
    updateDraft,
    discardChanges,
    reportFieldErrors,
    setServerError,
    handleSubmit,
  };
}
