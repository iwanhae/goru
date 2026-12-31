import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { ESLint } from 'eslint';
import type { Linter } from 'eslint';

const FETCH_FIX =
  'Add a function in web/src/api/client.ts and call that instead so every request shares error handling.';
const STORAGE_FIX =
  'Add an accessor in web/src/state/storage.ts and call that instead so storage keys and URLs stay in one place.';
const FRAME_FETCH_FIX = `Reading 'fetch' off a frame (frames[0].fetch) bypasses the ban on calling it outside web/src/api/client.ts. ${FETCH_FIX}`;
const FRAME_STORAGE_FIX = `Reading storage, location, or history off a frame (frames[0].localStorage) bypasses the ban on touching it outside web/src/state/storage.ts. ${STORAGE_FIX}`;
const REFLECT_FIX =
  "`Reflect` is banned: reading or writing a property through it (Reflect.get(window, 'fetch'), Reflect.set(globalThis, 'history', x), Reflect.has(window, 'localStorage')) hides the accessed name from the global bans; use direct property access.";
const CONCURRENT_FIX =
  'Concurrent React features are banned here: latest-value refs are assigned during render, so a render that React discards would leave them stale. Keep updates synchronous (no startTransition, useTransition, useDeferredValue, or Suspense).';
const REACT_ALIAS_FIX =
  "Import 'react' only through named specifiers or a type-only namespace (import { useState } from 'react'; import type * as React from 'react') so the ban on startTransition, useTransition, useDeferredValue, and Suspense cannot be bypassed through aliases such as const { startTransition: st } = React.";
const TIMELINE_UPDATER_FIX =
  'Timeline state is reduced in state/timeline.ts and applied as a whole value: compute the next state from timelineRef.current and call setTimeline(next) directly instead of passing an updater function.';
const TIMELINE_ALIAS_FIX =
  'Keep the timeline setter under the name setTimeline: an alias (const set = setTimeline, const [timeline, update] = useState(...), or { s: setTimeline }) would hide an updater function from this check. Compute the next state from timelineRef.current and call setTimeline(next) directly.';
const HOOK_ALIAS_FIX =
  "Keep the React hook names useState and useReducer: a binding under another local name (import { useState as us } from 'react'; const us = useState; const { useState: us } = hooks; export { useState as us }) hides the timeline setter from the setTimeline checks (const [timeline, update] = us(...)). Compute the next state from timelineRef.current and call setTimeline(next) directly.";
const UNCOUNTABLE_PROPS =
  'declares props through a form that cannot be counted here (imported, merged, generic, inherited, or utility type; React.FC; a class; or a wrapper other than a single memo(function ...)). Declare the component as a plain function or memo(function ...) whose props interface is declared directly in the component file so max-component-props can verify it stays at or below 12.';
const DOMAIN_OBJECT_FIX =
  'Group related props into a domain object like ComposerProps in web/src/components/Composer.tsx ({ draft, model, context, tools }).';
const LAYER_GUIDE = 'state <- api/client.ts <- hooks <- App.tsx and state <- components <- App.tsx';
const LAYER_DOWNWARD_FIX = `Dependencies must point downward (${LAYER_GUIDE})`;
const LAYER_REGISTER_FIX =
  'Move the file into the matching layer, or register the directory in `LAYERS` and `ALLOWED_LAYER_IMPORTS` in web/eslint.config.js together with the layers it may import.';
const LAYER_UNRESOLVED_FIX = `whose path cannot be resolved statically: it is not a single string literal, or it is a glob with brace, bracket, or negation syntax ({a,b}, [ab], !x) whose first directory segment does not tell which layers it reaches. Pass a single literal path so layer-boundaries can verify it (${LAYER_GUIDE}).`;
const RAW_COLOR_FIX =
  'Use a class from web/src/styles backed by a var(--token) from web/src/styles/tokens.css so light and dark themes stay consistent.';
const FILE_LINES_FIX =
  'File has 401 lines (maximum 400). Split it by responsibility (as web/src/state/timeline.ts and web/src/state/restore.ts do) and keep each module focused.';
const EFFECT_DEPS_FIX =
  'in effect dependency arrays; inline the logic in the effect or read via a ref to prevent refetch/render cycles.';
const NO_COMMENTS_FIX =
  'Comments are forbidden in web/ source and config files; delete this comment and express intent through naming, structure, or the commit message. Lint violations must be fixed, not suppressed.';

const webDir = path.resolve(import.meta.dirname, '..');
const eslint = new ESLint({ cwd: webDir });
const HOOK = 'src/hooks/probe.ts';
const COMP = 'src/components/Probe.tsx';
const STORAGE_OWNER = 'src/state/storage.ts';
const API_OWNER = 'src/api/client.ts';

type FailCase = [name: string, file: string, source: string, rule: string, messagePart?: string];
type PassCase = [name: string, file: string, source: string];

const lintSource = async (file: string, source: string): Promise<Linter.LintMessage[]> => {
  const [result] = await eslint.lintText(source, { filePath: path.join(webDir, file) });
  return result.messages;
};

const assertRule = (
  name: string,
  file: string,
  messages: Linter.LintMessage[],
  rule: string,
  messagePart?: string,
): void => {
  const matched = messages.some(
    (message) =>
      message.ruleId === rule &&
      message.severity === 2 &&
      (messagePart === undefined || message.message.includes(messagePart)),
  );
  assert.ok(
    matched,
    `${name} (${file}): expected ${rule}${messagePart ? ` matching ${JSON.stringify(messagePart)}` : ''}, got ${JSON.stringify(messages)}`,
  );
};

const expectRule = async (
  name: string,
  file: string,
  source: string,
  rule: string,
  messagePart?: string,
): Promise<void> => {
  assertRule(name, file, await lintSource(file, source), rule, messagePart);
};

const expectRules = async (
  name: string,
  file: string,
  source: string,
  expected: [string, string?][],
): Promise<void> => {
  const messages = await lintSource(file, source);
  for (const [rule, messagePart] of expected) assertRule(name, file, messages, rule, messagePart);
};

const expectPass = async (name: string, file: string, source: string): Promise<void> => {
  const messages = await lintSource(file, source);
  assert.deepEqual(messages, [], `${name} (${file}): expected eslint to pass, got ${JSON.stringify(messages)}`);
};

const fails = async (cases: FailCase[]): Promise<void> => {
  for (const [name, file, source, rule, messagePart] of cases) {
    await expectRule(name, file, source, rule, messagePart);
  }
};

const passes = async (cases: PassCase[]): Promise<void> => {
  for (const [name, file, source] of cases) await expectPass(name, file, source);
};

const propsInterface = (name: string, count: number): string =>
  `\ninterface ${name} {\n${Array.from({ length: count }, (_, index) => `  p${index + 1}: string;`).join('\n')}\n}\n`;

const tsLines = (totalLines: number): string =>
  Array.from({ length: totalLines }, (_, index) => `export const v${index + 1} = ${index + 1};\n`).join('');

