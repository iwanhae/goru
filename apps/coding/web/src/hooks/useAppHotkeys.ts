import { useEffect, useRef } from 'react';

interface AppHotkeysOptions {
  streaming: boolean;
  sessionId: string | null;
  cancel: (sessionId: string | null) => Promise<void>;
  settingsOpen: boolean;
  onToggleTools: () => void;
  onToggleSidebar: () => void;
}

export function useAppHotkeys(options: AppHotkeysOptions): void {
  const latest = useRef(options);
  latest.current = options;

  useEffect(() => {
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      const current = latest.current;
      const mod = (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey;
      if (current.settingsOpen) {
        if (mod) {
          const key = e.key.toLowerCase();
          if (key === 'o' || key === 'b') e.preventDefault();
        }
        return;
      }
      if (e.key === 'Escape' && current.streaming) {
        e.preventDefault();
        void current.cancel(current.sessionId);
        return;
      }
      if (!mod) return;
      const key = e.key.toLowerCase();
      if (key === 'o') {
        e.preventDefault();
        current.onToggleTools();
      } else if (key === 'b') {
        e.preventDefault();
        current.onToggleSidebar();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);
}
