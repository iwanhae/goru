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

interface StorageStub {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

interface Browser {
  replacedUrls: string[];
}

const memoryStorage = (store: Record<string, string>): StorageStub => ({
  getItem: (key) => (key in store ? store[key] : null),
  setItem: (key, value) => {
    store[key] = value;
  },
  removeItem: (key) => {
    delete store[key];
  },
});

const blockedStorage = (failure: () => DOMException): StorageStub => {
  const refuse = (): never => {
    throw failure();
  };
  return { getItem: refuse, setItem: refuse, removeItem: refuse };
};

const quotaExceeded = () => new DOMException('The quota has been exceeded.', 'QuotaExceededError');
const accessDenied = () => new DOMException('Access is denied for this document.', 'SecurityError');

function installBrowser(storage: StorageStub, hash: string): Browser {
  const replacedUrls: string[] = [];
  const fakeWindow = {
    location: { hash, pathname: '/', search: '' },
    history: {
      replaceState: (_state: unknown, _title: string, url: string) => {
        replacedUrls.push(url);
        fakeWindow.location.hash = url.startsWith('#') ? url : '';
      },
    },
    get localStorage() {
      return storage;
    },
  };
  Object.assign(globalThis, { window: fakeWindow, localStorage: storage });
  return { replacedUrls };
}

function setPath(pathname: string, search: string): void {
  const location = window.location as unknown as { pathname: string; search: string };
  location.pathname = pathname;
  location.search = search;
}

test('readHashSessionId accepts lowercase hex ids only', () => {
  for (const [hash, expected] of [
    ['#session=0123456789abcdef', '0123456789abcdef'],
    ['#session=ABCDEF', null],
    ['#session=', null],
    ['#sessions=abc', null],
    ['', null],
  ] as const) {
    installBrowser(memoryStorage({}), hash);
    assert.equal(readHashSessionId(), expected);
  }
});

test('theme, last session, and sidebar width round-trip through storage with fallbacks for invalid values', () => {
  const store: Record<string, string> = {};
  const browser = installBrowser(memoryStorage(store), '');
  assert.equal(readThemeMode(), 'system');
  assert.equal(readLastSessionId(), null);
  assert.equal(readSidebarWidth(), DEFAULT_SIDEBAR_WIDTH);

  for (const mode of ['light', 'dark', 'system'] as ThemeMode[]) {
    writeThemeMode(mode);
    assert.equal(readThemeMode(), mode);
  }
  store['goru.theme'] = 'neon';
  assert.equal(readThemeMode(), 'system');

  store['goru.sidebarWidth'] = String(MAX_SIDEBAR_WIDTH + 1);
  assert.equal(readSidebarWidth(), DEFAULT_SIDEBAR_WIDTH);
  store['goru.sidebarWidth'] = String(MIN_SIDEBAR_WIDTH);
  assert.equal(readSidebarWidth(), MIN_SIDEBAR_WIDTH);
  writeSidebarWidth(300);
  assert.equal(readSidebarWidth(), 300);

  persistActiveSessionId('0123456789abcdef');
  assert.equal(readLastSessionId(), '0123456789abcdef');
  assert.equal(window.location.hash, '#session=0123456789abcdef');
  assert.deepEqual(browser.replacedUrls, ['#session=0123456789abcdef']);

  writeThemeMode('dark');
  clearActiveSessionId();
  assert.equal(readLastSessionId(), null);
  assert.equal(store['goru.lastSessionId'], undefined);
  assert.equal(window.location.hash, '');
  assert.equal(readThemeMode(), 'dark');
  assert.deepEqual(browser.replacedUrls, ['#session=0123456789abcdef', '/']);
});

test('blocked storage falls back to the defaults and still rewrites the URL', async (t) => {
  const failures: Array<[string, () => DOMException]> = [
    ['quota exceeded', quotaExceeded],
    ['access denied', accessDenied],
  ];
  for (const [name, failure] of failures) {
    await t.test(name, () => {
      const browser = installBrowser(blockedStorage(failure), '#session=0123456789abcdef');
      setPath('/app/index.html', '?x=1');

      assert.equal(readThemeMode(), 'system');
      assert.equal(readLastSessionId(), null);
      assert.equal(readSidebarWidth(), DEFAULT_SIDEBAR_WIDTH);

      assert.doesNotThrow(() => writeThemeMode('dark'));
      assert.doesNotThrow(() => writeSidebarWidth(300));
      assert.equal(readThemeMode(), 'system');
      assert.equal(readSidebarWidth(), DEFAULT_SIDEBAR_WIDTH);

      assert.doesNotThrow(() => persistActiveSessionId('0123456789abcdef'));
      assert.equal(window.location.hash, '#session=0123456789abcdef');
      assert.equal(readLastSessionId(), null);

      assert.doesNotThrow(() => clearActiveSessionId());
      assert.equal(window.location.hash, '');
      assert.equal(readLastSessionId(), null);
      assert.deepEqual(browser.replacedUrls, ['#session=0123456789abcdef', '/app/index.html?x=1']);
    });
  }
});

test('clearActiveSessionId keeps the path and query of the current URL', () => {
  const browser = installBrowser(memoryStorage({}), '#session=0123456789abcdef');
  setPath('/app/index.html', '?x=1');
  clearActiveSessionId();
  assert.deepEqual(browser.replacedUrls, ['/app/index.html?x=1']);
});