test('ESLint bans fetch and storage across holders, aliases, computed keys, and owner boundaries', async () => {
  await fails([
    [
      'bare_fetch',
      HOOK,
      "export const load = () => fetch('/api/config');\n",
      'no-restricted-globals',
      `Unexpected use of 'fetch'. ${FETCH_FIX}`,
    ],
    [
      'window_fetch',
      HOOK,
      "export const load = () => window.fetch('/api/config');\n",
      'no-restricted-properties',
      `'window.fetch' is restricted from being used. ${FETCH_FIX}`,
    ],
    [
      'bare_local_storage',
      HOOK,
      "export const read = () => localStorage.getItem('goru.theme');\n",
      'no-restricted-globals',
      `Unexpected use of 'localStorage'. ${STORAGE_FIX}`,
    ],
    [
      'window_local_storage',
      HOOK,
      "export const read = () => window.localStorage.getItem('goru.theme');\n",
      'no-restricted-properties',
      `'window.localStorage' is restricted from being used. ${STORAGE_FIX}`,
    ],
    ['global_this_session_storage', HOOK, "export const read = () => globalThis.sessionStorage.getItem('goru.theme');\n", 'no-restricted-properties'],
    ['self_history', HOOK, 'export const back = () => self.history.back();\n', 'no-restricted-properties'],
    ['document_location', 'src/App.tsx', 'export const hash = () => document.location.hash;\n', 'no-restricted-properties'],
    ['storage_inside_api_owner', API_OWNER, "export const read = () => localStorage.getItem('goru.theme');\n", 'no-restricted-globals'],
    ['fetch_inside_storage_owner', STORAGE_OWNER, "export const load = () => fetch('/api/config');\n", 'no-restricted-globals'],
    ['top_fetch', HOOK, "export const load = () => top.fetch('/api/config');\n", 'no-restricted-properties'],
    ['parent_fetch', HOOK, "export const load = () => parent.fetch('/api/config');\n", 'no-restricted-properties'],
    ['frames_fetch', HOOK, "export const load = () => frames.fetch('/api/config');\n", 'no-restricted-properties'],
    ['parent_local_storage', HOOK, "export const read = () => parent.localStorage.getItem('goru.theme');\n", 'no-restricted-properties'],
    ['frames_location', HOOK, 'export const hash = () => frames.location.hash;\n', 'no-restricted-properties'],
    ['top_history', HOOK, 'export const back = () => top.history.back();\n', 'no-restricted-properties'],
    ['top_session_storage', HOOK, 'export const clear = () => top.sessionStorage.clear();\n', 'no-restricted-properties'],
    ['computed_fetch', HOOK, "export const load = () => globalThis['fetch']('/api/config');\n", 'no-restricted-properties'],
    ['destructured_fetch', HOOK, "const { fetch: load } = window;\nexport const run = () => load('/api/config');\n", 'no-restricted-properties'],
    ['computed_storage', HOOK, "export const read = () => window['localStorage'].getItem('goru.theme');\n", 'no-restricted-properties'],
  ]);
  await expectRules(
    'raw_location_and_history_outside_storage',
    'src/App.tsx',
    "window.location.hash = '#session=abc';\nhistory.replaceState(null, '', '#session=def');\n",
    [['no-restricted-properties'], ['no-restricted-globals']],
  );

  const nonOwnerTests: FailCase[] = [
    ['fetch_in_hook_test', 'src/hooks/probe.test.ts', "export const load = () => fetch('/api/config');\n", 'no-restricted-globals'],
    ['storage_in_hook_test', 'src/hooks/probe.test.ts', "export const read = () => localStorage.getItem('goru.theme');\n", 'no-restricted-globals'],
    ['fetch_in_spec_file', 'src/hooks/probe.spec.ts', "export const load = () => fetch('/api/config');\n", 'no-restricted-globals'],
    ['fetch_in_tests_directory', 'src/hooks/__tests__/probe.ts', "export const load = () => fetch('/api/config');\n", 'no-restricted-globals'],
    ['storage_in_api_test', 'src/api/client.test.ts', "export const read = () => localStorage.getItem('goru.theme');\n", 'no-restricted-globals'],
    ['location_in_api_test', 'src/api/client.test.ts', 'export const hash = () => window.location.hash;\n', 'no-restricted-properties'],
    ['fetch_in_storage_test', 'src/state/storage.test.ts', "export const load = () => fetch('/api/config');\n", 'no-restricted-globals'],
    ['fetch_in_other_state_test', 'src/state/workspace.test.ts', "export const load = () => fetch('/api/config');\n", 'no-restricted-globals'],
  ];
  await fails(nonOwnerTests);

  await passes([
    ['window_fetch_in_api_client', API_OWNER, "export const load = () => window.fetch('/api/config');\n"],
    ['bare_fetch_in_api_client', API_OWNER, "export const load = () => fetch('/api/config');\n"],
    ['window_location_in_state_storage', STORAGE_OWNER, 'export const readHash = () => window.location.hash;\n'],
    ['local_storage_in_storage_ts', STORAGE_OWNER, "export const readKey = () => localStorage.getItem('goru.theme');\n"],
    ['stubbed_global_fetch_in_api_test', 'src/api/client.test.ts', 'export function withFetch(stub: typeof fetch) {\n  globalThis.fetch = stub;\n}\n'],
    ['window_and_local_storage_in_storage_test', 'src/state/storage.test.ts', "Object.assign(globalThis, { window: { history: [] }, localStorage: {} });\n(window.location as unknown as { pathname: string }).pathname = '/app/index.html';\n"],
    ['multi_level_member_chain', HOOK, 'const api = { client: { fetch: () => Promise.resolve() } };\nexport const run = () => api.client.fetch();\n'],
    ['locally_declared_fetch', HOOK, "const fetch = () => Promise.resolve();\nexport const load = () => fetch('/api/config');\n"],
    ['fetch_parameter', HOOK, 'export const run = (fetch: () => Promise<void>) => fetch();\n'],
    ['props_member_named_location', COMP, 'interface ProbeProps {\n  location: string;\n}\nexport function Probe({ location }: ProbeProps) {\n  return <div>{location}</div>;\n}\n'],
    ['object_member_named_history', HOOK, 'const session = { history: [] };\nexport const count = () => session.history.length;\n'],
    ['local_fetch_property_is_not_the_global', HOOK, 'interface Client {\n  fetch: () => Promise<void>;\n}\nexport const run = (client: Client) => client.fetch();\n'],
  ]);
});

