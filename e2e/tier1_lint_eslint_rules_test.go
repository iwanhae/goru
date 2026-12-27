//go:build e2e

package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const (
	fetchFixMessage    = "Add a function in web/src/api/client.ts and call that instead so every request shares error handling."
	storageFixMessage  = "Add an accessor in web/src/state/storage.ts and call that instead so storage keys and URLs stay in one place."
	uncountableProps   = "declares props through a form that cannot be counted here (imported, merged, generic, inherited, or utility type; React.FC; a class; or a wrapper other than a single memo(function ...)). Declare the component as a plain function or memo(function ...) whose props interface is declared directly in the component file so max-component-props can verify it stays at or below 12."
	domainObjectFix    = "Group related props into a domain object like ComposerProps in web/src/components/Composer.tsx ({ draft, model, context, tools })."
	concurrentBanFix   = "Concurrent React features are banned here: latest-value refs are assigned during render, so a render that React discards would leave them stale. Keep updates synchronous (no startTransition, useTransition, useDeferredValue, or Suspense) and see ARCHITECTURE.md."
	reactAliasFix      = "Import 'react' only through named specifiers or a type-only namespace (import { useState } from 'react'; import type * as React from 'react') so the ban on startTransition, useTransition, useDeferredValue, and Suspense cannot be bypassed through aliases such as const { startTransition: st } = React."
	timelineUpdaterFix = "Timeline state is reduced in state/timeline.ts and applied as a whole value: compute the next state from timelineRef.current and call setTimeline(next) directly instead of passing an updater function."
	timelineAliasFix   = "Keep the timeline setter under the name setTimeline: an alias (const set = setTimeline, const [timeline, update] = useState(...), or { s: setTimeline }) would hide an updater function from this check. Compute the next state from timelineRef.current and call setTimeline(next) directly."
	rawColorFixMessage = "Use a class from web/src/styles backed by a var(--token) from web/src/styles/tokens.css so light and dark themes stay consistent."
	layerGuide         = "state <- api/client.ts <- hooks <- App.tsx and state <- components <- App.tsx"
	layerDownwardFix   = "Dependencies must point downward (" + layerGuide + ")"
	layerRegisterFix   = "Move the file into the matching layer, or register the directory in `LAYERS` and `ALLOWED_LAYER_IMPORTS` in web/eslint.config.js together with the layers it may import."
	layerLiteralFix    = "Pass a single literal path so layer-boundaries can verify it (" + layerGuide + ")."
	layerGlobFix       = "or it is a glob with brace, bracket, or negation syntax ({a,b}, [ab], !x) whose first directory segment does not tell which layers it reaches. " + layerLiteralFix
	reflectBanFix      = "`Reflect` is banned: reading or writing a property through it (Reflect.get(window, 'fetch'), Reflect.set(globalThis, 'history', x), Reflect.has(window, 'localStorage')) hides the accessed name from the global bans; use direct property access."
	hookAliasFix       = "Keep the React hook names useState and useReducer: a binding under another local name (import { useState as us } from 'react'; const us = useState; const { useState: us } = hooks; export { useState as us }) hides the timeline setter from the setTimeline checks (const [timeline, update] = us(...)). Compute the next state from timelineRef.current and call setTimeline(next) directly."
	fileLinesFix       = "File has 401 lines (maximum 400). Split it by responsibility (as web/src/state/timeline.ts and web/src/state/restore.ts do) and keep each module focused."
	effectDepsFix      = "in effect dependency arrays; inline the logic in the effect or read via a ref to prevent refetch/render cycles."
	frameFetchFix      = "Reading 'fetch' off a frame (frames[0].fetch) bypasses the ban on calling it outside web/src/api/client.ts. " + fetchFixMessage
	frameStorageFix    = "Reading storage, location, or history off a frame (frames[0].localStorage) bypasses the ban on touching it outside web/src/state/storage.ts. " + storageFixMessage
)

func assertESLintReports(t *testing.T, name string, res CmdResult, parsed []ESLintFileResult, ruleID, messagePart string) {
	t.Helper()
	if res.ExitCode != 1 {
		t.Fatalf("%s: expected eslint exit code 1, got %d\nmessages=%+v", name, res.ExitCode, parsed[0].Messages)
	}
	for _, m := range parsed[0].Messages {
		if m.RuleID == ruleID && m.Severity == 2 && strings.Contains(m.Message, messagePart) {
			return
		}
	}
	t.Fatalf("%s: expected eslint rule %q (severity 2) with a message containing %q, got messages=%+v", name, ruleID, messagePart, parsed[0].Messages)
}

func propsInterface(name string, count int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\ninterface %s {\n", name)
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&b, "  p%d: string;\n", i)
	}
	b.WriteString("}\n")
	return b.String()
}

