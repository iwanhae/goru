//go:build e2e

package e2e

import (
	"testing"
)

func TestTier2_WebLint_ESLintIgnoresLocalFetchAndMemberChains(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{
			name:   "multi_level_member_chain",
			file:   "src/hooks/probe.ts",
			source: "const api = { client: { fetch: () => Promise.resolve() } };\nexport const run = () => api.client.fetch();\n",
		},
		{
			name:   "locally_declared_fetch",
			file:   "src/hooks/probe.ts",
			source: "const fetch = () => Promise.resolve();\nexport const load = () => fetch('/api/config');\n",
		},
		{
			name:   "fetch_parameter",
			file:   "src/hooks/probe.ts",
			source: "export const run = (fetch: () => Promise<void>) => fetch();\n",
		},
		{
			name:   "props_member_named_location",
			file:   "src/components/Probe.tsx",
			source: "interface ProbeProps {\n  location: string;\n}\nexport function Probe({ location }: ProbeProps) {\n  return <div>{location}</div>;\n}\n",
		},
		{
			name:   "object_member_named_history",
			file:   "src/hooks/probe.ts",
			source: "const session = { history: [] };\nexport const count = () => session.history.length;\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintPasses(t, tc.name, res, parsed)
	}
}

func TestTier2_WebLint_OwnerFilesAndTheirTestsMayUseTheirOwnGlobal(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{
			name:   "window_fetch_in_api_client",
			file:   "src/api/client.ts",
			source: "export const load = () => window.fetch('/api/config');\n",
		},
		{
			name:   "window_location_in_state_storage",
			file:   "src/state/storage.ts",
			source: "export const readHash = () => window.location.hash;\n",
		},
		{
			name:   "stubbed_global_fetch_in_api_test",
			file:   "src/api/client.test.ts",
			source: "export function withFetch(stub: typeof fetch) {\n  globalThis.fetch = stub;\n}\n",
		},
		{
			name:   "window_and_local_storage_in_storage_test",
			file:   "src/state/storage.test.ts",
			source: "Object.assign(globalThis, { window: { history: [] }, localStorage: {} });\n(window.location as unknown as { pathname: string }).pathname = '/app/index.html';\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintPasses(t, tc.name, res, parsed)
	}
}

func TestTier2_WebLint_TypeOnlyReactImportsAndNamedAliasesPass(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{
			name:   "type_only_namespace_import",
			file:   "src/components/Card.tsx",
			source: "import type * as React from 'react';\nexport const Card = ({ label, onPick }: { label: string; onPick: React.MouseEventHandler<HTMLButtonElement> }) => <button onClick={onPick}>{label}</button>;\n",
		},
		{
			name:   "inline_type_suspense_specifier",
			file:   "src/components/Probe.tsx",
			source: "import { type Suspense, useState } from 'react';\nexport function Probe() {\n  const [fallback] = useState<Suspense | null>(null);\n  return <div>{fallback}</div>;\n}\n",
		},
		{
			name:   "aliased_allowed_import",
			file:   "src/components/Probe.tsx",
			source: "import { useRef as useLocalRef } from 'react';\nexport function Probe() {\n  const ref = useLocalRef<HTMLButtonElement>(null);\n  return <button ref={ref}>probe</button>;\n}\n",
		},
		{
			name:   "timeline_hook_keeps_its_name_next_to_another_hook",
			file:   "src/hooks/probe.ts",
			source: "import { useEffect, useState } from 'react';\nexport function useProbe() {\n  const [timeline, setTimeline] = useState(0);\n  const [count, setCount] = useState(0);\n  useEffect(() => {\n    setCount(count + 1);\n    setTimeline(count);\n  }, [count]);\n  return timeline + count;\n}\n",
		},
		{
			name:   "type_only_timeline_hook_import_under_another_name",
			file:   "src/hooks/probe.ts",
			source: "import type { useState as useLocalState } from 'react';\nimport { type useReducer as useLocalReducer } from 'react';\nexport type LocalState = ReturnType<typeof useLocalState>;\nexport type LocalReducer = typeof useLocalReducer;\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintPasses(t, tc.name, res, parsed)
	}
}

func TestTier2_WebLint_OnlySetTimelineRejectsUpdaterFunctions(t *testing.T) {
	t.Parallel()
	source := "const compute = (fn: (prev: number) => number) => fn(0);\n\n" +
		"export function useProbe(\n" +
		"  setTimeline: (next: number, onApplied?: (prev: number) => number) => void,\n" +
		"  update: (fn: (prev: number) => number) => void,\n" +
		"  setStreamingState: (next: boolean | ((prev: boolean) => boolean)) => void,\n" +
		"  setOther: (next: number | ((prev: number) => number)) => void,\n" +
		") {\n" +
		"  update((prev) => prev + 1);\n" +
		"  setStreamingState((prev) => !prev);\n" +
		"  setOther((prev) => prev);\n" +
		"  setTimeline(compute((prev) => prev + 1));\n" +
		"  setTimeline(1, (prev: number) => prev);\n" +
		"  setTimeline(2);\n" +
		"  return null;\n" +
		"}\n"
	res, parsed := runESLintStdin(t, "src/hooks/probe.ts", source)
	assertESLintPasses(t, "updaters_outside_set_timeline_and_whole_value_set_timeline", res, parsed)
}

