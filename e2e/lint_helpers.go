//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type CmdResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Combined string
}

func runCmd(t *testing.T, dir string, env []string, stdin string, timeout time.Duration, name string, args ...string) CmdResult {
	t.Helper()
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("failed to invoke %s %v in %s: %v", name, args, dir, err)
		}
	}

	return CmdResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Combined: stdout.String() + stderr.String(),
	}
}

func writeFixtureFiles(t *testing.T, baseDir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(baseDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatalf("mkdir fixture dir for %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write fixture file %s: %v", rel, err)
		}
	}
}

func setFixtureFileMtime(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("set fixture mtime for %s: %v", path, err)
	}
}

func writeFakeWebFixture(t *testing.T, dir string) {
	t.Helper()
	writeFixtureFiles(t, dir, map[string]string{
		"apps/coding/web/package.json": `{
  "name": "lint-fixture",
  "private": true,
  "scripts": {
    "build": "node -e \"process.exit(0)\"",
    "test": "node -e \"process.exit(0)\"",
    "typecheck": "node -e \"process.exit(0)\"",
    "lint": "node -e \"process.exit(0)\"",
    "lint:css": "node -e \"process.exit(0)\""
  }
}
`,
		"apps/coding/web/package-lock.json":               `{"name":"lint-fixture","lockfileVersion":3,"requires":true,"packages":{}}`,
		"apps/coding/web/node_modules/.package-lock.json": "{}\n",
	})
	now := time.Now()
	setFixtureFileMtime(t, filepath.Join(dir, "apps/coding/web/package.json"), now.Add(-2*time.Hour))
	setFixtureFileMtime(t, filepath.Join(dir, "apps/coding/web/package-lock.json"), now.Add(-2*time.Hour))
	setFixtureFileMtime(t, filepath.Join(dir, "apps/coding/web/node_modules/.package-lock.json"), now.Add(-time.Hour))
	markWebDistBuilt(t, dir)
}

func markWebDistBuilt(t *testing.T, dir string) {
	t.Helper()
	writeFixtureFiles(t, dir, map[string]string{
		"apps/coding/server/web/dist/index.html": "<!doctype html>\n",
	})
	future := time.Now().Add(time.Hour)
	setFixtureFileMtime(t, filepath.Join(dir, "apps/coding/server/web/dist/index.html"), future)
}

func readMakefile(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(findRepoRoot(t), "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	return string(raw)
}

func goListRawImportPaths(t *testing.T, dir string, patterns ...string) []string {
	t.Helper()
	res := runCmd(t, dir, nil, "", 2*time.Minute, "go", append([]string{"list", "-tags=e2e"}, patterns...)...)
	if res.ExitCode != 0 {
		t.Fatalf("go list -tags=e2e %v failed in %s (exit %d):\n%s", patterns, dir, res.ExitCode, res.Combined)
	}
	return strings.Fields(res.Stdout)
}

func copyGorulintSources(t *testing.T, dir string) {
	t.Helper()
	srcDir := filepath.Join(findRepoRoot(t), "tools", "gorulint")
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatalf("read the gorulint source directory %s: %v", srcDir, err)
	}
	files := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			t.Fatalf("read gorulint source %s: %v", name, err)
		}
		files[filepath.Join("tools", "gorulint", name)] = string(raw)
	}
	if len(files) == 0 {
		t.Fatalf("no non-test gorulint Go files found in %s", srcDir)
	}
	writeFixtureFiles(t, dir, files)
}

func generateTSLines(totalLines int) string {
	var b strings.Builder
	for i := 1; i <= totalLines; i++ {
		fmt.Fprintf(&b, "export const v%d = %d;\n", i, i)
	}
	return b.String()
}

func writeMakeBaseFixture(t *testing.T) string {
	t.Helper()
	golangciConfig, err := os.ReadFile(filepath.Join(findRepoRoot(t), ".golangci.yml"))
	if err != nil {
		t.Fatalf("read .golangci.yml: %v", err)
	}
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"Makefile":                readMakefile(t),
		".golangci.yml":           string(golangciConfig),
		"go.mod":                  "module goru\n\ngo 1.26\n",
		"ARCHITECTURE.md":         "# Architecture\n\nLayers: server -> runtime.\n",
		"main.go":                 "package main\n\nfunc main() {}\n",
		"core/session/session.go": "package session\n\nconst X = 1\n",
		"e2e/doc.go":              "package e2e\n\nconst X = 1\n",
	})
	copyGorulintSources(t, dir)
	return dir
}
