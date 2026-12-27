//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeMakeWebLintFixture(t *testing.T) string {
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
	staged := stageWebLintCopy(t, filepath.Join(findRepoRoot(t), "web"), nil)
	if err := os.Rename(staged, filepath.Join(dir, "web")); err != nil {
		t.Fatalf("move the staged web tree under the fixture root: %v", err)
	}
	markWebDistBuilt(t, dir)
	return dir
}

func TestTier2_MakeBuildInstallsBuildsSkipsAndCleans(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"Makefile": readMakefile(t),
		"go.mod":   "module goru\n\ngo 1.26\n",
		"main.go":  "package main\n\nfunc main() {}\n",
		"web/package.json": `{
  "name": "build-fixture",
  "private": true,
  "scripts": {
    "build": "npm run typecheck && vite build"
  }
}
`,
		"web/package-lock.json": `{"name":"build-fixture","lockfileVersion":3,"requires":true,"packages":{}}`,
	})

	fakeBin := t.TempDir()
	npmLog := filepath.Join(t.TempDir(), "npm.log")
	npmScript := `#!/bin/sh
echo "$*" >> "$NPM_LOG"
if [ "$1" = "install" ]; then
  mkdir -p node_modules
  exit 0
fi
if [ "$1" = "run" ] && [ "$2" = "build" ]; then
  mkdir -p ../internal/server/web/dist
  echo '<!doctype html>' > ../internal/server/web/dist/index.html
fi
`
	npmPath := filepath.Join(fakeBin, "npm")
	if err := os.WriteFile(npmPath, []byte(npmScript), 0o755); err != nil {
		t.Fatalf("write fake npm: %v", err)
	}
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		switch {
		case strings.HasPrefix(kv, "PATH="):
			env = append(env, "PATH="+fakeBin+string(os.PathListSeparator)+strings.TrimPrefix(kv, "PATH="))
		case strings.HasPrefix(kv, "NPM_LOG="):
		default:
			env = append(env, kv)
		}
	}
	env = append(env, "NPM_LOG="+npmLog)

	readLog := func() string {
		t.Helper()
		raw, err := os.ReadFile(npmLog)
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("read npm log: %v", err)
		}
		return string(raw)
	}

	first := runCmd(t, dir, env, "", time.Minute, "make", "build")
	if first.ExitCode != 0 {
		t.Fatalf("make build must install web deps, build the bundle, and compile the binary, got exit %d:\n%s", first.ExitCode, first.Combined)
	}
	if got := readLog(); got != "install\nrun build\n" {
		t.Fatalf("first make build must run npm install and npm run build once each, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "goru")); err != nil {
		t.Fatalf("make build must produce ./goru: %v", err)
	}

	second := runCmd(t, dir, env, "", time.Minute, "make", "build")
	if second.ExitCode != 0 {
		t.Fatalf("repeated make build must pass, got exit %d:\n%s", second.ExitCode, second.Combined)
	}
	if got := readLog(); got != "install\nrun build\n" {
		t.Fatalf("repeated make build must skip npm install and npm run build, got %q", got)
	}

	for _, rel := range []string{"gorulint", "web/tsconfig.tsbuildinfo", "web/tsconfig.node.tsbuildinfo"} {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte("stale\n"), 0o600); err != nil {
			t.Fatalf("create stale artifact %s before make clean: %v", rel, err)
		}
	}

	clean := runCmd(t, dir, env, "", time.Minute, "make", "clean")
	if clean.ExitCode != 0 {
		t.Fatalf("make clean must pass, got exit %d:\n%s", clean.ExitCode, clean.Combined)
	}
	for _, rel := range []string{"goru", "gorulint", "internal/server/web/dist", "web/node_modules", "web/tsconfig.tsbuildinfo", "web/tsconfig.node.tsbuildinfo"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
			t.Fatalf("make clean must remove %s, stat error: %v", rel, err)
		}
	}
}

func TestTier2_MakeLintCoversWebLintViolations(t *testing.T) {
	t.Parallel()

	clean := runCmd(t, writeMakeWebLintFixture(t), nil, "", 5*time.Minute, "make", "lint")
	if clean.ExitCode != 0 {
		t.Fatalf("expected make lint to pass on a fixture whose Go tree and staged web tree are clean, got exit %d:\n%s", clean.ExitCode, clean.Combined)
	}

	broken := writeMakeWebLintFixture(t)
	writeFixtureFiles(t, broken, map[string]string{
		"web/src/hooks/probe.ts": "export const load = () => fetch('/api/config');\n",
	})
	res := runCmd(t, broken, nil, "", 5*time.Minute, "make", "lint")
	if res.ExitCode == 0 {
		t.Fatalf("an ESLint-only violation under web/ must fail make lint: the _lint-web-* targets have to run the web typecheck, ESLint, and Stylelint scripts")
	}
	if !eslintOutputPairsRuleWithFile(res.Combined, "src/hooks/probe.ts", "no-restricted-globals") {
		t.Fatalf("expected make lint output to report no-restricted-globals under web/src/hooks/probe.ts, got:\n%s", res.Combined)
	}
}
