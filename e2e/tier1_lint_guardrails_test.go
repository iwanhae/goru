//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTier1_GoLint_GorulintPassesOnRealRepo(t *testing.T) {
	repoRoot := findRepoRoot(t)
	res := runCmd(t, repoRoot, nil, "", 2*time.Minute, "go", "run", "./tools/gorulint", "./...")
	if res.ExitCode != 0 {
		t.Fatalf("go run ./tools/gorulint ./... failed (exit %d):\n%s", res.ExitCode, res.Combined)
	}
}

func TestTier1_GoLint_GolangciLintAndGoVetPassOnRealRepo(t *testing.T) {
	repoRoot := findRepoRoot(t)
	vetRes := runCmd(t, repoRoot, nil, "", 2*time.Minute, "go", "vet", "./...")
	if vetRes.ExitCode != 0 {
		t.Fatalf("go vet ./... failed (exit %d):\n%s", vetRes.ExitCode, vetRes.Combined)
	}
	verRes := runCmd(t, repoRoot, nil, "", 30*time.Second, "golangci-lint", "version")
	if verRes.ExitCode != 0 || !strings.Contains(verRes.Combined, "version 2.") {
		t.Fatalf("expected golangci-lint v2, exit=%d output=%s", verRes.ExitCode, verRes.Combined)
	}
	lintArgs := makeLintGolangciArgs(t)
	lintRes := runCmd(t, repoRoot, nil, "", 3*time.Minute, "golangci-lint", lintArgs...)
	if lintRes.ExitCode != 0 {
		t.Fatalf("golangci-lint %s (the make lint invocation) failed (exit %d):\n%s", strings.Join(lintArgs[1:], " "), lintRes.ExitCode, lintRes.Combined)
	}
}

func TestTier1_GoLint_GolangciLintGosecRuleFiresUnderInternalTool(t *testing.T) {
	t.Parallel()
	repoRoot := findRepoRoot(t)
	config, err := os.ReadFile(filepath.Join(repoRoot, ".golangci.yml"))
	if err != nil {
		t.Fatalf("read .golangci.yml: %v", err)
	}
	scratch := t.TempDir()
	writeFixtureFiles(t, scratch, map[string]string{
		"go.mod":        "module goru\n\ngo 1.26\n",
		".golangci.yml": string(config),
	})
	for _, pkg := range []string{"tool", "llm"} {
		if err := os.CopyFS(filepath.Join(scratch, "internal", pkg), os.DirFS(filepath.Join(repoRoot, "internal", pkg))); err != nil {
			t.Fatalf("copy internal/%s into the scratch module: %v", pkg, err)
		}
	}
	writeFixtureFiles(t, scratch, map[string]string{
		"internal/tool/zz_gosec_probe.go": "package tool\n\nimport \"os\"\n\nfunc ProbeSpill(name string) {\n\t_ = os.WriteFile(os.Getenv(\"PROBE_DIR\")+\"/\"+name, nil, 0o600)\n}\n",
	})

	res := runCmd(t, scratch, nil, "", 3*time.Minute, "golangci-lint", "run", "./internal/tool/...")
	if res.ExitCode == 0 || !strings.Contains(res.Combined, "internal/tool/zz_gosec_probe.go") || !strings.Contains(res.Combined, "G703") {
		t.Fatalf("expected gosec G703 for the probe under internal/tool with the repository .golangci.yml (a path-based gosec exclusion for internal/tool must not come back), got exit %d:\n%s", res.ExitCode, res.Combined)
	}
}

