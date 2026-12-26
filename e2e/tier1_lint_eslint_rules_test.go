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
	uncountableProps   = "declares props through a type that cannot be counted here (imported, generic, or utility type). Declare the props interface directly in the component file so max-component-props can verify it stays at or below 12."
	domainObjectFix    = "Group related props into a domain object like ComposerProps in web/src/components/Composer.tsx ({ draft, model, context, tools })."
	concurrentBanFix   = "Keep updates synchronous (no startTransition, useTransition, useDeferredValue, or Suspense) and see ARCHITECTURE.md."
	rawColorFixMessage = "Use a class from web/src/styles backed by a var(--token) from web/src/styles/tokens.css so light and dark themes stay consistent."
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
			message: "Comments are forbidden in web/ source and config files",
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

func TestTier1_WebLint_ESLintRejectsComponentPropCountBypasses(t *testing.T) {
	t.Parallel()
	props := propsInterface("CardProps", 13)
	cases := []struct {
		name    string
		source  string
		message string
	}{
		{
			name:    "react_fc_declarator",
			source:  "import type * as React from 'react';\n" + props + "export const Card: React.FC<CardProps> = (props) => <div />;\n",
			message: "Component 'Card' takes 13 props (maximum 12). " + domainObjectFix,
		},
		{
			name:    "fc_without_parameter",
			source:  "import type { FC } from 'react';\n" + props + "export const Card: FC<CardProps> = () => <div />;\n",
			message: "Component 'Card' takes 13 props (maximum 12). ",
		},
		{
			name:    "fc_intersection_props",
			source:  "import type { FC } from 'react';\n" + props + "export const Card: FC<CardProps & { note: string }> = (props) => <div />;\n",
			message: "Component 'Card' takes 14 props (maximum 12). ",
		},
		{
			name: "fc_imported_props_type",
			source: "import type { FC } from 'react';\nimport type { ImportedProps } from './imported';\n" +
				"export const Card: FC<ImportedProps> = (props) => <div />;\n",
			message: "Component 'Card' " + uncountableProps,
		},
		{
			name:    "default_export_anonymous_function",
			source:  props + "export default function (props: CardProps) {\n  return <div />;\n}\n",
			message: "Component 'default export' takes 13 props (maximum 12). ",
		},
		{
			name:    "default_export_arrow_function",
			source:  props + "export default (props: CardProps) => <div />;\n",
			message: "Component 'default export' takes 13 props (maximum 12). ",
		},
		{
			name: "class_component",
			source: "import { Component } from 'react';\n" + props +
				"export class Card extends Component<CardProps, { open: boolean }> {\n  render() {\n    return <div />;\n  }\n}\n",
			message: "Component 'Card' takes 13 props (maximum 12). ",
		},
		{
			name: "default_export_anonymous_class",
			source: "import * as React from 'react';\n" + props +
				"export default class extends React.Component<CardProps> {\n  render() {\n    return <div />;\n  }\n}\n",
			message: "Component 'default export' takes 13 props (maximum 12). ",
		},
		{
			name: "class_with_imported_props_type",
			source: "import { Component } from 'react';\nimport type { ImportedProps } from './imported';\n" +
				"export class Card extends Component<ImportedProps> {\n  render() {\n    return <div />;\n  }\n}\n",
			message: "Component 'Card' " + uncountableProps,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/components/Card.tsx", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/max-component-props", tc.message)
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
		source  string
		message string
	}{
		{
			name:    "hex_fill_attribute",
			source:  "export function Probe() {\n  return <path fill=\"#fff\" />;\n}\n",
			message: "Raw color '#fff' in the fill attribute. " + rawColorFixMessage,
		},
		{
			name:    "named_stroke_attribute",
			source:  "export function Probe() {\n  return <path stroke=\"red\" />;\n}\n",
			message: "Raw color 'red' in the stroke attribute. ",
		},
		{
			name:    "stop_color_attribute",
			source:  "export function Probe() {\n  return <stop stopColor=\"hsl(210deg 50% 40%)\" />;\n}\n",
			message: "Raw color 'hsl(210deg 50% 40%)' in the stopColor attribute. ",
		},
		{
			name:    "inline_style_object",
			source:  "export function Probe() {\n  return <div style={{ color: '#fff', backgroundColor: 'rgb(1 2 3)' }} />;\n}\n",
			message: "Raw color 'rgb(1 2 3)' in the style.backgroundColor property. ",
		},
		{
			name:    "string_constant_passed_to_fill",
			source:  "const ACCENT = '#ff8800';\nexport function Probe() {\n  return <path fill={ACCENT} />;\n}\n",
			message: "Raw color '#ff8800' in the fill attribute. ",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/components/Probe.tsx", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/no-raw-colors", tc.message)
	}
}