func stageWebLintCopy(t *testing.T, webDir string, violations map[string]string) string {
	t.Helper()
	lintCopy := t.TempDir()
	rootFiles := fstest.MapFS{}
	for _, name := range []string{
		"package.json",
		"eslint.config.js",
		"stylelint.config.mjs",
		"vite.config.ts",
		"tsconfig.json",
		"tsconfig.node.json",
	} {
		data, err := os.ReadFile(filepath.Join(webDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		rootFiles[name] = &fstest.MapFile{Data: append([]byte(violations[name]), data...)}
	}
	if err := os.CopyFS(lintCopy, rootFiles); err != nil {
		t.Fatalf("copy the web root files: %v", err)
	}
	source, err := fs.Sub(os.DirFS(webDir), "src")
	if err != nil {
		t.Fatalf("open the web/src tree: %v", err)
	}
	if err := os.CopyFS(filepath.Join(lintCopy, "src"), source); err != nil {
		t.Fatalf("copy the web/src tree: %v", err)
	}
	if err := os.Symlink(filepath.Join(webDir, "node_modules"), filepath.Join(lintCopy, "node_modules")); err != nil {
		t.Fatalf("link node_modules into the lint copy: %v", err)
	}
	return lintCopy
}

func eslintOutputPairsRuleWithFile(output, file, rule string) bool {
	_, block, found := strings.Cut(output, file+"\n")
	if !found {
		return false
	}
	section, _, _ := strings.Cut(block, "\n\n")
	for line := range strings.SplitSeq(section, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[len(fields)-1] == rule {
			return true
		}
	}
	return false
}

func TestTier1_WebLint_ESLintCoreRulesRejectFetchAndStorageOutsideOwnerFiles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		rule    string
		message string
	}{
		{
			name:    "bare_fetch",
			file:    "src/hooks/probe.ts",
			source:  "export const load = () => fetch('/api/config');\n",
			rule:    "no-restricted-globals",
			message: "Unexpected use of 'fetch'. " + fetchFixMessage,
		},
		{
			name:    "window_fetch",
			file:    "src/hooks/probe.ts",
			source:  "export const load = () => window.fetch('/api/config');\n",
			rule:    "no-restricted-properties",
			message: "'window.fetch' is restricted from being used. " + fetchFixMessage,
		},
		{
			name:    "bare_local_storage",
			file:    "src/hooks/probe.ts",
			source:  "export const read = () => localStorage.getItem('goru.theme');\n",
			rule:    "no-restricted-globals",
			message: "Unexpected use of 'localStorage'. " + storageFixMessage,
		},
		{
			name:    "window_local_storage",
			file:    "src/hooks/probe.ts",
			source:  "export const read = () => window.localStorage.getItem('goru.theme');\n",
			rule:    "no-restricted-properties",
			message: "'window.localStorage' is restricted from being used. " + storageFixMessage,
		},
		{
			name:    "global_this_session_storage",
			file:    "src/hooks/probe.ts",
			source:  "export const read = () => globalThis.sessionStorage.getItem('goru.theme');\n",
			rule:    "no-restricted-properties",
			message: "'globalThis.sessionStorage' is restricted from being used. " + storageFixMessage,
		},
		{
			name:    "self_history",
			file:    "src/hooks/probe.ts",
			source:  "export const back = () => self.history.back();\n",
			rule:    "no-restricted-properties",
			message: "'self.history' is restricted from being used. " + storageFixMessage,
		},
		{
			name:    "document_location",
			file:    "src/App.tsx",
			source:  "export const hash = () => document.location.hash;\n",
			rule:    "no-restricted-properties",
			message: "'document.location' is restricted from being used. " + storageFixMessage,
		},
		{
			name:    "local_storage_inside_api_client",
			file:    "src/api/client.ts",
			source:  "export const read = () => localStorage.getItem('goru.theme');\n",
			rule:    "no-restricted-globals",
			message: storageFixMessage,
		},
		{
			name:    "fetch_inside_state_storage",
			file:    "src/state/storage.ts",
			source:  "export const load = () => fetch('/api/config');\n",
			rule:    "no-restricted-globals",
			message: fetchFixMessage,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, tc.rule, tc.message)
	}
}

func TestTier1_WebLint_ESLintRejectsCommentUndefAndUnusedInConfigFiles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		rule    string
		message string
	}{
		{
			name:    "comment_in_eslint_config",
			file:    "eslint.config.js",
			source:  "// stray note\nexport default [];\n",
			rule:    "goru/no-comments",
			message: "Comments are forbidden in web/ source and config files; delete this comment and express intent through naming, structure, or the commit message. Lint violations must be fixed, not suppressed.",
		},
		{
			name:    "disable_comment_cannot_suppress_no_undef",
			file:    "eslint.config.js",
			source:  "/* eslint-disable no-undef */\nconst config = undefinedGlobal;\nexport default config;\n",
			rule:    "no-undef",
			message: "'undefinedGlobal' is not defined.",
		},
		{
			name:    "unused_var_in_stylelint_config",
			file:    "stylelint.config.mjs",
			source:  "import stylelint from 'stylelint';\nconst unusedOption = 1;\nexport default stylelint;\n",
			rule:    "no-unused-vars",
			message: "'unusedOption' is assigned a value but never used.",
		},
		{
			name:    "unused_var_in_vite_config",
			file:    "vite.config.ts",
			source:  "import { defineConfig } from 'vite';\nconst unusedOption = 1;\nexport default defineConfig({});\n",
			rule:    "@typescript-eslint/no-unused-vars",
			message: "'unusedOption' is assigned a value but never used.",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, tc.rule, tc.message)
	}
	resDisable, parsedDisable := runESLintStdin(t, "eslint.config.js", "/* eslint-disable no-undef */\nconst config = undefinedGlobal;\nexport default config;\n")
	assertESLintReports(t, "disable_comment_is_itself_reported", resDisable, parsedDisable, "goru/no-comments", "Comments are forbidden")
}