func TestTier1_GoLint_MakeLintCoversEveryPackageAndRootGoFile(t *testing.T) {
	t.Parallel()
	golangciConfig, err := os.ReadFile(filepath.Join(findRepoRoot(t), ".golangci.yml"))
	if err != nil {
		t.Fatalf("read .golangci.yml: %v", err)
	}
	base := map[string]string{
		"Makefile":               readMakefile(t),
		".golangci.yml":          string(golangciConfig),
		"go.mod":                 "module goru\n\ngo 1.26\n",
		"main.go":                "package main\n\nfunc main() {}\n",
		"internal/x/x.go":        "package x\n\nconst X = 1\n",
		"tools/gorulint/main.go": "package main\n\nfunc main() {}\n",
		"e2e/doc.go":             "package e2e\n\nconst X = 1\n",
	}

	t.Run("unformatted root go file", func(t *testing.T) {
		unformatted := t.TempDir()
		writeFixtureFiles(t, unformatted, base)
		writeFixtureFiles(t, unformatted, map[string]string{"zz_wire.go": "package main\n\nvar _ = wired\n\nfunc  wired() {}\n"})
		res := runCmd(t, unformatted, nil, "", 3*time.Minute, "make", "lint")
		if res.ExitCode == 0 || !strings.Contains(res.Combined, "gofmt required for") || !strings.Contains(res.Combined, "zz_wire.go") {
			t.Fatalf("an unformatted root go file must fail make lint, got exit %d:\n%s", res.ExitCode, res.Combined)
		}
	})

	t.Run("lint violation in a new top-level package", func(t *testing.T) {
		unlinted := t.TempDir()
		writeFixtureFiles(t, unlinted, base)
		writeFixtureFiles(t, unlinted, map[string]string{"cmd/zz/main.go": "package main\n\nvar unused = 1\n\nfunc main() {}\n"})
		res := runCmd(t, unlinted, nil, "", 3*time.Minute, "make", "lint")
		if res.ExitCode == 0 || !strings.Contains(res.Combined, "cmd/zz/main.go") {
			t.Fatalf("a lint violation in a new top-level package must fail make lint, got exit %d:\n%s", res.ExitCode, res.Combined)
		}
	})
}

func TestTier1_GoLint_LayerImportsRejectsDAGViolation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
	}{
		{
			name: "server_imports_store",
			files: map[string]string{
				"internal/store/s.go":  "package store\n\nconst X = 1\n",
				"internal/server/s.go": "package server\n\nimport \"goru/internal/store\"\n\nvar _ = store.X\n",
			},
		},
		{
			name: "server_test_imports_store",
			files: map[string]string{
				"internal/store/s.go":       "package store\n\nconst X = 1\n",
				"internal/server/s_test.go": "package server\n\nimport \"goru/internal/store\"\n\nvar _ = store.X\n",
			},
		},
		{
			name: "agent_imports_store",
			files: map[string]string{
				"internal/store/s.go": "package store\n\nconst X = 1\n",
				"internal/agent/a.go": "package agent\n\nimport \"goru/internal/store\"\n\nvar _ = store.X\n",
			},
		},
		{
			name: "llm_imports_tool",
			files: map[string]string{
				"internal/tool/t.go": "package tool\n\nconst X = 1\n",
				"internal/llm/l.go":  "package llm\n\nimport \"goru/internal/tool\"\n\nvar _ = tool.X\n",
			},
		},
	}

	for _, tc := range cases {
		res := runGorulintFixture(t, tc.files)
		assertGorulintRejects(t, tc.name, res, "arch/layer-imports")
	}
}

func TestTier1_GoLint_NoCommentsRejectsCommentsAndSuppressions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
	}{
		{name: "line_comment", src: "package agent\n\n// line note\nconst X = 1\n"},
		{name: "block_comment", src: "package agent\n\n/* block note */\nconst X = 1\n"},
		{name: "nolint_directive", src: "package agent\n\n//nolint:errcheck\nconst X = 1\n"},
		{name: "gorulint_ignore", src: "package agent\n\n//gorulint:ignore\nconst X = 1\n"},
	}

	for _, tc := range cases {
		res := runGorulintFixture(t, map[string]string{"internal/agent/a.go": tc.src})
		assertGorulintRejects(t, tc.name, res, "style/no-comments")
	}
}

