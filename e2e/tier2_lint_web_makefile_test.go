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
		"Makefile":               readMakefile(t),
		".golangci.yml":          string(golangciConfig),
		"go.mod":                 "module goru\n\ngo 1.26\n",
		"main.go":                "package main\n\nfunc main() {}\n",
		"internal/x/x.go":        "package x\n\nconst X = 1\n",
		"tools/gorulint/main.go": "package main\n\nfunc main() {}\n",
		"e2e/doc.go":             "package e2e\n\nconst X = 1\n",
	})
	staged := stageWebLintCopy(t, filepath.Join(findRepoRoot(t), "web"), nil)
	if err := os.Rename(staged, filepath.Join(dir, "web")); err != nil {
		t.Fatalf("move the staged web tree under the fixture root: %v", err)
	}
	return dir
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
		t.Fatalf("an ESLint-only violation under web/ must fail make lint: the lint recipe has to run the web typecheck, ESLint, and Stylelint scripts (cd web && npm run typecheck && npm run lint && npm run lint:css)")
	}
	if !eslintOutputPairsRuleWithFile(res.Combined, "src/hooks/probe.ts", "no-restricted-globals") {
		t.Fatalf("expected make lint output to report no-restricted-globals under web/src/hooks/probe.ts, got:\n%s", res.Combined)
	}
	if !strings.Contains(res.Combined, "Unexpected use of 'fetch'. Add a function in web/src/api/client.ts") {
		t.Fatalf("expected the make lint finding to carry the fetch fix hint, got:\n%s", res.Combined)
	}
}
