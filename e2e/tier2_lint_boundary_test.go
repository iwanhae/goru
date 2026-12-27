//go:build e2e

package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTier2_GoLint_Exact600LinesPasses601LinesFails(t *testing.T) {
	t.Parallel()
	res600 := runGorulintFixture(t, map[string]string{
		"internal/agent/exact600.go": generateGoLines("agent", 600),
	})
	assertGorulintPasses(t, "go_exact_600", res600)

	res601 := runGorulintFixture(t, map[string]string{
		"internal/agent/over601.go": generateGoLines("agent", 601),
	})
	assertGorulintRejects(t, "go_over_601", res601, "arch/max-file-lines")
}

func TestTier2_GoLint_TestFileOver600LinesAllowedButCommentsForbidden(t *testing.T) {
	t.Parallel()
	clean650 := generateGoLines("agent", 650)
	resPass := runGorulintFixture(t, map[string]string{
		"internal/agent/big_test.go": clean650,
	})
	assertGorulintPasses(t, "go_test_650_lines", resPass)

	withComment := "package agent\n\n// test comment\n" + strings.Repeat("var _ = 0\n", 10)
	resFail := runGorulintFixture(t, map[string]string{
		"internal/agent/big_test.go": withComment,
	})
	assertGorulintRejects(t, "go_test_with_comment", resFail, "style/no-comments")
}

func TestTier2_GoLint_GoDirectiveAllowedSpaceAfterSlashesRejected(t *testing.T) {
	t.Parallel()
	resAllowed := runGorulintFixture(t, map[string]string{
		"internal/agent/dir.go": "//go:build linux\n\npackage agent\n\nconst URL = \"https://example.com/*ok*/\"\n",
	})
	assertGorulintPasses(t, "go_directive_allowed", resAllowed)

	resSpaced := runGorulintFixture(t, map[string]string{
		"internal/agent/dir.go": "// go:build linux\n\npackage agent\n\nconst X = 1\n",
	})
	assertGorulintRejects(t, "go_directive_with_space", resSpaced, "style/no-comments")
}

func TestTier2_GoLint_APIKeyAllowedInStoreAndJSONDashAllowedInServer(t *testing.T) {
	t.Parallel()
	resPass := runGorulintFixture(t, map[string]string{
		"internal/store/cfg.go":  "package store\n\ntype Provider struct {\n\tAPIKey string `json:\"api_key\"`\n}\n",
		"internal/server/dto.go": "package server\n\ntype SafeDTO struct {\n\tAPIKey string `json:\"-\"`\n}\n",
	})
	assertGorulintPasses(t, "apikey_allowed_in_store_and_dash_in_server", resPass)

	resFail := runGorulintFixture(t, map[string]string{
		"internal/server/dto.go": "package server\n\ntype LeakDTO struct {\n\tAPIKey string `json:\"api_key,omitempty\"`\n}\n",
	})
	assertGorulintRejects(t, "apikey_omitempty_in_server", resFail, "security/no-apikey-json-leak")
}

func TestTier2_GoLint_LLMTestAllowsHTTPHandlerProdForbidsIt(t *testing.T) {
	t.Parallel()
	resPass := runGorulintFixture(t, map[string]string{
		"internal/llm/client.go":      "package llm\n\nimport \"net/http\"\n\nvar _ = &http.Client{}\n",
		"internal/llm/client_test.go": "package llm\n\nimport (\n\t\"net/http\"\n\t\"net/http/httptest\"\n\t\"testing\"\n)\n\nfunc TestMock(t *testing.T) {\n\tsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))\n\tsrv.Close()\n}\n",
	})
	assertGorulintPasses(t, "llm_test_http_handler_allowed", resPass)

	resFail := runGorulintFixture(t, map[string]string{
		"internal/llm/handler.go": "package llm\n\nimport \"net/http\"\n\nfunc Handle(w http.ResponseWriter, r *http.Request) {}\n",
	})
	assertGorulintRejects(t, "llm_prod_http_handler_rejected", resFail, "arch/no-http-in-core")
}