func TestTier1_GoLint_NoAPIKeyJSONLeakRejectsServerAndRuntime(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
	}{
		{
			name: "server_struct_tag",
			files: map[string]string{
				"internal/server/dto.go": "package server\n\ntype Resp struct {\n\tKey string `json:\"api_key\"`\n}\n",
			},
		},
		{
			name: "runtime_map_literal",
			files: map[string]string{
				"internal/runtime/dto.go": "package runtime\n\nvar M = map[string]any{\"api_key\": \"x\"}\n",
			},
		},
		{
			name: "server_untagged_field",
			files: map[string]string{
				"internal/server/dto.go": "package server\n\ntype Resp struct {\n\tAPIKey string\n}\n",
			},
		},
		{
			name: "server_renamed_tag",
			files: map[string]string{
				"internal/server/dto.go": "package server\n\ntype Resp struct {\n\tKey string `json:\"api-key\"`\n}\n",
			},
		},
		{
			name: "runtime_embedded_store_config",
			files: map[string]string{
				"internal/runtime/dto.go": "package runtime\n\nimport \"goru/internal/store\"\n\ntype Snapshot struct {\n\tstore.ProviderConfig\n}\n",
			},
		},
		{
			name: "runtime_aliased_store_config",
			files: map[string]string{
				"internal/runtime/dto.go": "package runtime\n\nimport st \"goru/internal/store\"\n\ntype Snapshot struct {\n\tCfg *st.Config\n}\n",
			},
		},
		{
			name: "runtime_dot_imported_store_config",
			files: map[string]string{
				"internal/runtime/dto.go": "package runtime\n\nimport . \"goru/internal/store\"\n\ntype Snapshot struct {\n\tProviderConfig\n}\n",
			},
		},
		{
			name: "runtime_dot_imported_pointer_store_config",
			files: map[string]string{
				"internal/runtime/dto.go": "package runtime\n\nimport . \"goru/internal/store\"\n\ntype Snapshot struct {\n\tCfg *Config\n}\n",
			},
		},
		{
			name: "runtime_alias_of_secret_type_declared_in_another_file",
			files: map[string]string{
				"internal/runtime/a.go": "package runtime\n\nimport \"goru/internal/store\"\n\ntype providerView struct{ Conf store.ProviderConfig }\n",
				"internal/runtime/b.go": "package runtime\n\ntype wrapper struct{ P providerView }\n",
			},
		},
		{
			name: "runtime_generic_type_instantiated_with_secret_type",
			files: map[string]string{
				"internal/runtime/b.go": "package runtime\n\nimport \"goru/internal/store\"\n\ntype box[T any] struct{ Inner T }\n\ntype holder struct{ B box[store.ProviderConfig] }\n",
			},
		},
		{
			name: "server_provider_prefixed_api_key_name_and_tag",
			files: map[string]string{
				"internal/server/dto.go": "package server\n\ntype Resp struct {\n\tProviderAPIKey string `json:\"provider_api_key\"`\n}\n",
			},
		},
		{
			name: "server_unterminated_json_tag",
			files: map[string]string{
				"internal/server/dto.go": "package server\n\ntype Resp struct {\n\tKey string `json:\"api_key`\n}\n",
			},
		},
	}

	for _, tc := range cases {
		res := runGorulintFixture(t, tc.files)
		assertGorulintRejects(t, tc.name, res, "security/no-apikey-json-leak")
	}
}