test('ESLint bans globals read off frames and property access through Reflect', async () => {
  await fails([
    [
      'fetch_off_a_frame',
      HOOK,
      "export const load = () => frames[0].fetch('/api/config');\n",
      'no-restricted-syntax',
      FRAME_FETCH_FIX,
    ],
    [
      'storage_off_a_frame',
      HOOK,
      "export const read = () => frames[0].localStorage.getItem('goru.theme');\n",
      'no-restricted-syntax',
      FRAME_STORAGE_FIX,
    ],
    ['fetch_off_a_frame_stays_banned_in_the_storage_owner', STORAGE_OWNER, "export const load = () => frames[0].fetch('/api/config');\n", 'no-restricted-syntax'],
    ['fetch_off_a_frame_computed_key', HOOK, "export const load = () => frames[0]['fetch']('/api/config');\n", 'no-restricted-syntax'],
    ['storage_off_a_frame_computed_key', HOOK, "export const read = () => frames[0]['localStorage'].getItem('goru.theme');\n", 'no-restricted-syntax'],
    ['fetch_read_through_reflect_get', HOOK, "export const load = () => Reflect.get(window, 'fetch')('/api/config');\n", 'no-restricted-syntax', REFLECT_FIX],
    ['location_written_through_reflect_set', HOOK, "export const go = () => Reflect.set(globalThis, 'location', 'https://example.com/');\n", 'no-restricted-syntax'],
    ['storage_probed_through_reflect_has', HOOK, "export const has = () => Reflect.has(window, 'localStorage');\n", 'no-restricted-syntax'],
    ['reflect_computed_key', HOOK, "export const load = () => Reflect['get'](window, 'fetch');\n", 'no-restricted-syntax'],
    ['reflect_through_global_this', HOOK, "export const load = () => globalThis.Reflect.get(window, 'fetch');\n", 'no-restricted-syntax'],
    ['reflect_computed_key_on_global_this', HOOK, "export const load = () => globalThis['Reflect'].get(window, 'fetch')('/api/config');\n", 'no-restricted-syntax'],
    ['reflect_in_storage_owner', STORAGE_OWNER, "export const load = () => Reflect.get(window, 'fetch')('/api/config');\n", 'no-restricted-syntax'],
  ]);
  await passes([
    ['fetch_off_a_frame_in_the_fetch_owner', API_OWNER, "export const load = () => frames[0].fetch('/api/config');\n"],
    ['fetch_off_a_frame_in_the_owner_test', 'src/api/client.test.ts', "export const load = () => frames[0].fetch('/api/config');\n"],
    ['storage_off_a_frame_in_the_storage_owner', STORAGE_OWNER, "export const read = () => frames[0].localStorage.getItem('goru.theme');\n"],
  ]);
  await fails([
    ['owner_files_keep_the_concurrent_ban', API_OWNER, 'export const st = window.React.startTransition;\nexport const commit = (fn: () => void) => st(fn);\n', 'no-restricted-syntax'],
    ['owner_files_keep_the_timeline_alias_ban', STORAGE_OWNER, 'export function useProbe(setTimeline: (next: number) => void) {\n  const set = setTimeline;\n  return set;\n}\n', 'no-restricted-syntax'],
  ]);
});

test('ESLint applies source and config rules to root files, configs, and module variants', async () => {
  await fails([
    ['unused_var_in_stylelint_config', 'stylelint.config.mjs', "import stylelint from 'stylelint';\nconst unusedOption = 1;\nexport default stylelint;\n", 'no-unused-vars'],
    ['unused_var_in_vite_config', 'vite.config.ts', "import { defineConfig } from 'vite';\nconst unusedOption = 1;\nexport default defineConfig({});\n", '@typescript-eslint/no-unused-vars'],
    ['comment_in_eslint_config', 'eslint.config.js', '// stray note\nexport default [];\n', 'goru/no-comments', NO_COMMENTS_FIX],
    ['root_tsx_comment', 'Foo.tsx', '// stray note\nexport const x = 1;\n', 'goru/no-comments'],
    ['root_jsx_comment', 'Foo.jsx', '// stray note\nexport const x = <div />;\n', 'goru/no-comments'],
    ['root_ts_over_400_lines', 'foo.ts', tsLines(401), 'goru/max-file-lines'],
    ['bare_fetch_in_vendor_js', 'vendor.js', "export const load = () => fetch('/api/config');\n", 'no-restricted-globals'],
    ['window_fetch_in_a_root_mjs_module', 'probe.mjs', "export const load = () => window.fetch('/api/config');\n", 'no-restricted-properties'],
    ['global_this_fetch_in_a_root_cjs_module', 'probe.cjs', "module.exports = () => globalThis.fetch('/api/config');\n", 'no-restricted-properties'],
    ['local_storage_in_vendor_js', 'vendor.js', "export const read = () => localStorage.getItem('goru.theme');\n", 'no-restricted-globals'],
    ['session_storage_in_vendor_js', 'vendor.js', "export const read = () => sessionStorage.getItem('goru.theme');\n", 'no-restricted-globals'],
    ['window_location_in_a_root_jsx_file', 'Probe.jsx', 'export const hash = () => window.location.hash;\n', 'no-restricted-properties'],
    ['bare_history_in_vendor_js', 'vendor.js', 'export const back = () => history.back();\n', 'no-restricted-globals'],
    ['fetch_off_a_frame_in_vendor_js', 'vendor.js', "export const load = () => frames[0].fetch('/api/config');\n", 'no-restricted-syntax'],
    ['start_transition_in_vendor_js', 'vendor.js', 'export const commit = () => startTransition(() => {});\n', 'no-restricted-syntax'],
    ['react_suspense_in_a_root_jsx_file', 'Probe.jsx', 'export const P = () => <React.Suspense fallback={null}>pending</React.Suspense>;\n', 'no-restricted-syntax'],
    ['concurrent_import_in_vendor_js', 'vendor.js', "import { useTransition } from 'react';\nexport const commit = useTransition;\n", 'no-restricted-imports'],
    ['default_react_import_in_vendor_js', 'vendor.js', "import React from 'react';\nexport const commit = () => React.startTransition(() => {});\n", 'no-restricted-syntax'],
    ['timeline_updater_in_vendor_js', 'vendor.js', 'export const update = (setTimeline) => setTimeline((prev) => prev + 1);\n', 'no-restricted-syntax'],
    ['timeline_alias_in_vendor_js', 'vendor.js', 'export const alias = (setTimeline) => {\n  const set = setTimeline;\n  return set;\n};\n', 'no-restricted-syntax'],
    ['root_mts_module', 'root-probe.mts', "// root probe note\nexport const load = () => fetch('/api/config');\n", 'no-restricted-globals'],
    ['root_cts_module', 'root-probe.cts', "/* root probe note */\nexport const hash = () => window.location.hash;\n", 'no-restricted-properties'],
    ['nested_mts_module', 'src/state/probe.mts', "/* probe note */\nimport { useTheme } from '../hooks/useTheme';\nexport const ink = 'white';\n", 'goru/layer-boundaries'],
    ['nested_cts_module', 'src/hooks/probe.cts', '// probe note\nexport const x = 1;\n', 'goru/no-comments'],
    ['root_tsx_fetch', 'Theme.tsx', "export function Theme() {\n  void fetch('/api/theme');\n  return <div style={{ color: '#fff' }}>theme</div>;\n}\n", 'no-restricted-globals'],
    ['root_tsx_raw_color', 'Theme.tsx', "export function Theme() {\n  void fetch('/api/theme');\n  return <div style={{ color: '#fff' }}>theme</div>;\n}\n", 'goru/no-raw-colors'],
    ['root_tsx_component_props', 'Card.tsx', propsInterface('CardProps', 13) + 'export function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n}\n', 'goru/max-component-props'],
  ]);
  await expectRules(
    'disable_comment_cannot_suppress_no_undef',
    'eslint.config.js',
    '/* eslint-disable no-undef */\nconst config = undefinedGlobal;\nexport default config;\n',
    [['no-undef'], ['goru/no-comments']],
  );
  await fails([
    ['line_comment_in_source', 'src/state/probe.ts', '// line comment\nexport const x = 1;\n', 'goru/no-comments'],
    ['block_disable_in_source', 'src/state/probe.ts', '/* eslint-disable */\nexport const x = 1;\n', 'goru/no-comments'],
  ]);
  await expectRules(
    'disable_bypass_blocked',
    HOOK,
    "// eslint-disable-next-line no-restricted-globals\nexport const load = () => fetch('/api/config');\n",
    [['goru/no-comments'], ['no-restricted-globals']],
  );
  await fails([
    ['root_mts_comment', 'root-probe.mts', "// root probe note\nexport const load = () => fetch('/api/config');\n", 'goru/no-comments'],
    ['root_cts_comment', 'root-probe.cts', "/* root probe note */\nexport const hash = () => window.location.hash;\n", 'goru/no-comments'],
    ['nested_mts_comment', 'src/state/probe.mts', "/* probe note */\nimport { useTheme } from '../hooks/useTheme';\nexport const ink = 'white';\n", 'goru/no-comments'],
    ['nested_mts_raw_color', 'src/state/probe.mts', "/* probe note */\nimport { useTheme } from '../hooks/useTheme';\nexport const ink = 'white';\n", 'goru/no-raw-colors'],
  ]);
});

