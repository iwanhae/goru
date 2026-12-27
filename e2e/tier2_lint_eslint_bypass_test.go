//go:build e2e

package e2e

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTier2_WebLint_ESLintNestedSrcDirectoryCannotEscapeLayerBoundaries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		message string
	}{
		{
			name:    "nested_src_under_hooks_importing_components",
			file:    "src/hooks/src/zz.ts",
			source:  "import { ToolCard } from '../../components/ToolCard';\nexport const x = ToolCard;\n",
			message: "src/hooks/src/zz.ts must not import ../../components/ToolCard (components). " + layerDownwardFix + "; from src/hooks/ import only from src/state/ or src/api/ or src/hooks/.",
		},
		{
			name:    "nested_src_under_components_importing_hooks",
			file:    "src/components/src/zz.ts",
			source:  "import { useWorkspace } from '../../hooks/useWorkspace';\nexport const x = useWorkspace;\n",
			message: "src/components/src/zz.ts must not import ../../hooks/useWorkspace (hooks). " + layerDownwardFix + "; from src/components/ import only from src/state/ or src/components/.",
		},
		{
			name:    "nested_src_as_the_first_segment_is_unregistered",
			file:    "src/src/zz.ts",
			source:  "export const x = 1;\n",
			message: "src/src/zz.ts sits in a src/ directory that is not a registered layer (state, api, hooks, components). " + layerRegisterFix,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/layer-boundaries", tc.message)
	}

	resSibling, parsedSibling := runESLintStdin(t, "src/hooks/src/zz.ts", "import { useTheme } from '../../hooks/useTheme';\nexport const x = useTheme;\n")
	assertESLintPasses(t, "nested_src_file_keeps_its_first_segment_layer_for_sibling_imports", resSibling, parsedSibling)
}

func TestTier2_WebLint_ESLintResolvesAbsoluteSrcPathsLikeRelativeOnes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		message string
	}{
		{
			name:    "absolute_path_into_hooks_from_components",
			file:    "src/components/Probe.tsx",
			source:  "import { useChatStream } from '/src/hooks/useChatStream';\nexport const x = useChatStream;\n",
			message: "src/components/Probe.tsx must not import /src/hooks/useChatStream (hooks). " + layerDownwardFix + "; from src/components/ import only from src/state/ or src/components/.",
		},
		{
			name:    "absolute_path_into_hooks_from_state",
			file:    "src/state/probe.ts",
			source:  "import { useChatStream } from '/src/hooks/useChatStream';\nexport const x = useChatStream;\n",
			message: "src/state/probe.ts must not import /src/hooks/useChatStream (hooks). " + layerDownwardFix + "; from src/state/ import only from src/state/.",
		},
		{
			name:    "absolute_path_into_components_through_a_glob",
			file:    "src/hooks/probe.ts",
			source:  "const cards = import.meta.glob('/src/components/*.tsx');\nexport const x = cards;\n",
			message: "src/hooks/probe.ts must not import /src/components/*.tsx (components). " + layerDownwardFix + "; from src/hooks/ import only from src/state/ or src/api/ or src/hooks/.",
		},
		{
			name:    "absolute_path_with_a_dot_dot_segment",
			file:    "src/hooks/probe.ts",
			source:  "import { ToolCard } from '/src/../src/components/ToolCard';\nexport const x = ToolCard;\n",
			message: "src/hooks/probe.ts must not import /src/../src/components/ToolCard (components). " + layerDownwardFix + "; from src/hooks/ import only from src/state/ or src/api/ or src/hooks/.",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/layer-boundaries", tc.message)
	}

	resSibling, parsedSibling := runESLintStdin(t, "src/hooks/probe.ts", "import { useTheme } from '/src/hooks/useTheme';\nexport const x = useTheme;\n")
	assertESLintPasses(t, "absolute_path_inside_the_own_layer", resSibling, parsedSibling)
}