func TestTier1_GoLint_CoreRulesRejectHttpInitFatalAndExternalDeps(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		rule  string
		files map[string]string
	}{
		{
			name: "http_in_core",
			rule: "arch/no-http-in-core",
			files: map[string]string{
				"internal/agent/a.go": "package agent\n\nimport \"net/http\"\n\nvar _ = http.MethodGet\n",
			},
		},
		{
			name: "init_func",
			rule: "arch/no-init-func",
			files: map[string]string{
				"internal/agent/a.go": "package agent\n\nfunc init() {}\n",
			},
		},
		{
			name: "fatal_outside_main",
			rule: "arch/no-fatal-outside-main",
			files: map[string]string{
				"internal/runtime/r.go": "package runtime\n\nimport \"os\"\n\nfunc Stop() { os.Exit(1) }\n",
			},
		},
		{
			name: "fatal_on_logger_instance_outside_main",
			rule: "arch/no-fatal-outside-main",
			files: map[string]string{
				"internal/runtime/r.go": "package runtime\n\nimport (\n\t\"log\"\n\t\"os\"\n)\n\nfunc Stop() { log.New(os.Stderr, \"\", 0).Fatalf(\"stopping: %v\", os.ErrNotExist) }\n",
			},
		},
		{
			name: "llm_imports_httputil_subpackage",
			rule: "arch/no-http-in-core",
			files: map[string]string{
				"internal/llm/proxy.go": "package llm\n\nimport \"net/http/httputil\"\n\nvar _ *httputil.ReverseProxy\n",
			},
		},
		{
			name: "external_deps",
			rule: "arch/zero-external-deps",
			files: map[string]string{
				"go.mod":              "module goru\n\ngo 1.26\n\nrequire example.com/dep v1.0.0\n",
				"internal/agent/a.go": "package agent\n\nconst X = 1\n",
			},
		},
		{
			name: "unregistered_layer",
			rule: "arch/layer-imports",
			files: map[string]string{
				"internal/config/loader.go": "package config\n\nimport _ \"goru/internal/server\"\n",
			},
		},
		{
			name: "llm_http_server",
			rule: "arch/no-http-in-core",
			files: map[string]string{
				"internal/llm/s.go": "package llm\n\nimport \"net/http\"\n\nvar _ = &http.Server{}\n",
			},
		},
		{
			name: "core_httputil",
			rule: "arch/no-http-in-core",
			files: map[string]string{
				"internal/tool/misc.go": "package tool\n\nimport _ \"net/http/httputil\"\n",
			},
		},
		{
			name: "prose_go_directive",
			rule: "style/no-comments",
			files: map[string]string{
				"internal/agent/a.go": "package agent\n\n//go:note this is prose\nconst X = 1\n",
			},
		},
	}

	for _, tc := range cases {
		res := runGorulintFixture(t, tc.files)
		assertGorulintRejects(t, tc.name, res, tc.rule)
	}
}

func TestTier1_WebLint_TypecheckLintAndStylelintPassOnRealRepo(t *testing.T) {
	webDir := filepath.Join(findRepoRoot(t), "web")
	for _, script := range []string{"typecheck", "lint", "lint:css"} {
		res := runCmd(t, webDir, nil, "", 2*time.Minute, "npm", "run", script)
		if res.ExitCode != 0 {
			t.Fatalf("npm run %s failed (exit %d):\n%s", script, res.ExitCode, res.Combined)
		}
	}
}

func TestTier1_WebLint_NodeNativeTimelineUnitTestsPass(t *testing.T) {
	webDir := filepath.Join(findRepoRoot(t), "web")
	res := runCmd(t, webDir, nil, "", 2*time.Minute, "npm", "test")
	if res.ExitCode != 0 {
		t.Fatalf("npm test in web/ failed (exit %d):\n%s", res.ExitCode, res.Combined)
	}
	if !strings.Contains(res.Combined, "# fail 0") {
		t.Fatalf("expected Node native test runner '# fail 0', got:\n%s", res.Combined)
	}
}