test('ESLint rejects concurrent React features and their aliases while allowing type-only and allowed imports', async () => {
  await fails([
    ['start_transition', HOOK, "import { startTransition } from 'react';\nexport const commit = () => startTransition(() => {});\n", 'no-restricted-syntax', CONCURRENT_FIX],
    ['react_start_transition', HOOK, "import * as React from 'react';\nexport const commit = () => React.startTransition(() => {});\n", 'no-restricted-syntax'],
    ['use_transition', HOOK, "import { useTransition } from 'react';\nexport function useProbe() {\n  return useTransition();\n}\n", 'no-restricted-syntax'],
    ['use_deferred_value', HOOK, "import { useDeferredValue } from 'react';\nexport function useProbe(value: string) {\n  return useDeferredValue(value);\n}\n", 'no-restricted-syntax'],
    ['suspense_element', COMP, "import { Suspense } from 'react';\nexport function Probe() {\n  return <Suspense fallback={null}>pending</Suspense>;\n}\n", 'no-restricted-syntax'],
    ['react_suspense_element', COMP, "import * as React from 'react';\nexport function Probe() {\n  return <React.Suspense fallback={null}>pending</React.Suspense>;\n}\n", 'no-restricted-syntax'],
    [
      'aliased_start_transition_import',
      COMP,
      "import { startTransition as st } from 'react';\nexport const commit = () => st(() => {});\n",
      'no-restricted-imports',
      `'startTransition' import from 'react' is restricted. ${CONCURRENT_FIX}`,
    ],
    ['aliased_suspense_import', COMP, "import { Suspense as S } from 'react';\nexport const shell = S;\n", 'no-restricted-imports'],
    ['aliased_use_transition_import', HOOK, "import { useTransition as ut } from 'react';\nexport const h = ut;\n", 'no-restricted-imports'],
    ['aliased_use_deferred_value_import', HOOK, "import { useDeferredValue as udv } from 'react';\nexport const h = udv;\n", 'no-restricted-imports'],
    ['namespace_value_import', HOOK, "import * as React from 'react';\nconst st = React.startTransition;\nexport const commit = () => st(() => {});\n", 'no-restricted-imports'],
    ['namespace_value_import_fix', HOOK, "import * as React from 'react';\nconst st = React.startTransition;\nexport const commit = () => st(() => {});\n", 'no-restricted-syntax'],
    ['default_import_alias', HOOK, "import React from 'react';\nconst { startTransition: st } = React;\nexport const commit = () => st(() => {});\n", 'no-restricted-syntax', REACT_ALIAS_FIX],
    ['dynamic_import_alias', HOOK, "const { startTransition: st } = await import('react');\nexport const commit = () => st(() => {});\n", 'no-restricted-syntax'],
    ['namespace_used_only_for_allowed_names', COMP, "import * as React from 'react';\nexport function Probe() {\n  const [count, setCount] = React.useState(0);\n  return <button onClick={() => setCount(count + 1)}>{count}</button>;\n}\n", 'no-restricted-syntax'],
    ['re_export_alias', HOOK, "export { startTransition as st } from 'react';\n", 'no-restricted-imports'],
    ['alias_in_test_file', 'src/hooks/probe.test.ts', "import { Suspense as S } from 'react';\nexport const shell = S;\n", 'no-restricted-imports'],
    ['global_react_script_tag', HOOK, 'export const commit = () => window.React.startTransition(() => {});\n', 'no-restricted-syntax'],
    ['start_transition_off_global_react', HOOK, 'const st = window.React.startTransition;\nexport const commit = (fn: () => void) => st(fn);\n', 'no-restricted-syntax'],
    ['suspense_off_global_react', COMP, 'const S = window.React.Suspense;\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n', 'no-restricted-syntax'],
    ['destructured_dynamic_import', HOOK, "export const load = () => import('preact/compat').then(({ startTransition: st }) => st(() => {}));\n", 'no-restricted-syntax'],
    ['destructured_namespace_import', COMP, "import * as compat from 'preact/compat';\nconst { Suspense: S } = compat;\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n", 'no-restricted-syntax'],
    ['third_party_react_api', COMP, "import { startTransition, Suspense } from 'preact/compat';\nexport const commit = () => startTransition(() => {});\nexport function Probe() {\n  return <Suspense fallback={null}>pending</Suspense>;\n}\n", 'no-restricted-syntax'],
    ['type_only_suspense_used_in_jsx', COMP, "import { type Suspense } from 'react';\nexport function Probe() {\n  return <Suspense fallback={null}>pending</Suspense>;\n}\n", 'no-restricted-syntax'],
    ['locally_defined_start_transition', HOOK, 'function startTransition(callback: () => void) {\n  callback();\n}\nexport const commit = () => startTransition(() => {});\n', 'no-restricted-syntax'],
    ['computed_start_transition', HOOK, "export const commit = () => window.React['startTransition'](() => {});\n", 'no-restricted-syntax'],
    ['computed_suspense', COMP, "const S = window.React['Suspense'];\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n", 'no-restricted-syntax'],
    ['optional_computed_use_deferred_value', HOOK, "export const deferred = window.React?.['useDeferredValue'](1);\n", 'no-restricted-syntax'],
    ['destructured_computed_start_transition', HOOK, "const { ['startTransition']: st } = window.React;\nexport const commit = () => st(() => {});\n", 'no-restricted-syntax'],
    ['cross_module_aliased_start_transition', COMP, "import { startTransition as st } from 'preact/compat';\nexport const commit = () => st(() => {});\n", 'no-restricted-imports'],
    ['cross_module_aliased_suspense', COMP, "import { Suspense as S } from 'preact/compat';\nexport const shell = S;\n", 'no-restricted-imports'],
    ['cross_module_namespace_import', HOOK, "import * as compat from 'preact/compat';\nexport const st = compat.startTransition;\n", 'no-restricted-imports'],
    ['re_export_from_scoped_package', HOOK, "export { useTransition as ut } from '@preact/signals';\n", 'no-restricted-imports'],
    ['re_export_from_relative_module', HOOK, "export { useDeferredValue as udv } from './compat';\n", 'no-restricted-imports'],
  ]);
  await passes([
    ['type_only_namespace_import', 'src/components/Card.tsx', "import type * as React from 'react';\nexport const Card = ({ label, onPick }: { label: string; onPick: React.MouseEventHandler<HTMLButtonElement> }) => <button onClick={onPick}>{label}</button>;\n"],
    ['inline_type_suspense_specifier', COMP, "import { type Suspense, useState } from 'react';\nexport function Probe() {\n  const [fallback] = useState<Suspense | null>(null);\n  return <div>{fallback}</div>;\n}\n"],
    ['aliased_allowed_import', COMP, "import { useRef as useLocalRef } from 'react';\nexport function Probe() {\n  const ref = useLocalRef<HTMLButtonElement>(null);\n  return <button ref={ref}>probe</button>;\n}\n"],
    ['timeline_hook_keeps_name_next_to_another_hook', HOOK, "import { useEffect, useState } from 'react';\nexport function useProbe() {\n  const [timeline, setTimeline] = useState(0);\n  const [count, setCount] = useState(0);\n  useEffect(() => {\n    setCount(count + 1);\n    setTimeline(count);\n  }, [count]);\n  return timeline + count;\n}\n"],
    ['type_only_timeline_hook_import_under_another_name', HOOK, "import type { useState as useLocalState } from 'react';\nimport { type useReducer as useLocalReducer } from 'react';\nexport type LocalState = ReturnType<typeof useLocalState>;\nexport type LocalReducer = typeof useLocalReducer;\n"],
    ['concurrent_names_in_type_positions', COMP, "import { type Suspense, useRef, useState } from 'react';\nimport type * as React from 'react';\nexport function Probe() {\n  const [fallback] = useState<Suspense | null>(null);\n  const ref = useRef<React.JSX.Element>(null);\n  type Mount = typeof React.useState;\n  const mounts: Mount[] = [];\n  return <div ref={ref}>{fallback}{mounts}</div>;\n}\n"],
    ['type_only_imports_from_another_module', COMP, "import type { Suspense } from 'preact/compat';\nimport { type startTransition, h } from 'preact/compat';\nexport const node = h('b', null, 'x');\nexport const commit: typeof startTransition = (callback) => callback();\nexport const shell: Suspense | null = null;\n"],
    ['allowed_names_from_another_module', HOOK, "import { h } from 'preact/compat';\nexport const node = h('b', null, 'x');\n"],
    ['synchronous_hooks_and_latest_value_refs', 'src/components/Counter.tsx', "import { memo, useEffect, useMemo, useRef, useState } from 'react';\nexport const Counter = memo(function Counter({ label }: { label: string }) {\n  const [count, setCount] = useState(0);\n  const latest = useRef(count);\n  latest.current = count;\n  const doubled = useMemo(() => count * 2, [count]);\n  useEffect(() => {\n    document.title = label;\n  }, [label]);\n  return <button onClick={() => setCount(count + 1)}>{label}{doubled}{latest.current}</button>;\n});\n"],
  ]);
});

