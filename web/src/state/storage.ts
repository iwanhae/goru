import type { ThemeMode } from './types';

const LAST_SESSION_KEY = 'goru.lastSessionId';
const THEME_KEY = 'goru.theme';
const SIDEBAR_WIDTH_KEY = 'goru.sidebarWidth';

export const DEFAULT_SIDEBAR_WIDTH = 256;
export const MIN_SIDEBAR_WIDTH = 180;
export const MAX_SIDEBAR_WIDTH = 400;

export function readHashSessionId(): string | null {
  const m = window.location.hash.match(/^#session=([a-f0-9]+)$/);
  return m ? m[1] : null;
}

export function readLastSessionId(): string | null {
  try {
    return localStorage.getItem(LAST_SESSION_KEY);
  } catch {
    return null;
  }
}

export function persistActiveSessionId(id: string): void {
  window.history.replaceState(null, '', `#session=${id}`);
  try {
    localStorage.setItem(LAST_SESSION_KEY, id);
  } catch {
    return;
  }
}

export function clearActiveSessionId(): void {
  window.history.replaceState(null, '', window.location.pathname + window.location.search);
  try {
    localStorage.removeItem(LAST_SESSION_KEY);
  } catch {
    return;
  }
}

export function readThemeMode(): ThemeMode {
  try {
    const saved = localStorage.getItem(THEME_KEY);
    if (saved === 'light' || saved === 'dark' || saved === 'system') {
      return saved;
    }
  } catch {
    return 'system';
  }
  return 'system';
}

export function writeThemeMode(mode: ThemeMode): void {
  try {
    localStorage.setItem(THEME_KEY, mode);
  } catch {
    return;
  }
}

export function readSidebarWidth(): number {
  try {
    const saved = Number(localStorage.getItem(SIDEBAR_WIDTH_KEY));
    if (Number.isFinite(saved) && saved >= MIN_SIDEBAR_WIDTH && saved <= MAX_SIDEBAR_WIDTH) {
      return saved;
    }
  } catch {
    return DEFAULT_SIDEBAR_WIDTH;
  }
  return DEFAULT_SIDEBAR_WIDTH;
}

export function writeSidebarWidth(width: number): void {
  try {
    localStorage.setItem(SIDEBAR_WIDTH_KEY, String(width));
  } catch {
    return;
  }
}