func TestTier1_WebLint_LintScriptLintsRootConfigFiles(t *testing.T) {
	t.Parallel()
	webDir := filepath.Join(findRepoRoot(t), "web")
	lintCopy := stageWebLintCopy(t, webDir, map[string]string{
		"eslint.config.js":     "/* stray note */\n",
		"stylelint.config.mjs": "const unusedStyleOption = 1;\n",
		"vite.config.ts":       "const unusedViteOption = 1;\n",
	})

	res := runCmd(t, lintCopy, nil, "", 2*time.Minute, "npm", "run", "lint")
	if res.ExitCode != 1 {
		t.Fatalf("expected npm run lint to fail with exit code 1 on broken config files, got %d\noutput:\n%s", res.ExitCode, res.Combined)
	}
	for _, want := range [][2]string{
		{"eslint.config.js", "goru/no-comments"},
		{"stylelint.config.mjs", "no-unused-vars"},
		{"vite.config.ts", "@typescript-eslint/no-unused-vars"},
	} {
		if !eslintOutputPairsRuleWithFile(res.Combined, want[0], want[1]) {
			t.Fatalf("expected npm run lint to report %s under %s, got output:\n%s", want[1], want[0], res.Combined)
		}
	}
}

func TestTier1_WebLint_LintScriptsLintUnexpectedRootFiles(t *testing.T) {
	t.Parallel()
	webDir := filepath.Join(findRepoRoot(t), "web")
	lintCopy := stageWebLintCopy(t, webDir, nil)
	writeFixtureFiles(t, lintCopy, map[string]string{
		"Foo.tsx":   "// stray note\nexport const x = 1;\n",
		"foo.ts":    generateTSLines(401),
		"Foo.jsx":   "// stray note\nexport const x = <div />;\n",
		"theme.css": ".probe-box {\n  color: #fff;\n}\n",
	})

	lintRes := runCmd(t, lintCopy, nil, "", 2*time.Minute, "npm", "run", "lint")
	if lintRes.ExitCode != 1 {
		t.Fatalf("expected npm run lint to fail on unexpected root source files, got %d\noutput:\n%s", lintRes.ExitCode, lintRes.Combined)
	}
	for _, want := range [][2]string{
		{"Foo.tsx", "goru/no-comments"},
		{"foo.ts", "goru/max-file-lines"},
		{"Foo.jsx", "goru/no-comments"},
	} {
		if !eslintOutputPairsRuleWithFile(lintRes.Combined, want[0], want[1]) {
			t.Fatalf("expected npm run lint to report %s under %s, got output:\n%s", want[1], want[0], lintRes.Combined)
		}
	}

	cssRes := runCmd(t, lintCopy, nil, "", 2*time.Minute, "npm", "run", "lint:css")
	if cssRes.ExitCode != 2 {
		t.Fatalf("expected npm run lint:css to fail on a raw-hex root stylesheet, got %d\noutput:\n%s", cssRes.ExitCode, cssRes.Combined)
	}
	for _, want := range []string{"theme.css", "color-no-hex", "Hex colors are raw colors."} {
		if !strings.Contains(cssRes.Combined, want) {
			t.Fatalf("expected npm run lint:css output to contain %q, got:\n%s", want, cssRes.Combined)
		}
	}
}

func TestTier1_WebLint_ESLintLintsUnexpectedRootSourceFiles(t *testing.T) {
	t.Parallel()
	resComment, parsedComment := runESLintStdin(t, "Foo.tsx", "// stray note\nexport const x = 1;\n")
	assertESLintReports(t, "root_tsx_comment", resComment, parsedComment, "goru/no-comments", "Comments are forbidden in web/ source and config files")

	resJsx, parsedJsx := runESLintStdin(t, "Foo.jsx", "// stray note\nexport const x = <div />;\n")
	assertESLintReports(t, "root_jsx_comment", resJsx, parsedJsx, "goru/no-comments", "Comments are forbidden in web/ source and config files")

	resLines, parsedLines := runESLintStdin(t, "foo.ts", generateTSLines(401))
	assertESLintReports(t, "root_ts_over_400_lines", resLines, parsedLines, "goru/max-file-lines", fileLinesFix)

	resRules, parsedRules := runESLintStdin(
		t,
		"Theme.tsx",
		"export function Theme() {\n  void fetch('/api/theme');\n  return <div style={{ color: '#fff' }}>theme</div>;\n}\n",
	)
	assertESLintReports(t, "root_tsx_fetch", resRules, parsedRules, "no-restricted-globals", "Unexpected use of 'fetch'. "+fetchFixMessage)
	assertESLintReports(t, "root_tsx_raw_color", resRules, parsedRules, "goru/no-raw-colors", "Raw color '#fff' in the color property. "+rawColorFixMessage)

	resProps, parsedProps := runESLintStdin(t, "Card.tsx", buildReactComponentWithNProps(13))
	assertESLintReports(t, "root_tsx_component_props", resProps, parsedProps, "goru/max-component-props", "takes 13 props (maximum 12). "+domainObjectFix)
}