test('ESLint keeps the timeline setter named setTimeline and bans updater functions and hook aliases', async () => {
  await fails([
    ['arrow_updater', HOOK, 'export function useProbe(setTimeline: (update: (prev: number) => number) => void) {\n  setTimeline((prev) => prev + 1);\n  return null;\n}\n', 'no-restricted-syntax', TIMELINE_UPDATER_FIX],
    ['function_updater', HOOK, 'export function useProbe(setTimeline: (update: (prev: number) => number) => void) {\n  setTimeline(function (prev) {\n    return prev + 1;\n  });\n  return null;\n}\n', 'no-restricted-syntax'],
    ['member_callee_updater_in_tsx', COMP, 'export function Probe({ hooks }: { hooks: { setTimeline: (update: (prev: number) => number) => void } }) {\n  hooks.setTimeline((prev) => prev + 1);\n  return null;\n}\n', 'no-restricted-syntax'],
  ]);
  await expectPass(
    'updaters_outside_set_timeline_and_whole_value_set_timeline',
    HOOK,
    [
      'const compute = (fn: (prev: number) => number) => fn(0);',
      'export function useProbe(',
      '  setTimeline: (next: number, onApplied?: (prev: number) => number) => void,',
      '  update: (fn: (prev: number) => number) => void,',
      '  setStreamingState: (next: boolean | ((prev: boolean) => boolean)) => void,',
      '  setOther: (next: number | ((prev: number) => number)) => void,',
      ') {',
      '  update((prev) => prev + 1);',
      '  setStreamingState((prev) => !prev);',
      '  setOther((prev) => prev);',
      '  setTimeline(compute((prev) => prev + 1));',
      '  setTimeline(1, (prev: number) => prev);',
      '  setTimeline(2);',
      '  return null;',
      '}',
      '',
    ].join('\n'),
  );
  await fails([
    ['setter_destructured_under_another_name', HOOK, "import { useState } from 'react';\nexport function useProbe() {\n  const [timeline, update] = useState(0);\n  update((prev) => prev);\n  return timeline;\n}\n", 'no-restricted-syntax', TIMELINE_ALIAS_FIX],
    ['setter_stored_in_an_object_property', HOOK, "import { useState } from 'react';\nexport function useProbe() {\n  const [timeline, setTimeline] = useState(0);\n  const o = { s: setTimeline };\n  o.s((prev) => prev);\n  return timeline;\n}\n", 'no-restricted-syntax'],
    ['declarator_alias_of_the_setter', HOOK, 'export function useProbe(setTimeline: (next: number) => void) {\n  const set = setTimeline;\n  set((prev) => prev);\n  return null;\n}\n', 'no-restricted-syntax'],
    ['assignment_alias_of_the_setter', HOOK, 'export function useProbe(setTimeline: (next: number) => void, sink: { current: (next: number) => void }) {\n  let set: (next: number) => void;\n  set = setTimeline;\n  sink.current = setTimeline;\n  return null;\n}\n', 'no-restricted-syntax'],
    ['timeline_setter_renamed_under_namespace_call', HOOK, 'export function useProbe() {\n  const [timeline, update] = window.React.useState(0);\n  update((prev) => prev);\n  return timeline;\n}\n', 'no-restricted-syntax'],
  ]);
  await passes([
    ['timeline_state_under_the_set_timeline_name', 'src/hooks/useChatStream.ts', "import { useState } from 'react';\nexport function useProbe() {\n  const [timeline, setTimeline] = useState(0);\n  setTimeline(1);\n  return timeline;\n}\n"],
  ]);
  await fails([
    ['use_state_imported_as_another_name', HOOK, "import { useState as us } from 'react';\nexport function useProbe() {\n  const [timeline, update] = us(0);\n  update((prev) => prev + 1);\n  return timeline;\n}\n", 'no-restricted-syntax', HOOK_ALIAS_FIX],
    ['use_reducer_imported_as_another_name', HOOK, "import { useReducer as r } from 'react';\nexport function useProbe() {\n  return r((state: number) => state, 0);\n}\n", 'no-restricted-syntax'],
    ['use_state_imported_from_another_module', HOOK, "import { useState as us } from 'preact/hooks';\nexport const h = us;\n", 'no-restricted-syntax'],
    ['use_state_re_exported_as_another_name', HOOK, "export { useState as us } from 'react';\n", 'no-restricted-syntax'],
    ['use_state_rebound_to_a_local_name', HOOK, "import { useState } from 'react';\nconst us = useState;\nexport function useProbe() {\n  const [timeline, update] = us(0);\n  update((prev) => prev);\n  return timeline;\n}\n", 'no-restricted-syntax'],
    ['use_state_read_off_namespace', HOOK, 'const us = window.React.useState;\nexport const h = us;\n', 'no-restricted-syntax'],
    ['use_state_destructured_under_another_name', HOOK, 'const { useState: us } = window.React;\nexport const h = us;\n', 'no-restricted-syntax'],
    ['use_state_renamed_in_storage_owner', STORAGE_OWNER, "import { useState as us } from 'react';\nexport const h = us;\n", 'no-restricted-syntax'],
  ]);
});

