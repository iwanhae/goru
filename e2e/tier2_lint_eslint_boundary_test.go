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

func TestTier2_WebLint_OwnerFilesAndTestsMayUseTheirOwnGlobal(t *testing.T) {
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
			name:   "fetch_and_local_storage_in_tests",
			file:   "src/hooks/probe.test.ts",
			source: "export const load = () => fetch('/api/config');\nexport const read = () => localStorage.getItem('goru.theme');\n",
		},
	}
	for _, tc := range cases {
		res, parsed := runESLintStdin(t, tc.file, tc.source)
		assertESLintPasses(t, tc.name, res, parsed)
	}
}

func TestTier2_WebLint_TwelvePropsPassInEveryComponentDeclarationForm(t *testing.T) {
	t.Parallel()
	props := propsInterface("CardProps", 12)
	cases := []struct {
		name   string
		source string
	}{
		{
			name: "react_fc_declarator",
			source: "import type * as React from 'react';\n" + props +
				"export const Card: React.FC<CardProps> = (props) => <div>{props.p1}</div>;\n",
		},
		{
			name: "fc_declarator_intersected_with_local_type",
			source: "import type { FC } from 'react';\n" + props +
				"export const Card: FC<CardProps> & { note: string } = (props) => <div>{props.p1}</div>;\n",
		},
		{
			name:   "fc_without_type_arguments",
			source: "import type { FC } from 'react';\nexport const Card: FC = () => <div />;\n",
		},
		{
			name:   "default_export_anonymous_function",
			source: props + "export default function ({ p1, p2 }: CardProps) {\n  return <div>{p1}{p2}</div>;\n}\n",
		},
		{
			name: "class_component",
			source: "import { Component } from 'react';\n" + props +
				"export class Card extends Component<CardProps, { open: boolean }> {\n  render() {\n    return <div>{this.props.p1}</div>;\n  }\n}\n",
		},
		{
			name: "default_export_anonymous_pure_component",
			source: "import { PureComponent } from 'react';\n" + props +
				"export default class extends PureComponent<CardProps> {\n  render() {\n    return <div>{this.props.p1}</div>;\n  }\n}\n",
		},
		{
			name: "non_react_class_in_tsx",
			source: "interface RegistryEntry {\n  name: string;\n}\n" +
				"export class Registry extends Map<string, RegistryEntry> {\n  first() {\n    return this.size;\n  }\n}\n",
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
}

func TestTier2_WebLint_TokensClassNamesAndGradientURLsPassInTSX(t *testing.T) {
	t.Parallel()
	source := "const ICON_FILL = 'currentColor';\n\n" +
		"export function Sparkline() {\n" +
		"  return (\n" +
		"    <svg id=\"fade\" className=\"chart-accent\" style={{ color: 'var(--fg)', backgroundImage: 'url(#fade)', fontFamily: 'Red Hat Display, tan', animationName: 'tan' }}>\n" +
		"      <defs>\n" +
		"        <linearGradient id=\"fade\">\n" +
		"          <stop offset=\"0%\" stopColor=\"var(--gradient-from)\" />\n" +
		"        </linearGradient>\n" +
		"      </defs>\n" +
		"      <path d=\"M0 0\" fill={ICON_FILL} stroke=\"url(#fade)\" />\n" +
		"      <path d=\"M1 1\" fill=\"transparent\" stroke=\"inherit\" />\n" +
		"      <a href=\"#fade\">link</a>\n" +
		"    </svg>\n" +
		"  );\n" +
		"}\n"
	res, parsed := runESLintStdin(t, "src/components/Sparkline.tsx", source)
	assertESLintPasses(t, "tokens_class_names_and_gradient_urls", res, parsed)
}