func TestTier2_WebLint_ESLintTreatsImportMetaGlobAsAnImport(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		source string
	}{
		{name: "glob_into_components_from_hooks", source: "const cards = import.meta.glob('../components/*.tsx');\nexport const x = cards;\n"},
		{name: "eager_glob_into_components_from_hooks", source: "const cards = import.meta.globEager('../components/*.tsx');\nexport const x = cards;\n"},
		{name: "computed_glob_into_components_from_hooks", source: "const cards = import.meta['glob']('../components/*.tsx');\nexport const x = cards;\n"},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/hooks/probe.ts", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/layer-boundaries", "src/hooks/probe.ts must not import ../components/*.tsx (components). "+layerDownwardFix)
	}

	branching := []struct {
		name   string
		source string
	}{
		{name: "brace_glob_spanning_an_allowed_and_a_forbidden_layer", source: "const modules = import.meta.glob('{../state,../components}/*.ts');\nexport const x = modules;\n"},
		{name: "brace_glob_whose_first_branch_is_forbidden", source: "const modules = import.meta.glob('{../hooks,../components}/*.ts');\nexport const x = modules;\n"},
		{name: "brace_glob_at_the_end_of_the_path", source: "const modules = import.meta.glob('../state/{timeline,restore}.ts');\nexport const x = modules;\n"},
		{name: "bracket_glob_in_the_first_directory", source: "const modules = import.meta.glob('../[hs]*/x.ts');\nexport const x = modules;\n"},
		{name: "negated_glob_inside_an_allowed_layer", source: "const modules = import.meta.glob('../state/!(*.test).ts');\nexport const x = modules;\n"},
	}
	for _, tc := range branching {
		res, parsed := runESLintStdin(t, "src/hooks/probe.ts", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/layer-boundaries", layerGlobFix)
	}

	resTemplate, parsedTemplate := runESLintStdin(t, "src/hooks/probe.ts", "const name = 'useTheme';\nexport const load = () => import.meta.glob(`../components/${name}.tsx`);\n")
	assertESLintReports(t, "glob_with_a_template_path", resTemplate, parsedTemplate, "goru/layer-boundaries", layerLiteralFix)

	resArray, parsedArray := runESLintStdin(t, "src/hooks/probe.ts", "export const load = () => import.meta.glob(['../hooks/*.ts', '../state/*.ts']);\n")
	assertESLintReports(t, "glob_with_an_array_path", resArray, parsedArray, "goru/layer-boundaries", layerLiteralFix)

	resSibling, parsedSibling := runESLintStdin(t, "src/hooks/probe.ts", "const hooks = import.meta.glob('./*.ts');\nexport const x = hooks;\n")
	assertESLintPasses(t, "glob_staying_inside_the_own_layer", resSibling, parsedSibling)

	resAllowed, parsedAllowed := runESLintStdin(t, "src/hooks/probe.ts", "const state = import.meta.glob('../state/**/*.ts');\nexport const x = state;\n")
	assertESLintPasses(t, "star_glob_into_an_allowed_layer", resAllowed, parsedAllowed)
}

func TestTier2_WebLint_ESLintConcurrentSyntaxSelectorsCatchRoutesTheImportBanCannotSee(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{
			name:   "global_react_loaded_by_an_unlinted_script_tag",
			file:   "src/hooks/probe.ts",
			source: "export const commit = () => window.React.startTransition(() => {});\n",
		},
		{
			name:   "start_transition_read_off_global_react_and_aliased",
			file:   "src/hooks/probe.ts",
			source: "const st = window.React.startTransition;\nexport const commit = (fn: () => void) => st(fn);\n",
		},
		{
			name:   "suspense_read_off_global_react_and_aliased",
			file:   "src/components/Probe.tsx",
			source: "const S = window.React.Suspense;\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n",
		},
		{
			name:   "destructured_from_a_dynamic_import",
			file:   "src/hooks/probe.ts",
			source: "export const load = () => import('preact/compat').then(({ startTransition: st }) => st(() => {}));\n",
		},
		{
			name:   "destructured_from_a_namespace_import",
			file:   "src/components/Probe.tsx",
			source: "import * as compat from 'preact/compat';\nconst { Suspense: S } = compat;\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n",
		},
		{
			name:   "third_party_package_re_exporting_the_react_api",
			file:   "src/components/Probe.tsx",
			source: "import { startTransition, Suspense } from 'preact/compat';\nexport const commit = () => startTransition(() => {});\nexport function Probe() {\n  return <Suspense fallback={null}>pending</Suspense>;\n}\n",
		},
		{
			name:   "type_only_suspense_import_used_in_jsx",
			file:   "src/components/Probe.tsx",
			source: "import { type Suspense } from 'react';\nexport function Probe() {\n  return <Suspense fallback={null}>pending</Suspense>;\n}\n",
		},
		{
			name:   "locally_defined_start_transition",
			file:   "src/hooks/probe.ts",
			source: "function startTransition(callback: () => void) {\n  callback();\n}\nexport const commit = () => startTransition(() => {});\n",
		},
		{
			name:   "start_transition_through_a_computed_string_key",
			file:   "src/hooks/probe.ts",
			source: "export const commit = () => window.React['startTransition'](() => {});\n",
		},
		{
			name:   "suspense_through_a_computed_string_key",
			file:   "src/components/Probe.tsx",
			source: "const S = window.React['Suspense'];\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n",
		},
		{
			name:   "use_deferred_value_through_an_optional_computed_string_key",
			file:   "src/hooks/probe.ts",
			source: "export const deferred = window.React?.['useDeferredValue'](1);\n",
		},
		{
			name:   "start_transition_destructured_through_a_computed_string_key",
			file:   "src/hooks/probe.ts",
			source: "const { ['startTransition']: st } = window.React;\nexport const commit = () => st(() => {});\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-syntax", concurrentBanFix)
	}

	resTypes, parsedTypes := runESLintStdin(t, "src/components/Probe.tsx", "import { type Suspense, useRef, useState } from 'react';\nimport type * as React from 'react';\nexport function Probe() {\n  const [fallback] = useState<Suspense | null>(null);\n  const ref = useRef<React.JSX.Element>(null);\n  type Mount = typeof React.useState;\n  const mounts: Mount[] = [];\n  return <div ref={ref}>{fallback}{mounts}</div>;\n}\n")
	assertESLintPasses(t, "concurrent_names_in_type_positions_stay_allowed", resTypes, parsedTypes)
}