test('ESLint enforces downward layer boundaries, nested and absolute paths, and import.meta.glob', async () => {
  const cases: FailCase[] = [
    [
      'state_importing_external_package',
      'src/state/probe.ts',
      "import { useState } from 'react';\nexport const h = useState;\n",
      'goru/layer-boundaries',
      `must not import react (an external package). ${LAYER_DOWNWARD_FIX}; from src/state/ import only from src/state/.`,
    ],
    ['component_importing_api', COMP, "import { fetchConfig } from '../api/client';\nexport function Probe() {\n  void fetchConfig;\n  return <div />;\n}\n", 'goru/layer-boundaries'],
    [
      'unregistered_layer',
      'src/lib/probe.ts',
      'export const x = 1;\n',
      'goru/layer-boundaries',
      `src/lib/probe.ts sits in a src/ directory that is not a registered layer (state, api, hooks, components). ${LAYER_REGISTER_FIX}`,
    ],
    [
      'unresolved_dynamic_import',
      COMP,
      "const name = 'useTheme';\nexport const load = () => import(`../hooks/${name}`);\n",
      'goru/layer-boundaries',
      LAYER_UNRESOLVED_FIX,
    ],
    ['nested_src_under_hooks_importing_components', 'src/hooks/src/zz.ts', "import { ToolCard } from '../../components/ToolCard';\nexport const x = ToolCard;\n", 'goru/layer-boundaries'],
    ['nested_src_under_components_importing_hooks', 'src/components/src/zz.ts', "import { useWorkspace } from '../../hooks/useWorkspace';\nexport const x = useWorkspace;\n", 'goru/layer-boundaries'],
    ['nested_src_first_segment_unregistered', 'src/src/zz.ts', 'export const x = 1;\n', 'goru/layer-boundaries'],
    ['absolute_path_into_hooks_from_components', COMP, "import { useChatStream } from '/src/hooks/useChatStream';\nexport const x = useChatStream;\n", 'goru/layer-boundaries'],
    ['absolute_path_into_hooks_from_state', 'src/state/probe.ts', "import { useChatStream } from '/src/hooks/useChatStream';\nexport const x = useChatStream;\n", 'goru/layer-boundaries'],
    ['absolute_path_glob_into_components', HOOK, "const cards = import.meta.glob('/src/components/*.tsx');\nexport const x = cards;\n", 'goru/layer-boundaries'],
    ['absolute_path_with_dot_dot_segment', HOOK, "import { ToolCard } from '/src/../src/components/ToolCard';\nexport const x = ToolCard;\n", 'goru/layer-boundaries'],
    ['glob_into_components', HOOK, "const cards = import.meta.glob('../components/*.tsx');\nexport const x = cards;\n", 'goru/layer-boundaries'],
    ['eager_glob_into_components', HOOK, "const cards = import.meta.globEager('../components/*.tsx');\nexport const x = cards;\n", 'goru/layer-boundaries'],
    ['computed_glob_into_components', HOOK, "const cards = import.meta['glob']('../components/*.tsx');\nexport const x = cards;\n", 'goru/layer-boundaries'],
    ['brace_glob_spanning_layers', HOOK, "const modules = import.meta.glob('{../state,../components}/*.ts');\nexport const x = modules;\n", 'goru/layer-boundaries'],
    ['brace_glob_first_branch_forbidden', HOOK, "const modules = import.meta.glob('{../hooks,../components}/*.ts');\nexport const x = modules;\n", 'goru/layer-boundaries'],
    ['brace_glob_at_end_of_path', HOOK, "const modules = import.meta.glob('../state/{timeline,restore}.ts');\nexport const x = modules;\n", 'goru/layer-boundaries'],
    ['bracket_glob_first_directory', HOOK, "const modules = import.meta.glob('../[hs]*/x.ts');\nexport const x = modules;\n", 'goru/layer-boundaries'],
    ['negated_glob_inside_allowed_layer', HOOK, "const modules = import.meta.glob('../state/!(*.test).ts');\nexport const x = modules;\n", 'goru/layer-boundaries'],
    ['glob_with_template_path', HOOK, "const name = 'useTheme';\nexport const load = () => import.meta.glob(`../components/${name}.tsx`);\n", 'goru/layer-boundaries'],
    ['glob_with_array_path', HOOK, "export const load = () => import.meta.glob(['../hooks/*.ts', '../state/*.ts']);\n", 'goru/layer-boundaries'],
  ];
  await fails(cases);
  await passes([
    ['nested_src_sibling_import', 'src/hooks/src/zz.ts', "import { useTheme } from '../../hooks/useTheme';\nexport const x = useTheme;\n"],
    ['absolute_path_inside_own_layer', HOOK, "import { useTheme } from '/src/hooks/useTheme';\nexport const x = useTheme;\n"],
    ['glob_staying_inside_own_layer', HOOK, "const hooks = import.meta.glob('./*.ts');\nexport const x = hooks;\n"],
    ['star_glob_into_allowed_layer', HOOK, "const state = import.meta.glob('../state/**/*.ts');\nexport const x = state;\n"],
  ]);
});