func TestTier1_WebLint_ESLintRejectsLayerFetchStorageAndProps(t *testing.T) {
	t.Parallel()
	resLayer, parsedLayer := runESLintStdin(t, "src/state/probe.ts", "import { useState } from 'react';\nexport const h = useState;\n")
	assertESLintHasRules(t, "layer_state_react", resLayer, parsedLayer, "goru/layer-boundaries")

	resCompAPI, parsedCompAPI := runESLintStdin(t, "src/components/Probe.tsx", "import { fetchConfig } from '../api/client';\nexport function Probe() {\n  void fetchConfig;\n  return <div />;\n}\n")
	assertESLintHasRules(t, "layer_comp_api", resCompAPI, parsedCompAPI, "goru/layer-boundaries")

	resFetch, parsedFetch := runESLintStdin(t, "src/hooks/probe.ts", "export const load = () => fetch('/api/config');\n")
	assertESLintReports(t, "no_direct_fetch", resFetch, parsedFetch, "no-restricted-globals", "Unexpected use of 'fetch'. "+fetchFixMessage)

	resStorage, parsedStorage := runESLintStdin(t, "src/hooks/probe.ts", "export const readTheme = () => localStorage.getItem('goru.theme');\n")
	assertESLintReports(t, "no_raw_storage", resStorage, parsedStorage, "no-restricted-globals", "Unexpected use of 'localStorage'. "+storageFixMessage)

	var iface, params, refs []string
	for i := 1; i <= 13; i++ {
		iface = append(iface, fmt.Sprintf("  p%d: string;", i))
		params = append(params, fmt.Sprintf("p%d", i))
		refs = append(refs, fmt.Sprintf("p%d", i))
	}
	propsSrc := fmt.Sprintf(
		"interface ProbeProps {\n%s\n}\nexport function Probe({ %s }: ProbeProps) {\n  return <div>{[%s].join(',')}</div>;\n}\n",
		strings.Join(iface, "\n"),
		strings.Join(params, ", "),
		strings.Join(refs, ", "),
	)
	resProps, parsedProps := runESLintStdin(t, "src/components/Probe.tsx", propsSrc)
	assertESLintHasRules(t, "max_component_props", resProps, parsedProps, "goru/max-component-props")
}

func TestTier1_WebLint_ESLintRejectsCommentsAndDisableDirectives(t *testing.T) {
	t.Parallel()
	resLine, parsedLine := runESLintStdin(t, "src/state/probe.ts", "// line comment\nexport const x = 1;\n")
	assertESLintHasRules(t, "line_comment", resLine, parsedLine, "goru/no-comments")

	resDisable, parsedDisable := runESLintStdin(t, "src/state/probe.ts", "/* eslint-disable */\nexport const x = 1;\n")
	assertESLintHasRules(t, "block_disable", resDisable, parsedDisable, "goru/no-comments")

	resBypass, parsedBypass := runESLintStdin(
		t,
		"src/hooks/probe.ts",
		"// eslint-disable-next-line no-restricted-globals\nexport const load = () => fetch('/api/config');\n",
	)
	assertESLintHasRules(t, "disable_bypass_blocked", resBypass, parsedBypass, "goru/no-comments", "no-restricted-globals")
}

func TestTier1_WebLint_StylelintRejectsCommentsDisablesAndRawColors(t *testing.T) {
	t.Parallel()
	resComment := runStylelintStdin(t, "src/styles/chat.css", "/* header */\n.probe-box {\n  color: var(--fg);\n}\n")
	assertStylelintHasRules(t, "css_comment", resComment, "goru/no-comments")

	resBypass := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  /* stylelint-disable-next-line color-no-hex */\n  color: #112233;\n}\n")
	assertStylelintHasRules(t, "css_disable_bypass", resBypass, "goru/no-comments", "color-no-hex")

	resHex := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: #fff;\n}\n")
	assertStylelintHasRules(t, "css_hex", resHex, "color-no-hex")

	resRGB := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: rgb(10 20 30);\n}\n")
	assertStylelintHasRules(t, "css_rgb", resRGB, "goru/no-raw-colors")

	resNamed := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: white;\n}\n")
	assertStylelintHasRules(t, "css_named", resNamed, "color-named")

	resNonColors := runStylelintStdin(t, "src/styles/chat.css", `.probe-box {
  color: var(--fg);
  mask: url("#fade");
  content: '#abc';
}
`)
	assertStylelintPasses(t, "css_non_colors", resNonColors)

	resRelative := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: rgb(from var(--fg) r g b);\n}\n")
	assertStylelintHasRules(t, "css_relative_color", resRelative, "goru/no-raw-colors")
}