func TestTier2_WebLint_ESLintRestrictsConcurrentNamesImportedFromAnyModule(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		message string
	}{
		{
			name:    "aliased_named_import",
			file:    "src/components/Probe.tsx",
			source:  "import { startTransition as st, Suspense as S } from 'preact/compat';\nexport const commit = () => st(() => {});\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n",
			message: "'startTransition' import from 'preact/compat' is restricted from being used by a pattern. " + concurrentBanFix,
		},
		{
			name:    "aliased_suspense_import",
			file:    "src/components/Probe.tsx",
			source:  "import { startTransition as st, Suspense as S } from 'preact/compat';\nexport const commit = () => st(() => {});\nexport function Probe() {\n  return <S fallback={null}>pending</S>;\n}\n",
			message: "'Suspense' import from 'preact/compat' is restricted from being used by a pattern. " + concurrentBanFix,
		},
		{
			name:    "namespace_import",
			file:    "src/hooks/probe.ts",
			source:  "import * as compat from 'preact/compat';\nexport const st = compat.startTransition;\n",
			message: "* import is invalid because 'startTransition', 'useTransition', 'useDeferredValue', and 'Suspense' from 'preact/compat' are restricted from being used by a pattern. " + concurrentBanFix,
		},
		{
			name:    "re_export_from_a_scoped_package",
			file:    "src/hooks/probe.ts",
			source:  "export { useTransition as ut } from '@preact/signals';\n",
			message: "'useTransition' import from '@preact/signals' is restricted from being used by a pattern. " + concurrentBanFix,
		},
		{
			name:    "re_export_from_a_relative_module",
			file:    "src/hooks/probe.ts",
			source:  "export { useDeferredValue as udv } from './compat';\n",
			message: "'useDeferredValue' import from './compat' is restricted from being used by a pattern. " + concurrentBanFix,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-imports", tc.message)
	}

	resTypes, parsedTypes := runESLintStdin(t, "src/components/Probe.tsx", "import type { Suspense } from 'preact/compat';\nimport { type startTransition, h } from 'preact/compat';\nexport const node = h('b', null, 'x');\nexport const commit: typeof startTransition = (callback) => callback();\nexport const shell: Suspense | null = null;\n")
	assertESLintPasses(t, "type_only_imports_from_another_module_stay_allowed", resTypes, parsedTypes)

	resAllowed, parsedAllowed := runESLintStdin(t, "src/hooks/probe.ts", "import { h } from 'preact/compat';\nexport const node = h('b', null, 'x');\n")
	assertESLintPasses(t, "allowed_names_from_another_module_stay_allowed", resAllowed, parsedAllowed)
}