func TestTier2_GoLint_GolangciLintCatchesRealStaticBug(t *testing.T) {
	t.Parallel()
	repoRoot := findRepoRoot(t)
	cfgPath := filepath.Join(repoRoot, ".golangci.yml")

	badDir := t.TempDir()
	writeFixtureFiles(t, badDir, map[string]string{
		"go.mod": "module goruprobe\n\ngo 1.26\n",
		"probe/bad.go": `package probe

import (
	"context"
	"errors"
	"net/http"
)

func fail() error {
	return errors.New("boom")
}

func UncheckedErr() {
	fail()
}

func SwallowErr(err error) error {
	if err != nil {
		return nil
	}
	return nil
}

func LeakBody(ctx context.Context, url string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, nil
}
`,
	})

	badRes := runCmd(t, badDir, nil, "", 2*time.Minute, "golangci-lint", "run", "--config", cfgPath, "./...")
	if badRes.ExitCode != 1 {
		t.Fatalf("expected golangci-lint exit 1 on static bugs, got %d\noutput:\n%s", badRes.ExitCode, badRes.Combined)
	}
	for _, linter := range []string{"errcheck", "nilerr", "bodyclose"} {
		if !strings.Contains(badRes.Combined, linter) {
			t.Fatalf("expected golangci-lint output to report %q, got:\n%s", linter, badRes.Combined)
		}
	}

	cleanDir := t.TempDir()
	writeFixtureFiles(t, cleanDir, map[string]string{
		"go.mod": "module goruprobe\n\ngo 1.26\n",
		"probe/clean.go": `package probe

func Add(a, b int) int {
	return a + b
}
`,
	})
	cleanRes := runCmd(t, cleanDir, nil, "", 2*time.Minute, "golangci-lint", "run", "--config", cfgPath, "./...")
	if cleanRes.ExitCode != 0 {
		t.Fatalf("expected clean zero-comment exported func to pass golangci-lint, got exit %d:\n%s", cleanRes.ExitCode, cleanRes.Combined)
	}
}

func TestTier2_WebLint_TSExact400LinesPasses401LinesFails(t *testing.T) {
	t.Parallel()
	res400, parsed400 := runESLintStdin(t, "src/state/exact.ts", generateTSLines(400))
	assertESLintPasses(t, "ts_exact_400", res400, parsed400)

	res401, parsed401 := runESLintStdin(t, "src/state/exact.ts", generateTSLines(401))
	assertESLintHasRules(t, "ts_over_401", res401, parsed401, "goru/max-file-lines")
}

func TestTier2_WebLint_TSTestOver400LinesAllowedButCommentForbidden(t *testing.T) {
	t.Parallel()
	resPass, parsedPass := runESLintStdin(t, "src/state/big.test.ts", generateTSLines(450))
	assertESLintPasses(t, "ts_test_450_lines", resPass, parsedPass)

	resFail, parsedFail := runESLintStdin(t, "src/state/big.test.ts", "// test comment\nexport const x = 1;\n")
	assertESLintHasRules(t, "ts_test_comment", resFail, parsedFail, "goru/no-comments")
}

func buildReactComponentWithNProps(n int) string {
	var iface, params, refs []string
	for i := 1; i <= n; i++ {
		iface = append(iface, fmt.Sprintf("  p%d: string;", i))
		params = append(params, fmt.Sprintf("p%d", i))
		refs = append(refs, fmt.Sprintf("p%d", i))
	}
	return fmt.Sprintf(
		"interface CardProps {\n%s\n}\nexport function Card({ %s }: CardProps) {\n  return <div>{[%s].join(',')}</div>;\n}\n",
		strings.Join(iface, "\n"),
		strings.Join(params, ", "),
		strings.Join(refs, ", "),
	)
}

func buildTypedReactComponentWithNProps(n int) string {
	var iface, refs []string
	for i := 1; i <= n; i++ {
		iface = append(iface, fmt.Sprintf("  p%d: string;", i))
		refs = append(refs, fmt.Sprintf("props.p%d", i))
	}
	return fmt.Sprintf(
		"interface CardProps {\n%s\n}\nexport function Card(props: CardProps) {\n  return <div>{[%s].join(',')}</div>;\n}\n",
		strings.Join(iface, "\n"),
		strings.Join(refs, ", "),
	)
}

func TestTier2_WebLint_LineCapsCountCarriageReturnSeparatedLines(t *testing.T) {
	t.Parallel()
	resTS401, parsedTS401 := runESLintStdin(t, "src/state/exact.ts", strings.ReplaceAll(generateTSLines(401), "\n", "\r"))
	assertESLintHasRules(t, "ts_cr_separated_401", resTS401, parsedTS401, "goru/max-file-lines")

	resTS400, parsedTS400 := runESLintStdin(t, "src/state/exact.ts", strings.ReplaceAll(generateTSLines(400), "\n", "\r"))
	assertESLintPasses(t, "ts_cr_separated_400", resTS400, parsedTS400)

	resCSS401 := runStylelintStdin(t, "src/styles/exact.css", strings.ReplaceAll(generateCSSLines(401), "\n", "\r"))
	assertStylelintHasRules(t, "css_cr_separated_401", resCSS401, "goru/max-lines")

	resCSS400 := runStylelintStdin(t, "src/styles/exact.css", strings.ReplaceAll(generateCSSLines(400), "\n", "\r"))
	assertStylelintPasses(t, "css_cr_separated_400", resCSS400)
}