func TestTier1_WebLint_ESLintRestrictsRootJavaScriptFilesLikeSources(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		rule    string
		message string
	}{
		{name: "bare_fetch_in_vendor_js", file: "vendor.js", source: "export const load = () => fetch('/api/config');\n", rule: "no-restricted-globals", message: "Unexpected use of 'fetch'. " + fetchFixMessage},
		{name: "window_fetch_in_a_root_mjs_module", file: "probe.mjs", source: "export const load = () => window.fetch('/api/config');\n", rule: "no-restricted-properties", message: "'window.fetch' is restricted from being used. " + fetchFixMessage},
		{name: "global_this_fetch_in_a_root_cjs_module", file: "probe.cjs", source: "module.exports = () => globalThis.fetch('/api/config');\n", rule: "no-restricted-properties", message: "'globalThis.fetch' is restricted from being used. " + fetchFixMessage},
		{name: "local_storage_in_vendor_js", file: "vendor.js", source: "export const read = () => localStorage.getItem('goru.theme');\n", rule: "no-restricted-globals", message: "Unexpected use of 'localStorage'. " + storageFixMessage},
		{name: "session_storage_in_vendor_js", file: "vendor.js", source: "export const read = () => sessionStorage.getItem('goru.theme');\n", rule: "no-restricted-globals", message: "Unexpected use of 'sessionStorage'. " + storageFixMessage},
		{name: "window_location_in_a_root_jsx_file", file: "Probe.jsx", source: "export const hash = () => window.location.hash;\n", rule: "no-restricted-properties", message: "'window.location' is restricted from being used. " + storageFixMessage},
		{name: "bare_history_in_vendor_js", file: "vendor.js", source: "export const back = () => history.back();\n", rule: "no-restricted-globals", message: "Unexpected use of 'history'. " + storageFixMessage},
		{name: "fetch_off_a_frame_in_vendor_js", file: "vendor.js", source: "export const load = () => frames[0].fetch('/api/config');\n", rule: "no-restricted-syntax", message: frameFetchFix},
		{name: "start_transition_in_vendor_js", file: "vendor.js", source: "export const commit = () => startTransition(() => {});\n", rule: "no-restricted-syntax", message: concurrentBanFix},
		{name: "react_suspense_in_a_root_jsx_file", file: "Probe.jsx", source: "export const P = () => <React.Suspense fallback={null}>pending</React.Suspense>;\n", rule: "no-restricted-syntax", message: concurrentBanFix},
		{name: "concurrent_import_in_vendor_js", file: "vendor.js", source: "import { useTransition } from 'react';\nexport const commit = useTransition;\n", rule: "no-restricted-imports", message: "'useTransition' import from 'react' is restricted. " + concurrentBanFix},
		{name: "default_react_import_in_vendor_js", file: "vendor.js", source: "import React from 'react';\nexport const commit = () => React.startTransition(() => {});\n", rule: "no-restricted-syntax", message: reactAliasFix},
		{name: "timeline_updater_in_vendor_js", file: "vendor.js", source: "export const update = (setTimeline) => setTimeline((prev) => prev + 1);\n", rule: "no-restricted-syntax", message: timelineUpdaterFix},
		{name: "timeline_alias_in_vendor_js", file: "vendor.js", source: "export const alias = (setTimeline) => {\n  const set = setTimeline;\n  return set;\n};\n", rule: "no-restricted-syntax", message: timelineAliasFix},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, tc.rule, tc.message)
	}
}

func TestTier1_WebLint_ESLintRejectsConcurrentFeatureImportAliases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		rule    string
		message string
	}{
		{
			name:    "aliased_start_transition_import",
			file:    "src/components/Probe.tsx",
			source:  "import { startTransition as st, Suspense as S } from 'react';\nexport const commit = () => st(() => {});\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n",
			rule:    "no-restricted-imports",
			message: "'startTransition' import from 'react' is restricted. " + concurrentBanFix,
		},
		{
			name:    "aliased_suspense_import",
			file:    "src/components/Probe.tsx",
			source:  "import { startTransition as st, Suspense as S } from 'react';\nexport const commit = () => st(() => {});\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n",
			rule:    "no-restricted-imports",
			message: "'Suspense' import from 'react' is restricted. " + concurrentBanFix,
		},
		{
			name:    "aliased_hook_imports",
			file:    "src/hooks/probe.ts",
			source:  "import { useTransition as ut, useDeferredValue as udv } from 'react';\nexport function useProbe(value: string) {\n  ut();\n  return udv(value);\n}\n",
			rule:    "no-restricted-imports",
			message: "'useTransition' import from 'react' is restricted. " + concurrentBanFix,
		},
		{
			name:    "namespace_value_import",
			file:    "src/hooks/probe.ts",
			source:  "import * as React from 'react';\nconst st = React.startTransition;\nexport const commit = () => st(() => {});\n",
			rule:    "no-restricted-imports",
			message: "import is invalid because 'startTransition', 'useTransition', 'useDeferredValue', and 'Suspense' from 'react' are restricted. " + concurrentBanFix,
		},
		{
			name:    "default_import_alias",
			file:    "src/hooks/probe.ts",
			source:  "import React from 'react';\nconst { startTransition: st } = React;\nexport const commit = () => st(() => {});\n",
			rule:    "no-restricted-syntax",
			message: reactAliasFix,
		},
		{
			name:    "dynamic_import_alias",
			file:    "src/hooks/probe.ts",
			source:  "const { startTransition: st } = await import('react');\nexport const commit = () => st(() => {});\n",
			rule:    "no-restricted-syntax",
			message: reactAliasFix,
		},
		{
			name:    "re_export_alias",
			file:    "src/hooks/probe.ts",
			source:  "export { startTransition as st } from 'react';\n",
			rule:    "no-restricted-imports",
			message: "'startTransition' import from 'react' is restricted. " + concurrentBanFix,
		},
		{
			name:    "alias_in_test_file",
			file:    "src/hooks/probe.test.ts",
			source:  "import { Suspense as S } from 'react';\nexport const shell = S;\n",
			rule:    "no-restricted-imports",
			message: "'Suspense' import from 'react' is restricted. " + concurrentBanFix,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, tc.rule, tc.message)
	}

	resAlias, parsedAlias := runESLintStdin(t, "src/hooks/probe.ts", "import * as React from 'react';\nconst { startTransition: st } = React;\nexport const commit = () => st(() => {});\n")
	assertESLintReports(t, "namespace_value_import_states_the_fix", resAlias, parsedAlias, "no-restricted-syntax", reactAliasFix)
	resAllowedOnly, parsedAllowedOnly := runESLintStdin(t, "src/components/Probe.tsx", "import * as React from 'react';\nexport function Probe() {\n  const [count, setCount] = React.useState(0);\n  return <button onClick={() => setCount(count + 1)}>{count}</button>;\n}\n")
	assertESLintReports(t, "namespace_used_only_for_allowed_names", resAllowedOnly, parsedAllowedOnly, "no-restricted-syntax", reactAliasFix)
}