test('ESLint caps component props across supported shapes and rejects uncountable prop forms', async () => {
  const shapes: [name: string, componentName: string, build: (props: string) => string][] = [
    ['typed_function', 'Card', (p) => `${p}export function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n}\n`],
    ['destructured_function', 'Card', (p) => `${p}export function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}\n`],
    ['rest_props_function', 'Card', (p) => `${p}export function Card({ p1, ...rest }: CardProps) {\n  return <div>{p1}{JSON.stringify(rest)}</div>;\n}\n`],
    ['arrow_declarator', 'Card', (p) => `${p}export const Card = (props: CardProps) => <div>{props.p1}</div>;\n`],
    ['named_function_expression', 'Card', (p) => `${p}export const Card = function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n};\n`],
    ['memo_function', 'Card', (p) => `import { memo } from 'react';\n${p}export const Card = memo(function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n});\n`],
    ['memo_arrow', 'Card', (p) => `import { memo } from 'react';\n${p}export const Card = memo(({ p1 }: CardProps) => <div>{p1}</div>);\n`],
    ['default_named_function', 'Card', (p) => `${p}export default function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n}\n`],
    ['default_anonymous_function', 'default export', (p) => `${p}export default function ({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}\n`],
    ['default_arrow_function', 'default export', (p) => `${p}export default ({ p1 }: CardProps) => <div>{p1}</div>;\n`],
    ['default_memo_function', 'default export', (p) => `import { memo } from 'react';\n${p}export default memo(function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n});\n`],
  ];
  for (const [index, [name, componentName, build]] of shapes.entries()) {
    await expectPass(`${name}_12`, 'src/components/Card.tsx', build(propsInterface('CardProps', 12)));
    await expectRule(
      `${name}_13`,
      'src/components/Card.tsx',
      build(propsInterface('CardProps', 13)),
      'goru/max-component-props',
      index === 0 ? `Component '${componentName}' takes 13 props (maximum 12). ${DOMAIN_OBJECT_FIX}` : undefined,
    );
  }

  const props13 = propsInterface('CardProps', 13);
  await fails([
    ['react_fc_declarator', 'src/components/Card.tsx', `import type * as React from 'react';\n${props13}export const Card: React.FC<CardProps> = ({ p1 }) => <div>{p1}</div>;\n`, 'goru/max-component-props', `Component 'Card' ${UNCOUNTABLE_PROPS}`],
    ['fc_without_parameter', 'src/components/Card.tsx', `import type { FC } from 'react';\n${props13}export const Card: FC<CardProps> = () => <div />;\n`, 'goru/max-component-props'],
    ['fc_intersection_props', 'src/components/Card.tsx', `import type { FC } from 'react';\n${props13}export const Card: FC<CardProps & { note: string }> = ({ p1 }) => <div>{p1}</div>;\n`, 'goru/max-component-props'],
    ['fc_imported_props_type', 'src/components/Card.tsx', "import type { FC } from 'react';\nimport type { ImportedProps } from './imported';\nexport const Card: FC<ImportedProps> = ({ p1 }) => <div>{p1}</div>;\n", 'goru/max-component-props'],
    ['class_component', 'src/components/Card.tsx', `import { Component } from 'react';\n${props13}export class Card extends Component<CardProps, { open: boolean }> {\n  render() {\n    return <div>{this.props.p1}</div>;\n  }\n}\n`, 'goru/max-component-props'],
    ['class_with_imported_props', 'src/components/Card.tsx', "import { Component } from 'react';\nimport type { ImportedProps } from './imported';\nexport class Card extends Component<ImportedProps> {\n  render() {\n    return <div />;\n  }\n}\n", 'goru/max-component-props'],
    ['non_react_class', 'src/components/Card.tsx', 'interface RegistryEntry {\n  name: string;\n}\nexport class Registry extends Map<string, RegistryEntry> {\n  first() {\n    return this.size;\n  }\n}\n', 'goru/max-component-props'],
    ['memo_wrapping_forward_ref', 'src/components/Card.tsx', `import { forwardRef, memo } from 'react';\n${props13}export const Card = memo(forwardRef<HTMLDivElement, CardProps>((props, ref) => <div ref={ref}>{props.p1}</div>));\n`, 'goru/max-component-props'],
    ['forward_ref_wrapper', 'src/components/Card.tsx', `import { forwardRef } from 'react';\n${props13}export const Card = forwardRef<HTMLDivElement, CardProps>((props, ref) => <div ref={ref}>{props.p1}</div>);\n`, 'goru/max-component-props'],
    ['nested_memo_wrappers', 'src/components/Card.tsx', `import { memo } from 'react';\n${props13}export const Card = memo(memo(function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}));\n`, 'goru/max-component-props'],
    ['memo_alias', 'src/components/Card.tsx', `import { memo } from 'react';\nconst m = memo;\n${props13}export const Card = m(function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n});\n`, 'goru/max-component-props'],
    ['react_member_memo', 'src/components/Card.tsx', `import * as React from 'react';\n${props13}export const Card = React.memo(function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n});\n`, 'goru/max-component-props'],
    ['higher_order_wrapper', 'src/components/Card.tsx', `import { observer } from 'mobx-react-lite';\n${props13}export const Card = observer(({ p1 }: CardProps) => <div>{p1}</div>);\n`, 'goru/max-component-props'],
    ['tagged_template_component', 'src/components/Card.tsx', "import styled from 'styled-components';\nexport const Card = styled.div`\n  display: block;\n`;\n", 'goru/max-component-props'],
    ['interface_extending_another', 'src/components/Card.tsx', 'interface BaseProps {\n  base: string;\n}\ninterface CardProps extends BaseProps {\n  p1: string;\n  p2: string;\n  p3: string;\n  p4: string;\n  p5: string;\n  p6: string;\n  p7: string;\n  p8: string;\n  p9: string;\n  p10: string;\n  p11: string;\n  p12: string;\n}\nexport function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}\n', 'goru/max-component-props'],
    ['intersection_type_alias', 'src/components/Card.tsx', 'type CardProps = { p1: string } & { p2: string };\nexport function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}\n', 'goru/max-component-props'],
    ['generic_props_type', 'src/components/Card.tsx', 'interface CardProps<T> {\n  value: T;\n}\nexport function Card<T>(props: CardProps<T>) {\n  return <div>{props.value}</div>;\n}\n', 'goru/max-component-props'],
    ['untyped_props_parameter', 'src/components/Card.tsx', 'export function Card(props) {\n  return <div>{props.p1}</div>;\n}\n', 'goru/max-component-props'],
    ['default_memo_forward_ref', 'src/components/Card.tsx', `import { forwardRef, memo } from 'react';\n${props13}export default memo(forwardRef<HTMLDivElement, CardProps>(({ p1 }, ref) => <div ref={ref}>{p1}</div>));\n`, 'goru/max-component-props'],
    ['default_anonymous_class', 'src/components/Card.tsx', `import * as React from 'react';\n${props13}export default class extends React.Component<CardProps> {\n  render() {\n    return <div />;\n  }\n}\n`, 'goru/max-component-props'],
  ]);
  const first = propsInterface('P', 7);
  const second = first.replaceAll('p', 'b');
  await fails([
    ['merged_in_same_file', 'src/components/C.tsx', `${first}${second}export function C(p: P) {\n  return <div>{p.a1}{p.b7}</div>;\n}\n`, 'goru/max-component-props'],
    ['merged_with_exported_interface', 'src/components/C.tsx', `${first}export ${second}export function C(p: P) {\n  return <div>{p.a1}{p.b7}</div>;\n}\n`, 'goru/max-component-props'],
  ]);
  await passes([
    ['inline_props_type_literal', 'src/components/Card.tsx', "export const Card = ({ label }: { label: string }) => <div>{label}</div>;\n"],
    ['component_reference_returned_by_factory', 'src/components/Card.tsx', "export function Tool() {\n  const Icon = getToolIcon('shell');\n  return <Icon />;\n}\n"],
    ['component_reference_chosen_by_condition', 'src/components/Card.tsx', "export function Sidebar({ mode }: { mode: string }) {\n  const ThemeIcon = mode === 'light' ? Sun : Moon;\n  return <ThemeIcon />;\n}\n"],
    ['constant_bound_to_call_result', 'src/components/Card.tsx', "const DEFAULT_LABEL = formatTokensCompact(128000);\nexport const Card = ({ label }: { label: string }) => <div>{DEFAULT_LABEL}{label}</div>;\n"],
    ['lowercase_helper_next_to_component', 'src/components/Card.tsx', propsInterface('HelperProps', 13) + propsInterface('CardProps', 12) + 'const renderLabel = (props: HelperProps) => <span>{props.p1}</span>;\nexport function Card(props: CardProps) {\n  return <div>{renderLabel(props)}</div>;\n}\n'],
    ['plain_scalar_prop', 'src/components/Card.tsx', 'export function Countdown(seconds: number) {\n  return <span>{seconds}</span>;\n}\n'],
    ['union_scalar_prop', 'src/components/Card.tsx', "export function Tone(tone: 'light' | 'dark') {\n  return <span>{tone}</span>;\n}\n"],
  ]);
});

