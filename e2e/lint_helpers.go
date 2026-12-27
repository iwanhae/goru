//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

const defaultArchitectureDoc = "# Architecture\n\nLayers: server -> runtime -> {agent, store, llm, tool} -> llm.\n"

func runGorulintIn(t *testing.T, dir string) CmdResult {
	t.Helper()
	return runCmd(t, dir, nil, "", 30*time.Second, ensureGorulintBinary(t), "./...")
}

func runGorulintFixture(t *testing.T, files map[string]string) CmdResult {
	t.Helper()
	fixtureDir := t.TempDir()
	if _, hasMod := files["go.mod"]; !hasMod {
		if err := os.WriteFile(filepath.Join(fixtureDir, "go.mod"), []byte("module goru\n\ngo 1.26\n"), 0o600); err != nil {
			t.Fatalf("write default fixture go.mod: %v", err)
		}
	}
	if _, hasDoc := files["ARCHITECTURE.md"]; !hasDoc {
		if err := os.WriteFile(filepath.Join(fixtureDir, "ARCHITECTURE.md"), []byte(defaultArchitectureDoc), 0o600); err != nil {
			t.Fatalf("write default fixture ARCHITECTURE.md: %v", err)
		}
	}
	writeFixtureFiles(t, fixtureDir, files)
	return runGorulintIn(t, fixtureDir)
}

func assertGorulintRejects(t *testing.T, name string, res CmdResult, expectedRule string) {
	t.Helper()
	if res.ExitCode == 0 {
		t.Fatalf("%s: expected non-zero exit code for rule %s, got 0\noutput:\n%s", name, expectedRule, res.Combined)
	}
	if !strings.Contains(res.Combined, expectedRule) {
		t.Fatalf("%s: expected output to contain %q, got:\n%s", name, expectedRule, res.Combined)
	}
	if len(strings.TrimSpace(res.Combined)) <= len(expectedRule)+10 {
		t.Fatalf("%s: expected actionable remediation guidance alongside %q, got:\n%s", name, expectedRule, res.Combined)
	}
}

func assertGorulintPasses(t *testing.T, name string, res CmdResult) {
	t.Helper()
	if res.ExitCode != 0 {
		t.Fatalf("%s: expected exit code 0, got %d\noutput:\n%s", name, res.ExitCode, res.Combined)
	}
}

