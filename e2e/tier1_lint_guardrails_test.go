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
	for _, pkg := range []string{"tool", "llm", "runner", "textutil", "record"} {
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
		"Makefile":                    readMakefile(t),
		".golangci.yml":               string(golangciConfig),
		"go.mod":                      "module goru\n\ngo 1.26\n",
		"ARCHITECTURE.md":             "# Architecture\n\nLayers: server -> runtime.\n",
		"main.go":                     "package main\n\nfunc main() {}\n",
		"internal/runtime/runtime.go": "package runtime\n\nconst X = 1\n",
		"e2e/doc.go":                  "package e2e\n\nconst X = 1\n",
	})
	copyGorulintSources(t, dir)
	writeFakeWebFixture(t, dir)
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

	t.Run("comment in a registered layer package", func(t *testing.T) {
		commented := writeMakeLintFixture(t)
		writeFixtureFiles(t, commented, map[string]string{"internal/runtime/zz_probe.go": "package runtime\n\n// stale comment\nconst Y = 1\n"})
		res := runCmd(t, commented, nil, "", 3*time.Minute, "make", "lint")
		if res.ExitCode == 0 || !strings.Contains(res.Combined, "internal/runtime/zz_probe.go") || !strings.Contains(res.Combined, "style/no-comments") {
			t.Fatalf("a comment in internal/runtime must fail make lint through gorulint, got exit %d:\n%s", res.ExitCode, res.Combined)
		}
	})
}

func TestTier1_GoLint_MakeTestIgnoresWebNodeModules(t *testing.T) {
	t.Parallel()
	dir := writeMakeLintFixture(t)
	writeFixtureFiles(t, dir, map[string]string{
		"web/node_modules/flatted/golang/pkg/flatted/flatted.go":      "package flatted\n\nconst X = 1\n",
		"web/node_modules/flatted/golang/pkg/flatted/flatted_test.go": "package flatted\n\nimport \"testing\"\n\nfunc TestFail(t *testing.T) {\n\tt.Fatal(\"web/node_modules tests must not run under make test\")\n}\n",
	})
	raw := goListRawImportPaths(t, dir, "./...")
	const flattedPackage = "goru/web/node_modules/flatted/golang/pkg/flatted"
	if !slices.Contains(raw, flattedPackage) {
		t.Fatalf("the fixture must make raw go list ./... include the dependency package %s, got %v", flattedPackage, raw)
	}
	res := runCmd(t, dir, nil, "", 3*time.Minute, "make", "test")
	if res.ExitCode != 0 {
		t.Fatalf("make test must ignore Go packages under web/node_modules, got exit %d:\n%s", res.ExitCode, res.Combined)
	}
}

func TestTier1_GoLint_MakeLintRefusesToRunFromASubdirectory(t *testing.T) {
	t.Parallel()
	const refusal = "make lint must run from the repository root: it was started from %s, so relative paths and ./... patterns would resolve below it; run 'make -C %s lint' or cd to %s and rerun 'make lint'"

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
	res := runCmd(t, scratch, nil, "", 3*time.Minute, "golangci-lint", "run", "--build-tags=e2e", "./...")
	if res.ExitCode == 0 || !strings.Contains(res.Combined, "internal/x/x.go") || strings.Contains(res.Combined, "node_modules") {
		t.Fatalf("golangci-lint must report the tracked package's finding and nothing from web/node_modules (excluded by .golangci.yml), got exit %d:\n%s", res.ExitCode, res.Combined)
	}
}