func TestTier2_WebLint_ESLintReportsPropsInterfacesDeclaredMoreThanOnce(t *testing.T) {
	t.Parallel()
	first := propsInterface("P", 7)
	second := strings.ReplaceAll(propsInterface("P", 7), "p", "b")
	cases := []struct {
		name   string
		source string
	}{
		{
			name:   "merged_in_the_same_file",
			source: first + second + "export function C(p: P) {\n  return <div>{p.a1}{p.b7}</div>;\n}\n",
		},
		{
			name:   "merged_with_an_exported_interface",
			source: first + "export " + second + "export function C(p: P) {\n  return <div>{p.a1}{p.b7}</div>;\n}\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/components/C.tsx", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/max-component-props", "Component 'C' "+uncountableProps)
	}
}

func TestTier2_WebLint_ESLintRejectsTimelineSetterAliases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{
			name:   "setter_destructured_under_another_name",
			file:   "src/hooks/probe.ts",
			source: "import { useState } from 'react';\nexport function useProbe() {\n  const [timeline, update] = useState(0);\n  update((prev) => prev);\n  return timeline;\n}\n",
		},
		{
			name:   "setter_stored_in_an_object_property",
			file:   "src/hooks/probe.ts",
			source: "import { useState } from 'react';\nexport function useProbe() {\n  const [timeline, setTimeline] = useState(0);\n  const o = { s: setTimeline };\n  o.s((prev) => prev);\n  return timeline;\n}\n",
		},
		{
			name:   "declarator_alias_of_the_setter",
			file:   "src/hooks/probe.ts",
			source: "export function useProbe(setTimeline: (next: number) => void) {\n  const set = setTimeline;\n  set((prev) => prev);\n  return null;\n}\n",
		},
		{
			name:   "assignment_alias_of_the_setter",
			file:   "src/hooks/probe.ts",
			source: "export function useProbe(setTimeline: (next: number) => void, sink: { current: (next: number) => void }) {\n  let set: (next: number) => void;\n  set = setTimeline;\n  sink.current = setTimeline;\n  return null;\n}\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-syntax", timelineAliasFix)
	}

	resNamed, parsedNamed := runESLintStdin(t, "src/hooks/useChatStream.ts", "import { useState } from 'react';\nexport function useProbe() {\n  const [timeline, setTimeline] = useState(0);\n  setTimeline(1);\n  return timeline;\n}\n")
	assertESLintPasses(t, "timeline_state_under_the_set_timeline_name", resNamed, parsedNamed)
}

func TestTier2_WebLint_ESLintRejectsGlobalsReadOffAFrame(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		source  string
		message string
	}{
		{
			name:    "fetch_off_a_frame",
			file:    "src/hooks/probe.ts",
			source:  "export const load = () => frames[0].fetch('/api/config');\n",
			message: frameFetchFix,
		},
		{
			name:    "storage_off_a_frame",
			file:    "src/hooks/probe.ts",
			source:  "export const read = () => frames[0].localStorage.getItem('goru.theme');\n",
			message: frameStorageFix,
		},
		{
			name:    "fetch_off_a_frame_stays_banned_in_the_storage_owner",
			file:    "src/state/storage.ts",
			source:  "export const load = () => frames[0].fetch('/api/config');\n",
			message: frameFetchFix,
		},
		{
			name:    "fetch_off_a_frame_through_a_computed_string_key",
			file:    "src/hooks/probe.ts",
			source:  "export const load = () => frames[0]['fetch']('/api/config');\n",
			message: frameFetchFix,
		},
		{
			name:    "storage_off_a_frame_through_a_computed_string_key",
			file:    "src/hooks/probe.ts",
			source:  "export const read = () => frames[0]['localStorage'].getItem('goru.theme');\n",
			message: frameStorageFix,
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-syntax", tc.message)
	}

	owners := []struct {
		name   string
		file   string
		source string
	}{
		{name: "fetch_off_a_frame_in_the_fetch_owner", file: "src/api/client.ts", source: "export const load = () => frames[0].fetch('/api/config');\n"},
		{name: "fetch_off_a_frame_in_the_owner_test", file: "src/api/client.test.ts", source: "export const load = () => frames[0].fetch('/api/config');\n"},
		{name: "storage_off_a_frame_in_the_storage_owner", file: "src/state/storage.ts", source: "export const read = () => frames[0].localStorage.getItem('goru.theme');\n"},
	}
	for _, tc := range owners {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintPasses(t, tc.name, res, parsed)
	}

	resConcurrent, parsedConcurrent := runESLintStdin(t, "src/api/client.ts", "export const st = window.React.startTransition;\nexport const commit = (fn: () => void) => st(fn);\n")
	assertESLintReports(t, "owner_files_keep_the_concurrent_ban", resConcurrent, parsedConcurrent, "no-restricted-syntax", concurrentBanFix)
	resTimeline, parsedTimeline := runESLintStdin(t, "src/state/storage.ts", "export function useProbe(setTimeline: (next: number) => void) {\n  const set = setTimeline;\n  return set;\n}\n")
	assertESLintReports(t, "owner_files_keep_the_timeline_alias_ban", resTimeline, parsedTimeline, "no-restricted-syntax", timelineAliasFix)
}