func TestTier2_WebLint_TwelvePropsPassInEveryComponentDeclarationForm(t *testing.T) {
	t.Parallel()
	props := propsInterface("CardProps", 12)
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
			name:   "arrow_function_declarator",
			source: props + "export const Card = (props: CardProps) => <div>{props.p1}</div>;\n",
		},
		{
			name: "memo_function_expression",
			source: "import { memo } from 'react';\n" + props +
				"export const Card = memo(function Card({ p1 }: CardProps) {\n  return <div>{p1}</div>;\n});\n",
		},
		{
			name:   "default_export_anonymous_function",
			source: props + "export default function ({ p1, p2 }: CardProps) {\n  return <div>{p1}{p2}</div>;\n}\n",
		},
		{
			name:   "inline_props_type_literal",
			source: "export const Card = ({ label }: { label: string }) => <div>{label}</div>;\n",
		},
		{
			name:   "component_reference_returned_by_a_factory",
			source: "export function Tool() {\n  const Icon = getToolIcon('bash');\n  return <Icon />;\n}\n",
		},
		{
			name:   "component_reference_chosen_by_condition",
			source: "export function Sidebar({ mode }: { mode: string }) {\n  const ThemeIcon = mode === 'light' ? Sun : Moon;\n  return <ThemeIcon />;\n}\n",
		},
		{
			name:   "constant_bound_to_a_call_result",
			source: "const DEFAULT_LABEL = formatTokensCompact(128000);\nexport const Card = ({ label }: { label: string }) => <div>{DEFAULT_LABEL}{label}</div>;\n",
		},
		{
			name:   "lowercase_helper_next_to_component",
			source: props + "const renderLabel = (props: CardProps) => <span>{props.p1}</span>;\nexport function Card(props: CardProps) {\n  return <div>{renderLabel(props)}</div>;\n}\n",
		},
		{
			name:   "plain_scalar_prop",
			source: "export function Countdown(seconds: number) {\n  return <span>{seconds}</span>;\n}\n",
		},
		{
			name:   "union_scalar_prop",
			source: "export function Tone(tone: 'light' | 'dark') {\n  return <span>{tone}</span>;\n}\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, "src/components/Card.tsx", tc.source)
		assertESLintPasses(t, tc.name, res, parsed)
	}
}

func TestTier2_WebLint_SynchronousHooksAndLatestValueRefsPass(t *testing.T) {
	t.Parallel()
	source := "import { memo, useEffect, useMemo, useRef, useState } from 'react';\n\n" +
		"export const Counter = memo(function Counter({ label }: { label: string }) {\n" +
		"  const [count, setCount] = useState(0);\n" +
		"  const latest = useRef(count);\n" +
		"  latest.current = count;\n" +
		"  const doubled = useMemo(() => count * 2, [count]);\n" +
		"  useEffect(() => {\n" +
		"    document.title = label;\n" +
		"  }, [label]);\n" +
		"  return <button onClick={() => setCount(count + 1)}>{label}{doubled}{latest.current}</button>;\n" +
		"});\n"
	res, parsed := runESLintStdin(t, "src/components/Counter.tsx", source)
	assertESLintPasses(t, "synchronous_hooks_and_latest_value_refs", res, parsed)

	scoped := "import { useCallback, useEffect } from 'react';\n" +
		"export function ButtonGroup() {\n" +
		"  const handler = useCallback(() => {}, []);\n" +
		"  return <button onClick={handler}>go</button>;\n" +
		"}\n" +
		"export function Field({ handler }: { handler: () => void }) {\n" +
		"  useEffect(() => {\n" +
		"    handler();\n" +
		"  }, [handler]);\n" +
		"  return <div />;\n" +
		"}\n"
	resScoped, parsedScoped := runESLintStdin(t, "src/components/Fields.tsx", scoped)
	assertESLintPasses(t, "callback_rule_scopes_bindings_to_their_component", resScoped, parsedScoped)
}

func TestTier2_WebLint_TokensClassNamesAndGradientURLsPassInTSX(t *testing.T) {
	t.Parallel()
	source := "const ICON_FILL = 'currentColor';\n\n" +
		"export function Sparkline() {\n" +
		"  return (\n" +
		"    <svg id=\"sparkline\" className=\"chart-accent\" style={{ color: 'var(--fg)', backgroundImage: 'url(#sparkline)', fontFamily: 'Red Hat Display, tan', boxShadow: '0 0 0 var(--shadow)', animationName: 'pulse' }}>\n" +
		"      <defs>\n" +
		"        <linearGradient id=\"sparkline\">\n" +
		"          <stop offset=\"0%\" stopColor=\"var(--gradient-from)\" />\n" +
		"        </linearGradient>\n" +
		"      </defs>\n" +
		"      <path d=\"M0 0\" fill={ICON_FILL} stroke=\"url(#sparkline)\" />\n" +
		"      <path d=\"M1 1\" fill=\"transparent\" stroke=\"inherit\" />\n" +
		"      <a href=\"#sparkline\">link</a>\n" +
		"    </svg>\n" +
		"  );\n" +
		"}\n"
	res, parsed := runESLintStdin(t, "src/components/Sparkline.tsx", source)
	assertESLintPasses(t, "tokens_class_names_and_gradient_urls", res, parsed)
}

func TestTier2_WebLint_TestFilesStayExemptFromSizeAndColorCaps(t *testing.T) {
	t.Parallel()
	resColors, parsedColors := runESLintStdin(t, "src/hooks/probe.test.ts", "export const accent = '#fff';\n")
	assertESLintPasses(t, "raw_color_in_test_file", resColors, parsedColors)

	resLines, parsedLines := runESLintStdin(t, "src/hooks/probe.test.ts", generateTSLines(401))
	assertESLintPasses(t, "test_file_over_400_lines", resLines, parsedLines)
}
