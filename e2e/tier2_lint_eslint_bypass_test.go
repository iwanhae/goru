//go:build e2e

package e2e

import (
	"testing"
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

func TestTier2_WebLint_ESLintTreatsImportMetaGlobAsAnImport(t *testing.T) {
	t.Parallel()
	resComponents, parsedComponents := runESLintStdin(t, "src/hooks/probe.ts", "const cards = import.meta.glob('../components/*.tsx');\nexport const x = cards;\n")
	assertESLintReports(t, "glob_into_components_from_hooks", resComponents, parsedComponents, "goru/layer-boundaries", "src/hooks/probe.ts must not import ../components/*.tsx (components). "+layerDownwardFix)

	resTemplate, parsedTemplate := runESLintStdin(t, "src/hooks/probe.ts", "const name = 'useTheme';\nexport const load = () => import.meta.glob(`../components/${name}.tsx`);\n")
	assertESLintReports(t, "glob_with_a_template_path", resTemplate, parsedTemplate, "goru/layer-boundaries", layerLiteralFix)

	resArray, parsedArray := runESLintStdin(t, "src/hooks/probe.ts", "export const load = () => import.meta.glob(['../hooks/*.ts', '../state/*.ts']);\n")
	assertESLintReports(t, "glob_with_an_array_path", resArray, parsedArray, "goru/layer-boundaries", layerLiteralFix)

	resSibling, parsedSibling := runESLintStdin(t, "src/hooks/probe.ts", "const hooks = import.meta.glob('./*.ts');\nexport const x = hooks;\n")
	assertESLintPasses(t, "glob_staying_inside_the_own_layer", resSibling, parsedSibling)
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
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintReports(t, tc.name, res, parsed, "no-restricted-syntax", concurrentBanFix)
	}
}
