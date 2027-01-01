import { useState, type FormEvent } from 'react';
import {
  canSubmitSettingsForm,
  emptyFormFeedback,
  fieldError,
  formStatus,
  serverErrorUpdate,
  submitSettingsForm,
  validationFeedback,
} from '../state/settingsForm';
import type {
  DraftResult,
  FieldErrors,
  FormFeedback,
  FormFeedbackUpdate,
} from '../state/settingsDrafts';
import type {
  SettingsChangeKind,
  SettingsMutationResult,
  SettingsSection,
} from '../state/settingsTypes';
import { focusFirstInvalidField } from './SettingsFooter';
import type { FormFooterProps } from './SettingsFooter';
import { useSettingsContext } from './SettingsContext';

const CHANGE_KIND_BY_SECTION: Record<SettingsSection, SettingsChangeKind> = {
  providers: 'provider',
  models: 'model',
  agent: 'agent',
  tools: 'tools',
  server: 'server',
};

interface SettingsFormOptions<TDraft, TBody> {
  section: SettingsSection;
  draft: TDraft;
  feedback: FormFeedback;
  validate: (draft: TDraft) => DraftResult<TBody>;
  submit: (body: TBody, revision: number) => Promise<SettingsMutationResult>;
  fieldIds: (draft: TDraft) => Record<string, string>;
  changeDraft: (draft: TDraft) => void;
  changeFeedback: (update: FormFeedbackUpdate) => void;
  discard: () => void;
  onSaved?: () => void;
}

export function useSettingsForm<TDraft, TBody>(options: SettingsFormOptions<TDraft, TBody>) {
  const context = useSettingsContext();
  const { draft, feedback } = options;
  const dirty = context.dirty[options.section];
  const saving = context.pendingKind === CHANGE_KIND_BY_SECTION[options.section];
  const pending = context.pending;
  const stale = context.stale;
  const canMutate = context.canMutate;
  const revision = context.snapshot.revision;
  const status = formStatus(feedback, dirty, saving);

  const errorFor = (field: string) => fieldError(feedback, field);

  const updateDraft = (next: TDraft) => options.changeDraft(next);

  const discardChanges = () => options.discard();

  const reportFieldErrors = (errors: FieldErrors) => {
    options.changeFeedback(validationFeedback(errors));
    focusFirstInvalidField(errors, options.fieldIds(draft));
  };

  const setServerError = (failure: Parameters<typeof serverErrorUpdate>[0]) => {
    options.changeFeedback(serverErrorUpdate(failure));
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    const guard = { pending, stale, canMutate };
    if (!canSubmitSettingsForm(guard)) return;
    options.changeFeedback(emptyFormFeedback());
    const outcome = await submitSettingsForm({
      draft,
      guard,
      validate: options.validate,
      submit: (body) => options.submit(body, revision),
    });
    if (outcome.kind === 'blocked') return;
    options.changeFeedback(outcome.feedback);
    if (outcome.kind === 'invalid') {
      focusFirstInvalidField(outcome.errors, options.fieldIds(draft));
      return;
    }
    if (outcome.kind === 'saved') options.onSaved?.();
  };

  const footerProps: FormFooterProps = {
    status,
    error: feedback.serverError?.message,
    dirty,
    pending,
    canMutate,
    stale,
    saveLabel: 'Save changes',
    onDiscard: discardChanges,
  };

  return {
    status,
    errorFor,
    updateDraft,
    discardChanges,
    reportFieldErrors,
    setServerError,
    handleSubmit,
    pending,
    stale,
    canMutate,
    dirty,
    footerProps,
  };
}

interface SettingsLeaveConfirmOptions {
  pending: boolean;
  dirty: boolean;
  onCancel: () => void;
}

export function useSettingsLeaveConfirm(options: SettingsLeaveConfirmOptions) {
  const [leaveConfirm, setLeaveConfirm] = useState(false);
  const attemptCancel = () => {
    if (options.pending) return;
    if (options.dirty) {
      setLeaveConfirm(true);
      return;
    }
    options.onCancel();
  };
  const keepEditing = () => setLeaveConfirm(false);
  const discardAndLeave = () => {
    if (options.pending) return;
    setLeaveConfirm(false);
    options.onCancel();
  };
  return { leaveConfirm, attemptCancel, keepEditing, discardAndLeave };
}
