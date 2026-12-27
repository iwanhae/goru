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

function withStorage<T>(fallback: T, run: () => T): T {
  try {
    return run();
  } catch {
    return fallback;
  }
}

export function readLastSessionId(): string | null {
  return withStorage(null, () => localStorage.getItem(LAST_SESSION_KEY));
}

export function persistActiveSessionId(id: string): void {
  window.history.replaceState(null, '', `#session=${id}`);
  withStorage(undefined, () => localStorage.setItem(LAST_SESSION_KEY, id));
}

export function clearActiveSessionId(): void {
  window.history.replaceState(null, '', window.location.pathname + window.location.search);
  withStorage(undefined, () => localStorage.removeItem(LAST_SESSION_KEY));
}

export function readThemeMode(): ThemeMode {
  return withStorage('system', () => {
    const saved = localStorage.getItem(THEME_KEY);
    return saved === 'light' || saved === 'dark' || saved === 'system' ? saved : 'system';
  });
}

export function writeThemeMode(mode: ThemeMode): void {
  withStorage(undefined, () => localStorage.setItem(THEME_KEY, mode));
}

export function readSidebarWidth(): number {
  return withStorage(DEFAULT_SIDEBAR_WIDTH, () => {
    const saved = Number(localStorage.getItem(SIDEBAR_WIDTH_KEY));
    return Number.isFinite(saved) && saved >= MIN_SIDEBAR_WIDTH && saved <= MAX_SIDEBAR_WIDTH
      ? saved
      : DEFAULT_SIDEBAR_WIDTH;
  });
}

export function writeSidebarWidth(width: number): void {
  withStorage(undefined, () => localStorage.setItem(SIDEBAR_WIDTH_KEY, String(width)));
}