func TestTier1_WebLint_ESLintRejectsWindowAliasBypasses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		source  string
		message string
	}{
		{name: "top_fetch", source: "export const load = () => top.fetch('/api/config');\n", message: "'top.fetch' is restricted from being used. " + fetchFixMessage},
		{name: "parent_fetch", source: "export const load = () => parent.fetch('/api/config');\n", message: "'parent.fetch' is restricted from being used. " + fetchFixMessage},
		{name: "frames_fetch", source: "export const load = () => frames.fetch('/api/config');\n", message: "'frames.fetch' is restricted from being used. " + fetchFixMessage},
		{name: "parent_local_storage", source: "export const read = () => parent.localStorage.getItem('goru.theme');\n", message: "'parent.localStorage' is restricted from being used. " + storageFixMessage},
		{name: "frames_location", source: "export const hash = () => frames.location.hash;\n", message: "'frames.location' is restricted from being used. " + storageFixMessage},
		{name: "top_history", source: "export const back = () => top.history.back();\n", message: "'top.history' is restricted from being used. " + storageFixMessage},
		{name: "top_session_storage", source: "export const clear = () => top.sessionStorage.clear();\n", message: "'top.sessionStorage' is restricted from being used. " + storageFixMessage},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/hooks/probe.ts", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-properties", tc.message)
	}
}

func TestTier1_WebLint_ESLintRejectsGlobalsInNonOwnerTests(t *testing.T) {
	t.Parallel()
	const fetchSource = "export const load = () => fetch('/api/config');\n"
	const storageSource = "export const read = () => localStorage.getItem('goru.theme');\n"
	cases := []struct {
		name    string
		file    string
		source  string
		rule    string
		message string
	}{
		{name: "fetch_in_hook_test", file: "src/hooks/probe.test.ts", source: fetchSource, rule: "no-restricted-globals", message: "Unexpected use of 'fetch'. " + fetchFixMessage},
		{name: "storage_in_hook_test", file: "src/hooks/probe.test.ts", source: storageSource, rule: "no-restricted-globals", message: "Unexpected use of 'localStorage'. " + storageFixMessage},
		{name: "fetch_in_spec_file", file: "src/hooks/probe.spec.ts", source: fetchSource, rule: "no-restricted-globals", message: "Unexpected use of 'fetch'. " + fetchFixMessage},
		{name: "fetch_in_tests_directory", file: "src/hooks/__tests__/probe.ts", source: fetchSource, rule: "no-restricted-globals", message: "Unexpected use of 'fetch'. " + fetchFixMessage},
		{name: "storage_in_api_test", file: "src/api/client.test.ts", source: storageSource, rule: "no-restricted-globals", message: "Unexpected use of 'localStorage'. " + storageFixMessage},
		{name: "location_in_api_test", file: "src/api/client.test.ts", source: "export const hash = () => window.location.hash;\n", rule: "no-restricted-properties", message: "'window.location' is restricted from being used. " + storageFixMessage},
		{name: "fetch_in_storage_test", file: "src/state/storage.test.ts", source: fetchSource, rule: "no-restricted-globals", message: "Unexpected use of 'fetch'. " + fetchFixMessage},
		{name: "fetch_in_other_state_test", file: "src/state/workspace.test.ts", source: fetchSource, rule: "no-restricted-globals", message: "Unexpected use of 'fetch'. " + fetchFixMessage},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, tc.rule, tc.message)
	}
}

