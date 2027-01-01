export type ComposerFocusDecision = 'focus' | 'wait' | 'done';

export interface ComposerFocusCheck {
  request: number;
  consumed: number;
  locked: boolean;
  dialogOpen: boolean;
  activeInDialog: boolean;
}

export function composerFocusDecision({
  request,
  consumed,
  locked,
  dialogOpen,
  activeInDialog,
}: ComposerFocusCheck): ComposerFocusDecision {
  if (request <= consumed) return 'done';
  if (locked || dialogOpen || activeInDialog) return 'wait';
  return 'focus';
}
