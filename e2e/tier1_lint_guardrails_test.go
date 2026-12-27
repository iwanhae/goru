//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

func writeMakeLintFixture(t *testing.T) string {
	t.Helper()
	golangciConfig, err := os.ReadFile(filepath.Join(findRepoRoot(t), ".golangci.yml"))
	if err != nil {
		t.Fatalf("read .golangci.yml: %v", err)
	}
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"Makefile":               readMakefile(t),
		".golangci.yml":          string(golangciConfig),
		"go.mod":                 "module goru\n\ngo 1.26\n",
		"main.go":                "package main\n\nfunc main() {}\n",
		"internal/x/x.go":        "package x\n\nconst X = 1\n",
		"tools/gorulint/main.go": "package main\n\nfunc main() {}\n",
		"e2e/doc.go":             "package e2e\n\nconst X = 1\n",
	})
	return dir
}

func TestTier1_GoLint_MakeLintCoversEveryPackageAndRootGoFile(t *testing.T) {
	t.Parallel()

	t.Run("unformatted root go file", func(t *testing.T) {
		unformatted := writeMakeLintFixture(t)
		writeFixtureFiles(t, unformatted, map[string]string{"zz_wire.go": "package main\n\nvar _ = wired\n\nfunc  wired() {}\n"})
		res := runCmd(t, unformatted, nil, "", 3*time.Minute, "make", "lint")
		if res.ExitCode == 0 || !strings.Contains(res.Combined, "gofmt required for") || !strings.Contains(res.Combined, "zz_wire.go") {
			t.Fatalf("an unformatted root go file must fail make lint, got exit %d:\n%s", res.ExitCode, res.Combined)
		}
	})

	t.Run("lint violation in a new top-level package", func(t *testing.T) {
		unlinted := writeMakeLintFixture(t)
		writeFixtureFiles(t, unlinted, map[string]string{"cmd/zz/main.go": "package main\n\nvar unused = 1\n\nfunc main() {}\n"})
		res := runCmd(t, unlinted, nil, "", 3*time.Minute, "make", "lint")
		if res.ExitCode == 0 || !strings.Contains(res.Combined, "cmd/zz/main.go") {
			t.Fatalf("a lint violation in a new top-level package must fail make lint, got exit %d:\n%s", res.ExitCode, res.Combined)
		}
	})
}

func TestTier1_GoLint_MakeLintRefusesToRunFromASubdirectory(t *testing.T) {
	t.Parallel()
	const refusal = "make lint must run from the repository root: it was started from %s, so ./... would check only that subtree; run 'make -C %s lint' or cd to %s and rerun 'make lint'"

	t.Run("started in a subdirectory", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(writeMakeLintFixture(t))
		if err != nil {
			t.Fatalf("resolve the fixture root: %v", err)
		}
		sub := filepath.Join(root, "internal")
		res := runCmd(t, sub, nil, "", 3*time.Minute, "make", "-f", "../Makefile", "lint")
		lines := strings.Split(strings.TrimSpace(res.Combined), "\n")
		if res.ExitCode == 0 || len(lines) != 2 || lines[0] != fmt.Sprintf(refusal, sub, root, root) {
			t.Fatalf("make lint started in a subdirectory must stop before any check and print the fix, got exit %d:\n%s", res.ExitCode, res.Combined)
		}
	})

	t.Run("started elsewhere with -C", func(t *testing.T) {
		root := writeMakeLintFixture(t)
		writeFixtureFiles(t, root, map[string]string{"zz_wire.go": "package main\n\nvar _ = wired\n\nfunc  wired() {}\n"})
		res := runCmd(t, t.TempDir(), nil, "", 3*time.Minute, "make", "-C", root, "lint")
		if res.ExitCode == 0 || !strings.Contains(res.Combined, "gofmt required for") || !strings.Contains(res.Combined, "zz_wire.go") || strings.Contains(res.Combined, "must run from the repository root") {
			t.Fatalf("make -C <root> lint must pass the root check and reach the gofmt step, got exit %d:\n%s", res.ExitCode, res.Combined)
		}
	})
}

func TestTier1_GoLint_GolangciLintSkipsWebNodeModules(t *testing.T) {
	t.Parallel()
	repoRoot := findRepoRoot(t)
	config, err := os.ReadFile(filepath.Join(repoRoot, ".golangci.yml"))
	if err != nil {
		t.Fatalf("read .golangci.yml: %v", err)
	}
	spill := "package %s\n\nimport \"os\"\n\nfunc Spill(name string) {\n\tf, _ := os.Create(name)\n\tf.Close()\n}\n"
	scratch := t.TempDir()
	writeFixtureFiles(t, scratch, map[string]string{
		"go.mod":          "module goru\n\ngo 1.26\n",
		".golangci.yml":   string(config),
		"internal/x/x.go": fmt.Sprintf(spill, "x"),
		"web/node_modules/flatted/golang/pkg/flatted/flatted.go": fmt.Sprintf(spill, "flatted"),
	})
	raw := goListRawImportPaths(t, scratch, "./...")
	const flattedPackage = "goru/web/node_modules/flatted/golang/pkg/flatted"
	if !slices.Contains(raw, flattedPackage) {
		t.Fatalf("the fixture must make raw go list ./... include the dependency package %s, got %v", flattedPackage, raw)
	}
	if got := goListImportPaths(t, scratch, "./..."); !slices.Equal(got, []string{"goru/internal/x"}) {
		t.Fatalf("the Makefile package comparison must ignore web/node_modules while keeping the module's own packages, got %v", got)
	}
	res := runCmd(t, scratch, nil, "", 3*time.Minute, "golangci-lint", "run", "--build-tags=e2e", "./...")
	if res.ExitCode == 0 || !strings.Contains(res.Combined, "internal/x/x.go") || strings.Contains(res.Combined, "node_modules") {
		t.Fatalf("golangci-lint must report the tracked package's finding and nothing from web/node_modules (excluded by .golangci.yml), got exit %d:\n%s", res.ExitCode, res.Combined)
	}
}

