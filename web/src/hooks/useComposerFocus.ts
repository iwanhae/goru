import { useCallback, useEffect, useRef, useState, type RefObject } from 'react';
import { composerFocusDecision } from '../state/composerFocus';

interface UseComposerFocusOptions {
  locked: boolean;
  dialogOpen: boolean;
  textareaRef: RefObject<HTMLTextAreaElement | null>;
}

export function useComposerFocus({
  locked,
  dialogOpen,
  textareaRef,
}: UseComposerFocusOptions) {
  const [scrollResetKey, setScrollResetKey] = useState(0);
  const [focusRequest, setFocusRequest] = useState(1);
  const consumedFocusRef = useRef(0);
  const focusTimerRef = useRef<number | undefined>(undefined);
  const mountedRef = useRef(true);
  const latestRef = useRef({ textareaRef });
  latestRef.current = { textareaRef };

  const resetScroll = useCallback(() => setScrollResetKey((count) => count + 1), []);
  const requestFocus = useCallback(() => setFocusRequest((count) => count + 1), []);

  useEffect(() => {
    const active = document.activeElement;
    const decision = composerFocusDecision({
      request: focusRequest,
      consumed: consumedFocusRef.current,
      locked,
      dialogOpen,
      activeInDialog: active instanceof HTMLElement && Boolean(active.closest('dialog')),
    });
    if (decision !== 'focus') return;
    consumedFocusRef.current = focusRequest;
    latestRef.current.textareaRef.current?.focus();
  }, [focusRequest, locked, dialogOpen]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      window.clearTimeout(focusTimerRef.current);
    };
  }, []);

  const finishTurnFocus = useCallback(() => {
    if (!mountedRef.current) return;
    window.clearTimeout(focusTimerRef.current);
    focusTimerRef.current = window.setTimeout(() => {
      focusTimerRef.current = undefined;
      const target = latestRef.current.textareaRef.current;
      if (!target) return;
      const active = document.activeElement;
      if (
        active &&
        active !== document.body &&
        active !== document.documentElement &&
        active !== target
      ) {
        return;
      }
      target.focus();
    }, 0);
  }, []);

  return { scrollResetKey, resetScroll, requestFocus, finishTurnFocus };
}