func TestTier2_WebLint_Component12PropsPasses13PropsFails(t *testing.T) {
	t.Parallel()
	res12, parsed12 := runESLintStdin(t, "src/components/Card.tsx", buildReactComponentWithNProps(12))
	assertESLintPasses(t, "component_12_props", res12, parsed12)

	res13, parsed13 := runESLintStdin(t, "src/components/Card.tsx", buildReactComponentWithNProps(13))
	assertESLintHasRules(t, "component_13_props", res13, parsed13, "goru/max-component-props")

	typed12, parsedTyped12 := runESLintStdin(t, "src/components/Card.tsx", buildTypedReactComponentWithNProps(12))
	assertESLintPasses(t, "typed_component_12_props", typed12, parsedTyped12)

	typed13, parsedTyped13 := runESLintStdin(t, "src/components/Card.tsx", buildTypedReactComponentWithNProps(13))
	assertESLintHasRules(t, "typed_component_13_props", typed13, parsedTyped13, "goru/max-component-props")

	restProps := strings.Replace(buildTypedReactComponentWithNProps(13), "(props: CardProps)", "({ p1, ...rest }: CardProps)", 1)
	restProps = strings.Replace(restProps, "{[", "{[p1, JSON.stringify(rest), ", 1)
	resRest, parsedRest := runESLintStdin(t, "src/components/Card.tsx", restProps)
	assertESLintHasRules(t, "rest_component_13_props", resRest, parsedRest, "goru/max-component-props")

	wrapped := strings.Replace(buildTypedReactComponentWithNProps(13), "export function Card(props: CardProps)", "export const Card = forwardRef<HTMLDivElement, CardProps>((props, ref) =>", 1)
	wrapped = strings.Replace(wrapped, "return <div>", "return <div ref={ref}>", 1) + ");\n"
	resWrapped, parsedWrapped := runESLintStdin(t, "src/components/Card.tsx", wrapped)
	assertESLintHasRules(t, "forward_ref_component_13_props", resWrapped, parsedWrapped, "goru/max-component-props")
}

func TestTier2_WebLint_ESLintRejectsUnregisteredLayersAndStorageOrFetchEvasion(t *testing.T) {
	t.Parallel()

	resLayer, parsedLayer := runESLintStdin(t, "src/lib/probe.ts", "import { useTheme } from '../hooks/useTheme';\nexport const x = useTheme;\n")
	assertESLintHasRules(t, "unregistered_layer", resLayer, parsedLayer, "goru/layer-boundaries")

	resDynamic, parsedDynamic := runESLintStdin(t, "src/components/Probe.tsx", "const name = 'useTheme';\nexport const load = () => import(`../hooks/${name}`);\n")
	assertESLintHasRules(t, "unresolved_dynamic_import", resDynamic, parsedDynamic, "goru/layer-boundaries")

	resHash, parsedHash := runESLintStdin(t, "src/App.tsx", "window.location.hash = '#session=abc';\nhistory.replaceState(null, '', '#session=def');\n")
	assertESLintReports(t, "raw_location_outside_storage", resHash, parsedHash, "no-restricted-properties", "'window.location' is restricted from being used. "+storageFixMessage)
	assertESLintReports(t, "raw_history_outside_storage", resHash, parsedHash, "no-restricted-globals", "Unexpected use of 'history'. "+storageFixMessage)

	resComputed, parsedComputed := runESLintStdin(t, "src/hooks/probe.ts", "export const load = () => globalThis['fetch']('/api/config');\n")
	assertESLintReports(t, "computed_fetch", resComputed, parsedComputed, "no-restricted-properties", "'globalThis.fetch' is restricted from being used. "+fetchFixMessage)

	resDestructured, parsedDestructured := runESLintStdin(t, "src/hooks/probe.ts", "const { fetch: load } = window;\nexport const run = () => load('/api/config');\n")
	assertESLintReports(t, "destructured_fetch", resDestructured, parsedDestructured, "no-restricted-properties", "'window.fetch' is restricted from being used. "+fetchFixMessage)

	resStorageComputed, parsedStorageComputed := runESLintStdin(t, "src/hooks/probe.ts", "export const read = () => window['localStorage'].getItem('goru.theme');\n")
	assertESLintReports(t, "computed_storage", resStorageComputed, parsedStorageComputed, "no-restricted-properties", "'window.localStorage' is restricted from being used. "+storageFixMessage)

	resLocalProperty, parsedLocalProperty := runESLintStdin(t, "src/hooks/probe.ts", "interface Client {\n  fetch: () => Promise<void>;\n}\nexport const run = (client: Client) => client.fetch();\n")
	assertESLintPasses(t, "local_fetch_property_is_not_the_global", resLocalProperty, parsedLocalProperty)

	resLayoutEffect, parsedLayoutEffect := runESLintStdin(t, "src/hooks/probe.ts", "import { useLayoutEffect, useCallback } from 'react';\nexport function useProbe() {\n  const cb = useCallback(() => {}, []);\n  const alias = cb;\n  useLayoutEffect(() => {\n    void alias;\n  }, [cb]);\n  return null;\n}\n")
	assertESLintHasRules(t, "callback_in_layout_effect_deps", resLayoutEffect, parsedLayoutEffect, "goru/no-callback-in-effect-deps")
}

