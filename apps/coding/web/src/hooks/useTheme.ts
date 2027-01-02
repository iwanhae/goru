import { useCallback, useEffect, useState } from 'react';
import { readThemeMode, writeThemeMode } from '../state/storage';
import type { ThemeMode } from '../state/types';

function applyResolvedTheme(mode: ThemeMode) {
  const prefersDark =
    window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  const resolved = mode === 'system' ? (prefersDark ? 'dark' : 'light') : mode;
  const root = document.documentElement;
  root.classList.remove('dark', 'light');
  root.classList.add(resolved);
  root.style.colorScheme = resolved;
}

export function useTheme() {
  const [themeMode, setThemeMode] = useState<ThemeMode>(readThemeMode);

  useEffect(() => {
    applyResolvedTheme(themeMode);
    writeThemeMode(themeMode);

    if (themeMode !== 'system' || !window.matchMedia) return;
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => applyResolvedTheme('system');
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, [themeMode]);

  const cycleTheme = useCallback(() => {
    setThemeMode((prev) =>
      prev === 'system' ? 'light' : prev === 'light' ? 'dark' : 'system',
    );
  }, []);

  return { themeMode, cycleTheme };
}