func TestTier2_WebLint_ESLintRejectsRawColorEvasions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		source string
		value  string
	}{
		{
			name:   "alpha_inside_a_calc_function",
			source: "export const overlay = 'rgb(0 0 0 / calc(1 - var(--x)))';\n",
			value:  "rgb(0 0 0 / calc(1 - var(--x)))",
		},
		{
			name:   "two_levels_of_nested_parentheses",
			source: "export const tint = 'hsl(from var(--c) h s l / calc(var(--a) + .1))';\n",
			value:  "hsl(from var(--c) h s l / calc(var(--a) + .1))",
		},
		{
			name:   "css_hex_escape_inside_the_function_name",
			source: "export const ink = 'r\\\\67 b(0,0,0)';\n",
			value:  "r\\67 b(0,0,0)",
		},
		{
			name:   "comment_between_the_name_and_the_parenthesis",
			source: "export const ink = 'rgb/**/(0,0,0)';\n",
			value:  "rgb/**/(0,0,0)",
		},
		{
			name:   "device_cmyk",
			source: "export const ink = 'device-cmyk(0 0 0 1)';\n",
			value:  "device-cmyk(0 0 0 1)",
		},
		{
			name:   "color_function_inside_a_data_url",
			source: "export const bg = `url(\"data:image/svg+xml,<svg><rect width='4' height='4' fill='rgb(255,0,0)'/></svg>\")`;\n",
			value:  `url("data:image/svg+xml,<svg><rect width='4' height='4' fill='rgb(255,0,0)'/></svg>")`,
		},
		{
			name:   "url_encoded_hex_inside_a_data_url",
			source: "export const bg = `url(\"data:image/svg+xml,%3Csvg%3E%3Cpath fill='%23fff'/%3E%3C/svg%3E\")`;\n",
			value:  "#fff",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/components/Probe.tsx", tc.source)
		assertESLintReports(t, tc.name, res, parsed, "goru/no-raw-colors", "Raw color '"+tc.value+"' in ")
	}

	resFragments, parsedFragments := runESLintStdin(t, "src/components/Probe.tsx", "export function Probe() {\n  return <path stroke=\"url(#fade)\" style={{ maskImage: \"url('#abc')\" }} fill=\"currentColor\" />;\n}\n")
	assertESLintPasses(t, "url_fragment_references_are_not_colors", resFragments, parsedFragments)

	resNonDataUrl, parsedNonDataUrl := runESLintStdin(t, "src/components/Probe.tsx", "export function Probe() {\n  return <div style={{ backgroundImage: \"url('https://example.com/color(1).png')\" }} />;\n}\n")
	assertESLintPasses(t, "non_data_url_color_like_names_are_not_colors", resNonDataUrl, parsedNonDataUrl)
}

func TestTier2_WebLint_LintScriptLintsMtsAndCtsSources(t *testing.T) {
	t.Parallel()
	webDir := filepath.Join(findRepoRoot(t), "web")
	lintCopy := stageWebLintCopy(t, webDir, nil)
	writeFixtureFiles(t, lintCopy, map[string]string{
		"src/state/probe.mts": "/* probe note */\nimport { useTheme } from '../hooks/useTheme';\nexport const ink = 'white';\n",
		"src/hooks/probe.cts": "// probe note\nexport const x = 1;\n",
		"root-probe.mts":      "// root probe note\nexport const load = () => fetch('/api/config');\n",
		"root-probe.cts":      "/* root probe note */\nexport const hash = () => window.location.hash;\n",
	})

	res := runCmd(t, lintCopy, nil, "", 2*time.Minute, "npm", "run", "lint")
	if res.ExitCode != 1 {
		t.Fatalf("expected npm run lint to fail on .mts and .cts violations, got %d\noutput:\n%s", res.ExitCode, res.Combined)
	}
	for _, want := range [][2]string{
		{"src/state/probe.mts", "goru/no-comments"},
		{"src/state/probe.mts", "goru/layer-boundaries"},
		{"src/state/probe.mts", "goru/no-raw-colors"},
		{"src/hooks/probe.cts", "goru/no-comments"},
		{"root-probe.mts", "goru/no-comments"},
		{"root-probe.mts", "no-restricted-globals"},
		{"root-probe.cts", "goru/no-comments"},
		{"root-probe.cts", "no-restricted-properties"},
	} {
		if !eslintOutputPairsRuleWithFile(res.Combined, want[0], want[1]) {
			t.Fatalf("expected npm run lint to report %s under %s, got output:\n%s", want[1], want[0], res.Combined)
		}
	}
}

