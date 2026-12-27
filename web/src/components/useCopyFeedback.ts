import { useEffect, useRef, useState } from 'react';

const COPY_FEEDBACK_MS = 1500;

export function useCopyFeedback(): { copied: boolean; copy: (text: string) => Promise<void> } {
  const [copied, setCopied] = useState(false);
  const resetTimerRef = useRef<number | undefined>(undefined);

  const copy = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      window.clearTimeout(resetTimerRef.current);
      resetTimerRef.current = window.setTimeout(() => setCopied(false), COPY_FEEDBACK_MS);
    } catch {
      return;
    }
  };

  useEffect(() => () => window.clearTimeout(resetTimerRef.current), []);

  return { copied, copy };
}