func TestTier1_WebLint_ESLintRejectsTimelineUpdaterFunctions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{
			name:   "arrow_updater",
			file:   "src/hooks/probe.ts",
			source: "export function useProbe(setTimeline: (update: (prev: number) => number) => void) {\n  setTimeline((prev) => prev + 1);\n  return null;\n}\n",
		},
		{
			name:   "function_updater",
			file:   "src/hooks/probe.ts",
			source: "export function useProbe(setTimeline: (update: (prev: number) => number) => void) {\n  setTimeline(function (prev) {\n    return prev + 1;\n  });\n  return null;\n}\n",
		},
		{
			name:   "member_callee_updater_in_tsx",
			file:   "src/components/Probe.tsx",
			source: "export function Probe({ hooks }: { hooks: { setTimeline: (update: (prev: number) => number) => void } }) {\n  hooks.setTimeline((prev) => prev + 1);\n  return null;\n}\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-syntax", timelineUpdaterFix)
	}
}

func TestTier1_WebLint_LayerAndEffectDependencyMessagesStateTheFix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		rule    string
		message string
	}{
		{
			name:    "state_importing_external_package",
			file:    "src/state/probe.ts",
			source:  "import { useState } from 'react';\nexport const h = useState;\n",
			rule:    "goru/layer-boundaries",
			message: "must not import react (an external package). " + layerDownwardFix + "; from src/state/ import only from src/state/.",
		},
		{
			name:    "component_importing_api",
			file:    "src/components/Probe.tsx",
			source:  "import { fetchConfig } from '../api/client';\nexport function Probe() {\n  void fetchConfig;\n  return <div />;\n}\n",
			rule:    "goru/layer-boundaries",
			message: "must not import ../api/client (api). " + layerDownwardFix + "; from src/components/ import only from src/state/ or src/components/.",
		},
		{
			name:    "unregistered_layer",
			file:    "src/lib/probe.ts",
			source:  "export const x = 1;\n",
			rule:    "goru/layer-boundaries",
			message: "src/lib/probe.ts sits in a src/ directory that is not a registered layer (state, api, hooks, components). " + layerRegisterFix,
		},
		{
			name:    "unresolved_dynamic_import",
			file:    "src/components/Probe.tsx",
			source:  "const name = 'useTheme';\nexport const load = () => import(`../hooks/${name}`);\n",
			rule:    "goru/layer-boundaries",
			message: layerLiteralFix,
		},
		{
			name:    "callback_in_effect_deps",
			file:    "src/hooks/probe.ts",
			source:  "import { useEffect, useCallback } from 'react';\nexport function useProbe() {\n  const cb = useCallback(() => {}, []);\n  useEffect(() => {\n    void cb;\n  }, [cb]);\n  return null;\n}\n",
			rule:    "goru/no-callback-in-effect-deps",
			message: "Avoid putting useCallback identifier 'cb' " + effectDepsFix,
		},
		{
			name:    "aliased_use_callback_import_in_effect_deps",
			file:    "src/hooks/probe.ts",
			source:  "import { useEffect, useCallback as useStable } from 'react';\nexport function useProbe() {\n  const cb = useStable(() => {}, []);\n  useEffect(() => {\n    void cb;\n  }, [cb]);\n  return null;\n}\n",
			rule:    "goru/no-callback-in-effect-deps",
			message: "Avoid putting useCallback identifier 'cb' " + effectDepsFix,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, tc.rule, tc.message)
	}
}

