import test from 'node:test';
import assert from 'node:assert/strict';
import {
  DEFAULT_SIDEBAR_WIDTH,
  MAX_SIDEBAR_WIDTH,
  MIN_SIDEBAR_WIDTH,
  clearActiveSessionId,
  persistActiveSessionId,
  readHashSessionId,
  readLastSessionId,
  readSidebarWidth,
  readThemeMode,
  writeSidebarWidth,
  writeThemeMode,
} from './storage.ts';
import type { ThemeMode } from './types.ts';

type StorageStub = Record<string, string>;

function installBrowser(storage: StorageStub, hash: string): { replacedUrls: string[] } {
  const replacedUrls: string[] = [];
  const fakeStorage = {
    getItem: (key: string) => (key in storage ? storage[key] : null),
    setItem: (key: string, value: string) => {
      storage[key] = value;
    },
    removeItem: (key: string) => {
      delete storage[key];
    },
  };
  const fakeWindow = {
    location: { hash, pathname: '/', search: '' },
    history: {
      replaceState: (_state: unknown, _title: string, url: string) => {
        replacedUrls.push(url);
      },
    },
    get localStorage() {
      return fakeStorage;
    },
  };
  Object.assign(globalThis, { window: fakeWindow, localStorage: fakeStorage });
  return { replacedUrls };
}

test('readHashSessionId accepts lowercase hex ids only', () => {
  for (const [hash, expected] of [
    ['#session=0123456789abcdef', '0123456789abcdef'],
    ['#session=ABCDEF', null],
    ['#session=', null],
    ['#sessions=abc', null],
    ['', null],
  ] as const) {
    installBrowser({}, hash);
    assert.equal(readHashSessionId(), expected);
  }
});

test('theme, last session, and sidebar width round-trip through storage with safe fallbacks', () => {
  const storage: StorageStub = {};
  const browser = installBrowser(storage, '');
  assert.equal(readThemeMode(), 'system');
  assert.equal(readLastSessionId(), null);
  assert.equal(readSidebarWidth(), DEFAULT_SIDEBAR_WIDTH);

  for (const mode of ['light', 'dark', 'system'] as ThemeMode[]) {
    writeThemeMode(mode);
    assert.equal(readThemeMode(), mode);
  }
  storage['goru.theme'] = 'neon';
  assert.equal(readThemeMode(), 'system');

  storage['goru.sidebarWidth'] = String(MAX_SIDEBAR_WIDTH + 1);
  assert.equal(readSidebarWidth(), DEFAULT_SIDEBAR_WIDTH);
  storage['goru.sidebarWidth'] = String(MIN_SIDEBAR_WIDTH);
  assert.equal(readSidebarWidth(), MIN_SIDEBAR_WIDTH);
  writeSidebarWidth(300);
  assert.equal(readSidebarWidth(), 300);

  persistActiveSessionId('0123456789abcdef');
  assert.equal(readLastSessionId(), '0123456789abcdef');
  assert.deepEqual(browser.replacedUrls, ['#session=0123456789abcdef']);

  writeThemeMode('dark');
  clearActiveSessionId();
  assert.equal(readLastSessionId(), null);
  assert.equal(storage['goru.lastSessionId'], undefined);
  assert.equal(readThemeMode(), 'dark');
  assert.deepEqual(browser.replacedUrls, ['#session=0123456789abcdef', '/']);
});

test('clearActiveSessionId keeps the path and query of the current URL', () => {
  const browser = installBrowser({}, '#session=0123456789abcdef');
  (window.location as unknown as { pathname: string }).pathname = '/app/index.html';
  (window.location as unknown as { search: string }).search = '?x=1';
  clearActiveSessionId();
  assert.deepEqual(browser.replacedUrls, ['/app/index.html?x=1']);
});