func readMakefile(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(findRepoRoot(t), "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	return string(raw)
}

func makefileVariable(t *testing.T, name string) string {
	t.Helper()
	raw := readMakefile(t)
	for _, line := range strings.Split(raw, "\n") {
		if value, ok := strings.CutPrefix(line, name+" :="); ok {
			return strings.TrimSpace(value)
		}
	}
	t.Fatalf("the Makefile must define %s :=, got:\n%s", name, raw)
	return ""
}

func makeLintGolangciArgs(t *testing.T) []string {
	t.Helper()
	packages := strings.Fields(makefileVariable(t, "GO_PACKAGES"))
	if len(packages) == 0 {
		t.Fatalf("the Makefile must define a non-empty GO_PACKAGES")
	}
	invocation := ""
	for _, line := range strings.Split(readMakefile(t), "\n") {
		if value, ok := strings.CutPrefix(line, "\tgolangci-lint run "); ok {
			invocation = value
		}
	}
	if invocation == "" {
		t.Fatalf("the Makefile must define a 'golangci-lint run' recipe line, got:\n%s", readMakefile(t))
	}
	args := []string{"run"}
	for _, field := range strings.Fields(invocation) {
		if field == "$(GO_PACKAGES)" {
			args = append(args, packages...)
			continue
		}
		args = append(args, field)
	}
	if !slices.Contains(args, "--build-tags=e2e") {
		t.Fatalf("the Makefile's golangci-lint invocation must lint with the e2e build tag, got %v", args)
	}
	repoRoot := findRepoRoot(t)
	linted := goListImportPaths(t, repoRoot, packages...)
	if every := goListImportPaths(t, repoRoot, "./..."); !slices.Equal(linted, every) {
		t.Fatalf("the Makefile's GO_PACKAGES %v must lint exactly the packages of go list ./... (outside web/node_modules); it resolves to %v while go list ./... reports %v", packages, linted, every)
	}
	return args
}

const webNodeModulesImportPathFragment = "/web/node_modules/"

func goListRawImportPaths(t *testing.T, dir string, patterns ...string) []string {
	t.Helper()
	res := runCmd(t, dir, nil, "", 2*time.Minute, "go", append([]string{"list", "-tags=e2e"}, patterns...)...)
	if res.ExitCode != 0 {
		t.Fatalf("go list -tags=e2e %v failed in %s (exit %d):\n%s", patterns, dir, res.ExitCode, res.Combined)
	}
	return strings.Fields(res.Stdout)
}

func goListImportPaths(t *testing.T, dir string, patterns ...string) []string {
	t.Helper()
	return slices.DeleteFunc(goListRawImportPaths(t, dir, patterns...), func(path string) bool {
		return strings.Contains(path, webNodeModulesImportPathFragment)
	})
}

type ESLintMessage struct {
	RuleID   string `json:"ruleId"`
	Severity int    `json:"severity"`
	Message  string `json:"message"`
	Line     int    `json:"line"`
}

type ESLintFileResult struct {
	FilePath        string          `json:"filePath"`
	ErrorCount      int             `json:"errorCount"`
	FatalErrorCount int             `json:"fatalErrorCount"`
	Messages        []ESLintMessage `json:"messages"`
}

func runESLintStdin(t *testing.T, virtualRelPath string, source string) (CmdResult, []ESLintFileResult) {
	t.Helper()
	repoRoot := findRepoRoot(t)
	webDir := filepath.Join(repoRoot, "web")
	eslintBin := filepath.Join(webDir, "node_modules", ".bin", "eslint")
	res := runCmd(
		t,
		webDir,
		nil,
		source,
		30*time.Second,
		eslintBin,
		"--stdin",
		"--stdin-filename",
		virtualRelPath,
		"--format",
		"json",
	)
	if res.ExitCode != 0 && res.ExitCode != 1 {
		t.Fatalf("eslint unexpected exit=%d for %s\nstdout:\n%s\nstderr:\n%s", res.ExitCode, virtualRelPath, res.Stdout, res.Stderr)
	}
	var parsed []ESLintFileResult
	if err := json.Unmarshal([]byte(res.Stdout), &parsed); err != nil {
		t.Fatalf("parse eslint JSON for %s: %v\nstdout:\n%s\nstderr:\n%s", virtualRelPath, err, res.Stdout, res.Stderr)
	}
	if len(parsed) != 1 {
		t.Fatalf("expected 1 eslint file result for %s, got %d", virtualRelPath, len(parsed))
	}
	if parsed[0].FatalErrorCount != 0 {
		t.Fatalf("eslint fatal parse error for %s: %+v", virtualRelPath, parsed[0].Messages)
	}
	return res, parsed
}

func assertESLintHasRules(t *testing.T, name string, res CmdResult, parsed []ESLintFileResult, expectedRules ...string) {
	t.Helper()
	if res.ExitCode != 1 {
		t.Fatalf("%s: expected eslint exit code 1, got %d\nmessages=%+v", name, res.ExitCode, parsed[0].Messages)
	}
	for _, want := range expectedRules {
		found := false
		for _, m := range parsed[0].Messages {
			if m.RuleID == want && m.Severity == 2 && strings.TrimSpace(m.Message) != "" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s: expected eslint rule %q (severity 2), got messages=%+v", name, want, parsed[0].Messages)
		}
	}
}

func assertESLintPasses(t *testing.T, name string, res CmdResult, parsed []ESLintFileResult) {
	t.Helper()
	if res.ExitCode != 0 || parsed[0].ErrorCount != 0 {
		t.Fatalf("%s: expected eslint pass (exit 0, 0 errors), got exit=%d errors=%d messages=%+v", name, res.ExitCode, parsed[0].ErrorCount, parsed[0].Messages)
	}
}

func runStylelintStdin(t *testing.T, virtualRelPath string, cssSource string) CmdResult {
	t.Helper()
	repoRoot := findRepoRoot(t)
	webDir := filepath.Join(repoRoot, "web")
	stylelintBin := filepath.Join(webDir, "node_modules", ".bin", "stylelint")
	return runCmd(
		t,
		webDir,
		nil,
		cssSource,
		30*time.Second,
		stylelintBin,
		"--stdin",
		"--stdin-filename",
		virtualRelPath,
	)
}

func assertStylelintHasRules(t *testing.T, name string, res CmdResult, expectedRules ...string) {
	t.Helper()
	if res.ExitCode != 2 {
		t.Fatalf("%s: expected stylelint exit code 2, got %d\noutput:\n%s", name, res.ExitCode, res.Combined)
	}
	for _, want := range expectedRules {
		if !strings.Contains(res.Combined, want) {
			t.Fatalf("%s: expected stylelint output to contain %q, got:\n%s", name, want, res.Combined)
		}
	}
}

func assertStylelintPasses(t *testing.T, name string, res CmdResult) {
	t.Helper()
	if res.ExitCode != 0 {
		t.Fatalf("%s: expected stylelint exit code 0, got %d\noutput:\n%s", name, res.ExitCode, res.Combined)
	}
}

func generateGoLines(pkgName string, totalLines int) string {
	var b strings.Builder
	b.WriteString("package " + pkgName + "\n")
	for i := 2; i <= totalLines; i++ {
		b.WriteString("var _ = 0\n")
	}
	return b.String()
}

func generateTSLines(totalLines int) string {
	var b strings.Builder
	for i := 1; i <= totalLines; i++ {
		fmt.Fprintf(&b, "export const v%d = %d;\n", i, i)
	}
	return b.String()
}

func generateCSSLines(totalLines int) string {
	var b strings.Builder
	b.WriteString(":root {\n")
	for i := 1; i <= totalLines-2; i++ {
		fmt.Fprintf(&b, "  --p-%d: 1px;\n", i)
	}
	b.WriteString("}\n")
	return b.String()
}