func TestTier1_WebLint_ESLintRejectsComponentPropCountBypasses(t *testing.T) {
	t.Parallel()
	props := propsInterface("CardProps", 13)
	uncountable := "Component 'Card' " + uncountableProps
	tooMany := "takes 13 props (maximum 12). " + domainObjectFix
	cases := []struct {
		name    string
		source  string
		message string
	}{
		{
			name:    "react_fc_declarator",
			source:  "import type * as React from 'react';\n" + props + "export const Card: React.FC<CardProps> = ({ p1 }) => <div>{p1}</div>;\n",
			message: uncountable,
		},
		{
			name:    "fc_without_parameter",
			source:  "import type { FC } from 'react';\n" + props + "export const Card: FC<CardProps> = () => <div />;\n",
			message: uncountable,
		},
		{
			name:    "fc_intersection_props",
			source:  "import type { FC } from 'react';\n" + props + "export const Card: FC<CardProps & { note: string }> = ({ p1 }) => <div>{p1}</div>;\n",
			message: uncountable,
		},
		{
			name: "fc_imported_props_type",
			source: "import type { FC } from 'react';\nimport type { ImportedProps } from './imported';\n" +
				"export const Card: FC<ImportedProps> = ({ p1 }) => <div>{p1}</div>;\n",
			message: uncountable,
		},
		{
			name:    "class_component",
			source:  "import { Component } from 'react';\n" + props + "export class Card extends Component<CardProps, { open: boolean }> {\n  render() {\n    return <div>{this.props.p1}</div>;\n  }\n}\n",
			message: uncountable,
		},
		{
			name: "class_with_imported_props_type",
			source: "import { Component } from 'react';\nimport type { ImportedProps } from './imported';\n" +
				"export class Card extends Component<ImportedProps> {\n  render() {\n    return <div />;\n  }\n}\n",
			message: uncountable,
		},
		{
			name:    "non_react_class_in_tsx",
			source:  "interface RegistryEntry {\n  name: string;\n}\nexport class Registry extends Map<string, RegistryEntry> {\n  first() {\n    return this.size;\n  }\n}\n",
			message: "Component 'Registry' " + uncountableProps,
		},
		{
			name: "memo_wrapping_forward_ref",
			source: "import { forwardRef, memo } from 'react';\n" + props +
				"export const Card = memo(forwardRef<HTMLDivElement, CardProps>((props, ref) => <div ref={ref}>{props.p1}</div>));\n",
			message: uncountable,
		},
		{
			name: "nested_memo_wrappers",
			source: "import { memo } from 'react';\n" + props +
				"export const Card = memo(memo(function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}));\n",
			message: uncountable,
		},
		{
			name: "memo_alias",
			source: "import { memo } from 'react';\nconst m = memo;\n" + props +
				"export const Card = m(function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n});\n",
			message: uncountable,
		},
		{
			name: "react_member_memo",
			source: "import * as React from 'react';\n" + props +
				"export const Card = React.memo(function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n});\n",
			message: uncountable,
		},
		{
			name: "higher_order_wrapper",
			source: "import { observer } from 'mobx-react-lite';\n" + props +
				"export const Card = observer(({ p1 }: CardProps) => <div>{p1}</div>);\n",
			message: uncountable,
		},
		{
			name:    "tagged_template_component",
			source:  "import styled from 'styled-components';\nexport const Card = styled.div`\n  display: block;\n`;\n",
			message: uncountable,
		},
		{
			name: "interface_extending_another_interface",
			source: "interface BaseProps {\n  base: string;\n}\ninterface CardProps extends BaseProps {\n" +
				"  p1: string;\n  p2: string;\n  p3: string;\n  p4: string;\n  p5: string;\n  p6: string;\n  p7: string;\n  p8: string;\n  p9: string;\n  p10: string;\n  p11: string;\n  p12: string;\n}\n" +
				"export function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}\n",
			message: uncountable,
		},
		{
			name:    "intersection_type_alias",
			source:  "type CardProps = { p1: string } & { p2: string };\nexport function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}\n",
			message: uncountable,
		},
		{
			name:    "generic_props_type",
			source:  "interface CardProps<T> {\n  value: T;\n}\nexport function Card<T>(props: CardProps<T>) {\n  return <div>{props.value}</div>;\n}\n",
			message: uncountable,
		},
		{
			name:    "untyped_props_parameter",
			source:  "export function Card(props) {\n  return <div>{props.p1}</div>;\n}\n",
			message: uncountable,
		},
		{
			name:    "default_export_anonymous_function",
			source:  props + "export default function ({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}\n",
			message: "Component 'default export' " + tooMany,
		},
		{
			name:    "default_export_arrow_function",
			source:  props + "export default ({ p1 }: CardProps) => <div>{p1}</div>;\n",
			message: "Component 'default export' " + tooMany,
		},
		{
			name:    "default_export_memo_forward_ref",
			source:  "import { forwardRef, memo } from 'react';\n" + props + "export default memo(forwardRef<HTMLDivElement, CardProps>(({ p1 }, ref) => <div ref={ref}>{p1}</div>));\n",
			message: "Component 'default export' " + uncountableProps,
		},
		{
			name: "default_export_anonymous_class",
			source: "import * as React from 'react';\n" + props +
				"export default class extends React.Component<CardProps> {\n  render() {\n    return <div />;\n  }\n}\n",
			message: "Component 'default export' " + uncountableProps,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/components/Card.tsx", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/max-component-props", tc.message)
	}
}

func TestTier1_WebLint_ESLintCountsPropsInSupportedComponentShapes(t *testing.T) {
	t.Parallel()
	props := propsInterface("CardProps", 13)
	cases := []struct {
		name   string
		source string
	}{
		{
			name:   "typed_function_declaration",
			source: props + "export function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n}\n",
		},
		{
			name:   "destructured_function_declaration",
			source: props + "export function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n}\n",
		},
		{
			name:   "rest_props_function_declaration",
			source: props + "export function Card({ p1, ...rest }: CardProps) {\n  return <div>{p1}{JSON.stringify(rest)}</div>;\n}\n",
		},
		{
			name:   "arrow_function_declarator",
			source: props + "export const Card = (props: CardProps) => <div>{props.p1}</div>;\n",
		},
		{
			name:   "named_function_expression_declarator",
			source: props + "export const Card = function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n};\n",
		},
		{
			name: "memo_function_expression",
			source: "import { memo } from 'react';\n" + props +
				"export const Card = memo(function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n});\n",
		},
		{
			name:   "memo_arrow_function",
			source: "import { memo } from 'react';\n" + props + "export const Card = memo(({ p1 }: CardProps) => <div>{p1}</div>);\n",
		},
		{
			name:   "default_export_named_function",
			source: props + "export default function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n}\n",
		},
		{
			name: "default_export_memo_function",
			source: "import { memo } from 'react';\n" + props +
				"export default memo(function Card(props: CardProps) {\n  return <div>{props.p1}</div>;\n});\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/components/Card.tsx", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/max-component-props", "takes 13 props (maximum 12). "+domainObjectFix)
	}
}

func TestTier1_WebLint_ESLintRejectsConcurrentReactFeatures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{
			name:   "start_transition",
			file:   "src/hooks/probe.ts",
			source: "import { startTransition } from 'react';\nexport const commit = () => startTransition(() => {});\n",
		},
		{
			name:   "react_start_transition",
			file:   "src/hooks/probe.ts",
			source: "import * as React from 'react';\nexport const commit = () => React.startTransition(() => {});\n",
		},
		{
			name:   "use_transition",
			file:   "src/hooks/probe.ts",
			source: "import { useTransition } from 'react';\nexport function useProbe() {\n  return useTransition();\n}\n",
		},
		{
			name:   "use_deferred_value",
			file:   "src/hooks/probe.ts",
			source: "import { useDeferredValue } from 'react';\nexport function useProbe(value: string) {\n  return useDeferredValue(value);\n}\n",
		},
		{
			name:   "suspense_element",
			file:   "src/components/Probe.tsx",
			source: "import { Suspense } from 'react';\nexport function Probe() {\n  return <Suspense fallback={null}>pending</Suspense>;\n}\n",
		},
		{
			name:   "react_suspense_element",
			file:   "src/components/Probe.tsx",
			source: "import * as React from 'react';\nexport function Probe() {\n  return <React.Suspense fallback={null}>pending</React.Suspense>;\n}\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-syntax", concurrentBanFix)
	}
}