test('ESLint reports useCallback identifiers in effect dependency arrays and scopes bindings per component', async () => {
  await fails([
    ['callback_in_effect_deps', HOOK, "import { useEffect, useCallback } from 'react';\nexport function useProbe() {\n  const cb = useCallback(() => {}, []);\n  useEffect(() => {\n    void cb;\n  }, [cb]);\n  return null;\n}\n", 'goru/no-callback-in-effect-deps', `Avoid putting useCallback identifier 'cb' ${EFFECT_DEPS_FIX}`],
    ['aliased_use_callback_import', HOOK, "import { useEffect, useCallback as useStable } from 'react';\nexport function useProbe() {\n  const cb = useStable(() => {}, []);\n  useEffect(() => {\n    void cb;\n  }, [cb]);\n  return null;\n}\n", 'goru/no-callback-in-effect-deps'],
    ['callback_in_layout_effect_deps', HOOK, "import { useLayoutEffect, useCallback } from 'react';\nexport function useProbe() {\n  const cb = useCallback(() => {}, []);\n  const alias = cb;\n  useLayoutEffect(() => {\n    void alias;\n  }, [cb]);\n  return null;\n}\n", 'goru/no-callback-in-effect-deps'],
  ]);
  await expectPass(
    'callback_rule_scopes_bindings_to_their_component',
    'src/components/Fields.tsx',
    "import { useCallback, useEffect } from 'react';\nexport function ButtonGroup() {\n  const handler = useCallback(() => {}, []);\n  return <button onClick={handler}>go</button>;\n}\nexport function Field({ handler }: { handler: () => void }) {\n  useEffect(() => {\n    handler();\n  }, [handler]);\n  return <div />;\n}\n",
  );
});

test('ESLint rejects raw colors in TSX and TypeScript, including nested and data-URL evasions', async () => {
  await fails([
    ['hex_fill_attribute', COMP, 'export function Probe() {\n  return <path fill="#fff" />;\n}\n', 'goru/no-raw-colors', `Raw color '#fff' in the fill attribute. ${RAW_COLOR_FIX}`],
    ['named_stroke_attribute', COMP, 'export function Probe() {\n  return <path stroke="red" />;\n}\n', 'goru/no-raw-colors'],
    ['stop_color_attribute', COMP, 'export function Probe() {\n  return <stop stopColor="hsl(210deg 50% 40%)" />;\n}\n', 'goru/no-raw-colors'],
    ['inline_style_object', COMP, "export function Probe() {\n  return <div style={{ color: '#fff', backgroundColor: 'rgb(1 2 3)' }} />;\n}\n", 'goru/no-raw-colors'],
    ['style_object_constant', COMP, "const theme = { color: '#fff' };\nexport function Probe() {\n  return <div style={theme} />;\n}\n", 'goru/no-raw-colors'],
    ['string_constant_passed_to_fill', COMP, "const ACCENT = '#ff8800';\nexport function Probe() {\n  return <path fill={ACCENT} />;\n}\n", 'goru/no-raw-colors'],
    ['computed_style_key', COMP, "export function Probe() {\n  return <div style={{ ['color']: '#123456' }} />;\n}\n", 'goru/no-raw-colors'],
    ['ternary_branch', COMP, "export function Probe({ dark }: { dark: boolean }) {\n  return <div style={{ color: dark ? '#fff' : '#000' }} />;\n}\n", 'goru/no-raw-colors'],
    ['template_literal', COMP, 'export const gradient = () => `linear-gradient(#abc, rgb(1 2 3))`;\n', 'goru/no-raw-colors'],
    ['template_literal_with_interpolation', COMP, 'export const gradient = (angle: number) => `linear-gradient(${angle}deg, #fff, rgb(1 2 3))`;\n', 'goru/no-raw-colors'],
    ['function_local_constant', COMP, "export function Probe() {\n  const accent = 'rebeccapurple';\n  return <div style={{ color: accent }} />;\n}\n", 'goru/no-raw-colors'],
    ['color_mix_string_constant', HOOK.replace('probe', 'useTheme'), "const ACCENT_MIX = 'color-mix(in srgb, red, var(--accent))';\nexport const accent = ACCENT_MIX;\n", 'goru/no-raw-colors'],
    ['color_contrast_attribute', COMP, 'export function Probe() {\n  return <div data-accent="color-contrast(var(--a) vs var(--b))" />;\n}\n', 'goru/no-raw-colors'],
    ['colors_in_ts_file', HOOK.replace('probe', 'useTheme'), "const PALETTE = ['#fff', 'white', 'oklch(50% 0.1 200)'];\nexport const palette = PALETTE;\n", 'goru/no-raw-colors'],
    ['alpha_inside_calc', COMP, "export const overlay = 'rgb(0 0 0 / calc(1 - var(--x)))';\n", 'goru/no-raw-colors'],
    ['nested_parentheses', COMP, "export const tint = 'hsl(from var(--c) h s l / calc(var(--a) + .1))';\n", 'goru/no-raw-colors'],
    ['css_hex_escape', COMP, "export const ink = 'r\\\\67 b(0,0,0)';\n", 'goru/no-raw-colors'],
    ['comment_between_name_and_paren', COMP, "export const ink = 'rgb/**/(0,0,0)';\n", 'goru/no-raw-colors'],
    ['device_cmyk', COMP, "export const ink = 'device-cmyk(0 0 0 1)';\n", 'goru/no-raw-colors'],
    ['color_function_inside_data_url', COMP, "export const bg = `url(\"data:image/svg+xml,<svg><rect width='4' height='4' fill='rgb(255,0,0)'/></svg>\")`;\n", 'goru/no-raw-colors'],
    ['url_encoded_hex_inside_data_url', COMP, "export const bg = `url(\"data:image/svg+xml,%3Csvg%3E%3Cpath fill='%23fff'/%3E%3C/svg%3E\")`;\n", 'goru/no-raw-colors'],
  ]);
  await passes([
    ['tokens_class_names_and_gradient_urls', 'src/components/Sparkline.tsx', "const ICON_FILL = 'currentColor';\nexport function Sparkline() {\n  return (\n    <svg id=\"sparkline\" className=\"chart-accent\" style={{ color: 'var(--fg)', backgroundImage: 'url(#sparkline)', fontFamily: 'Red Hat Display, tan', boxShadow: '0 0 0 var(--shadow)', animationName: 'pulse' }}>\n      <defs>\n        <linearGradient id=\"sparkline\">\n          <stop offset=\"0%\" stopColor=\"var(--gradient-from)\" />\n        </linearGradient>\n      </defs>\n      <path d=\"M0 0\" fill={ICON_FILL} stroke=\"url(#sparkline)\" />\n      <path d=\"M1 1\" fill=\"transparent\" stroke=\"inherit\" />\n      <a href=\"#sparkline\">link</a>\n    </svg>\n  );\n}\n"],
    ['url_fragment_references_are_not_colors', COMP, `export function Probe() {\n  return <path stroke="url(#fade)" style={{ maskImage: "url('#abc')" }} fill="currentColor" />;\n}\n`],
    ['non_data_url_color_like_names_are_not_colors', COMP, `export function Probe() {\n  return <div style={{ backgroundImage: "url('https://example.com/color(1).png')" }} />;\n}\n`],
  ]);
});

test('ESLint caps production file lines while exempting test files from size and color caps', async () => {
  await expectPass('ts_exact_400', 'src/state/exact.ts', tsLines(400));
  await expectRule('ts_over_401', 'src/state/exact.ts', tsLines(401), 'goru/max-file-lines', FILE_LINES_FIX);
  await expectPass('ts_cr_separated_400', 'src/state/exact.ts', tsLines(400).replaceAll('\n', '\r'));
  await expectRule('ts_cr_separated_401', 'src/state/exact.ts', tsLines(401).replaceAll('\n', '\r'), 'goru/max-file-lines');
  await passes([
    ['test_file_over_400_lines', 'src/state/big.test.ts', tsLines(450)],
    ['raw_color_in_test_file', 'src/hooks/probe.test.ts', "export const accent = '#fff';\n"],
  ]);
  await fails([['test_file_comment_is_forbidden', 'src/state/big.test.ts', '// test comment\nexport const x = 1;\n', 'goru/no-comments']]);
});