func TestTier1_GoLint_GorulintCLICleanViolationAndUsageExitCodes(t *testing.T) {
	t.Parallel()
	bin := ensureGorulintBinary(t)
	clean := t.TempDir()
	writeFixtureFiles(t, clean, map[string]string{
		"go.mod":          "module goru\n\ngo 1.26\n",
		"ARCHITECTURE.md": defaultArchitectureDoc,
		"main.go":         "package main\n\nfunc main() {}\n",
	})
	if res := runCmd(t, clean, nil, "", 30*time.Second, bin, "./..."); res.ExitCode != 0 || res.Combined != "" {
		t.Fatalf("a clean fixture must exit 0 silently, got exit %d:\n%s", res.ExitCode, res.Combined)
	}

	dirty := t.TempDir()
	writeFixtureFiles(t, dirty, map[string]string{
		"go.mod":          "module goru\n\ngo 1.26\n",
		"ARCHITECTURE.md": defaultArchitectureDoc,
		"main.go":         "package main\n\n// prose\nfunc init() {}\n\nfunc main() {}\n",
	})
	res := runCmd(t, dirty, nil, "", 30*time.Second, bin, "./...", "go.mod")
	if res.ExitCode != 1 || res.Stderr != "" {
		t.Fatalf("violations must exit 1 on stdout only, got exit %d:\n%s%s", res.ExitCode, res.Stdout, res.Stderr)
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "main.go:3:1: [style/no-comments] comments are forbidden in Go source files (only //go:build, //go:debug, //go:embed, //go:generate directives are allowed). Remove this comment and express intent via clear naming and structure") || !strings.HasPrefix(lines[1], "main.go:4:1: [arch/no-init-func] package-level func init() is forbidden. Perform explicit initialization") {
		t.Fatalf("unexpected diagnostics:\n%s", res.Stdout)
	}
	usage := runCmd(t, dirty, nil, "", 30*time.Second, bin, "-unknown-flag")
	if usage.ExitCode != 2 || usage.Stdout != "" || !strings.Contains(usage.Stderr, "flag provided but not defined") {
		t.Fatalf("an unknown flag must exit 2 with the usage on stderr, got exit %d:\n%s%s", usage.ExitCode, usage.Stdout, usage.Stderr)
	}
}

func TestTier1_GoLint_GorulintCLIFailsClosedOnUnparsableFileAndMissingDoc(t *testing.T) {
	t.Parallel()
	bin := ensureGorulintBinary(t)
	brokenDir := t.TempDir()
	writeFixtureFiles(t, brokenDir, map[string]string{
		"go.mod":          "module goru\n\ngo 1.26\n",
		"ARCHITECTURE.md": defaultArchitectureDoc,
		"broken.go":       "package broken\n\nfunc (\n",
	})
	broken := runCmd(t, brokenDir, nil, "", 30*time.Second, bin, "broken.go")
	if broken.ExitCode != 2 || broken.Stdout != "" || !strings.Contains(broken.Stderr, "gorulint: parse broken.go:") {
		t.Fatalf("a single unparsable file target must exit 2 with the parse error instead of being skipped, got exit %d:\n%s%s", broken.ExitCode, broken.Stdout, broken.Stderr)
	}

	missingDocDir := t.TempDir()
	writeFixtureFiles(t, missingDocDir, map[string]string{
		"go.mod":              "module goru\n\ngo 1.26\n",
		"internal/agent/a.go": "package agent\n\nconst X = 1\n",
	})
	missing := runCmd(t, missingDocDir, nil, "", 30*time.Second, bin, "./...", "go.mod", "internal")
	if missing.ExitCode != 1 || missing.Stderr != "" || strings.Count(missing.Stdout, "[docs/architecture-max-lines]") != 1 || !strings.Contains(missing.Stdout, "ARCHITECTURE.md:1:1: [docs/architecture-max-lines] ARCHITECTURE.md is missing. Add it next to go.mod and describe the layers, data flow, and conventions in under 100 lines") {
		t.Fatalf("a missing ARCHITECTURE.md must fail closed exactly once per module, got exit %d:\n%s%s", missing.ExitCode, missing.Stdout, missing.Stderr)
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