func TestTier1_WebLint_ESLintRejectsRawColorsInTSX(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		message string
	}{
		{
			name:    "hex_fill_attribute",
			file:    "src/components/Probe.tsx",
			source:  "export function Probe() {\n  return <path fill=\"#fff\" />;\n}\n",
			message: "Raw color '#fff' in the fill attribute. " + rawColorFixMessage,
		},
		{
			name:    "named_stroke_attribute",
			file:    "src/components/Probe.tsx",
			source:  "export function Probe() {\n  return <path stroke=\"red\" />;\n}\n",
			message: "Raw color 'red' in the stroke attribute. ",
		},
		{
			name:    "stop_color_attribute",
			file:    "src/components/Probe.tsx",
			source:  "export function Probe() {\n  return <stop stopColor=\"hsl(210deg 50% 40%)\" />;\n}\n",
			message: "Raw color 'hsl(210deg 50% 40%)' in the stopColor attribute. ",
		},
		{
			name:    "inline_style_object",
			file:    "src/components/Probe.tsx",
			source:  "export function Probe() {\n  return <div style={{ color: '#fff', backgroundColor: 'rgb(1 2 3)' }} />;\n}\n",
			message: "Raw color 'rgb(1 2 3)' in the backgroundColor property. ",
		},
		{
			name:    "style_object_constant",
			file:    "src/components/Probe.tsx",
			source:  "const theme = { color: '#fff' };\nexport function Probe() {\n  return <div style={theme} />;\n}\n",
			message: "Raw color '#fff' in the color property. " + rawColorFixMessage,
		},
		{
			name:    "string_constant_passed_to_fill",
			file:    "src/components/Probe.tsx",
			source:  "const ACCENT = '#ff8800';\nexport function Probe() {\n  return <path fill={ACCENT} />;\n}\n",
			message: "Raw color '#ff8800' in the ACCENT constant. ",
		},
		{
			name:    "computed_style_key",
			file:    "src/components/Probe.tsx",
			source:  "export function Probe() {\n  return <div style={{ ['color']: '#123456' }} />;\n}\n",
			message: "Raw color '#123456' in the color property. ",
		},
		{
			name:    "ternary_branch",
			file:    "src/components/Probe.tsx",
			source:  "export function Probe({ dark }: { dark: boolean }) {\n  return <div style={{ color: dark ? '#fff' : '#000' }} />;\n}\n",
			message: "Raw color '#fff' in a string literal. ",
		},
		{
			name:    "template_literal",
			file:    "src/components/Probe.tsx",
			source:  "export const gradient = () => `linear-gradient(#abc, rgb(1 2 3))`;\n",
			message: "Raw color '#abc' in a template literal. " + rawColorFixMessage,
		},
		{
			name:    "function_local_constant",
			file:    "src/components/Probe.tsx",
			source:  "export function Probe() {\n  const accent = 'rebeccapurple';\n  return <div style={{ color: accent }} />;\n}\n",
			message: "Raw color 'rebeccapurple' in the accent constant. ",
		},
		{
			name:    "color_mix_string_constant",
			file:    "src/hooks/useTheme.ts",
			source:  "const ACCENT_MIX = 'color-mix(in srgb, red, var(--accent))';\nexport const accent = ACCENT_MIX;\n",
			message: "Raw color 'color-mix(in srgb, red, var(--accent))' in the ACCENT_MIX constant. ",
		},
		{
			name:    "color_contrast_attribute",
			file:    "src/components/Probe.tsx",
			source:  "export function Probe() {\n  return <div data-accent=\"color-contrast(var(--a) vs var(--b))\" />;\n}\n",
			message: "Raw color 'color-contrast(var(--a) vs var(--b))' in the data-accent attribute. ",
		},
		{
			name:    "colors_in_ts_file",
			file:    "src/hooks/useTheme.ts",
			source:  "const PALETTE = ['#fff', 'white', 'oklch(50% 0.1 200)'];\nexport const palette = PALETTE;\n",
			message: "Raw color 'oklch(50% 0.1 200)' in a string literal. " + rawColorFixMessage,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/no-raw-colors", tc.message)
	}
}