func TestTier2_WebLint_ESLintBansPropertyAccessThroughReflect(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{name: "fetch_read_through_reflect_get", file: "src/hooks/probe.ts", source: "export const load = () => Reflect.get(window, 'fetch')('/api/config');\n"},
		{name: "location_written_through_reflect_set", file: "src/hooks/probe.ts", source: "export const go = () => Reflect.set(globalThis, 'location', 'https://example.com/');\n"},
		{name: "storage_probed_through_reflect_has", file: "src/hooks/probe.ts", source: "export const has = () => Reflect.has(window, 'localStorage');\n"},
		{name: "reflect_reached_through_a_computed_key", file: "src/hooks/probe.ts", source: "export const load = () => Reflect['get'](window, 'fetch');\n"},
		{name: "reflect_reached_through_global_this", file: "src/hooks/probe.ts", source: "export const load = () => globalThis.Reflect.get(window, 'fetch');\n"},
		{name: "reflect_reached_through_a_computed_key_on_global_this", file: "src/hooks/probe.ts", source: "export const load = () => globalThis['Reflect'].get(window, 'fetch')('/api/config');\n"},
		{name: "fetch_read_through_reflect_in_the_storage_owner", file: "src/state/storage.ts", source: "export const load = () => Reflect.get(window, 'fetch')('/api/config');\n"},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-syntax", reflectBanFix)
	}
}

func TestTier2_WebLint_ESLintRejectsTimelineHooksBoundUnderAnotherName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{name: "use_state_imported_as_another_name", file: "src/hooks/probe.ts", source: "import { useState as us } from 'react';\nexport function useProbe() {\n  const [timeline, update] = us(0);\n  update((prev) => prev + 1);\n  return timeline;\n}\n"},
		{name: "use_reducer_imported_as_another_name", file: "src/hooks/probe.ts", source: "import { useReducer as r } from 'react';\nexport function useProbe() {\n  return r((state: number) => state, 0);\n}\n"},
		{name: "use_state_imported_as_another_name_from_another_module", file: "src/hooks/probe.ts", source: "import { useState as us } from 'preact/hooks';\nexport const h = us;\n"},
		{name: "use_state_re_exported_as_another_name", file: "src/hooks/probe.ts", source: "export { useState as us } from 'react';\n"},
		{name: "use_state_rebound_to_a_local_name", file: "src/hooks/probe.ts", source: "import { useState } from 'react';\nconst us = useState;\nexport function useProbe() {\n  const [timeline, update] = us(0);\n  update((prev) => prev);\n  return timeline;\n}\n"},
		{name: "use_state_read_off_a_namespace_into_another_name", file: "src/hooks/probe.ts", source: "const us = window.React.useState;\nexport const h = us;\n"},
		{name: "use_state_destructured_under_another_name", file: "src/hooks/probe.ts", source: "const { useState: us } = window.React;\nexport const h = us;\n"},
		{name: "use_state_renamed_inside_the_storage_owner", file: "src/state/storage.ts", source: "import { useState as us } from 'react';\nexport const h = us;\n"},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-syntax", hookAliasFix)
	}

	resNamespace, parsedNamespace := runESLintStdin(t, "src/hooks/probe.ts", "export function useProbe() {\n  const [timeline, update] = window.React.useState(0);\n  update((prev) => prev);\n  return timeline;\n}\n")
	assertESLintReports(t, "timeline_setter_renamed_under_a_namespace_call", resNamespace, parsedNamespace, "no-restricted-syntax", timelineAliasFix)
}