func TestTier2_WebLint_FetchAllowedInAPIStorageAllowedInStorageTS(t *testing.T) {
	t.Parallel()
	resFetchOK, parsedFetchOK := runESLintStdin(t, "src/api/client.ts", "export const load = () => fetch('/api/config');\n")
	assertESLintPasses(t, "fetch_in_api_client", resFetchOK, parsedFetchOK)

	resFetchBad, parsedFetchBad := runESLintStdin(t, "src/state/probe.ts", "export const load = () => globalThis.fetch('/api/config');\n")
	assertESLintReports(t, "fetch_in_state", resFetchBad, parsedFetchBad, "no-restricted-properties", "'globalThis.fetch' is restricted from being used. "+fetchFixMessage)

	resStoreOK, parsedStoreOK := runESLintStdin(t, "src/state/storage.ts", "export const readKey = () => localStorage.getItem('goru.theme');\n")
	assertESLintPasses(t, "storage_in_storage_ts", resStoreOK, parsedStoreOK)

	resStoreBad, parsedStoreBad := runESLintStdin(t, "src/App.tsx", "export function App() {\n  return <div>{window.localStorage.getItem('goru.theme')}</div>;\n}\n")
	assertESLintReports(t, "storage_in_app_tsx", resStoreBad, parsedStoreBad, "no-restricted-properties", "'window.localStorage' is restricted from being used. "+storageFixMessage)
}

func TestTier2_WebLint_CSSExact400LinesPasses401LinesFails(t *testing.T) {
	t.Parallel()
	res400 := runStylelintStdin(t, "src/styles/exact.css", generateCSSLines(400))
	assertStylelintPasses(t, "css_exact_400", res400)

	res401 := runStylelintStdin(t, "src/styles/exact.css", generateCSSLines(401))
	assertStylelintHasRules(t, "css_over_401", res401, "goru/max-lines")
}

func TestTier2_WebLint_RawColorsAllowedInTokensCSSRejectedElsewhere(t *testing.T) {
	t.Parallel()
	paletteCSS := ":root {\n  --probe-bg: #123;\n  --probe-fg: #fff;\n  --probe-overlay: rgb(0 0 0 / 50%);\n  --probe-accent: hsl(210deg 50% 40%);\n}\n"
	resTokens := runStylelintStdin(t, "src/styles/tokens.css", paletteCSS)
	assertStylelintPasses(t, "raw_colors_in_tokens_css", resTokens)

	resChatHex := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: #112233;\n}\n")
	assertStylelintHasRules(t, "raw_hex_in_chat_css", resChatHex, "color-no-hex")

	resChatHSL := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: hsl(210deg 50% 40%);\n}\n")
	assertStylelintHasRules(t, "raw_hsl_in_chat_css", resChatHSL, "goru/no-raw-colors")

	resTokensComment := runStylelintStdin(t, "src/styles/tokens.css", "/* token note */\n:root {\n  --probe-fg: #fff;\n}\n")
	assertStylelintHasRules(t, "comment_in_tokens_css", resTokensComment, "goru/no-comments")
}
