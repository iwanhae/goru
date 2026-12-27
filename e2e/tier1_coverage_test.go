//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTier1_RequireCoverage_InvalidValueFailsThePackageBeforeAnyTestRuns(t *testing.T) {
	t.Parallel()
	repoRoot := findRepoRoot(t)
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, requireCoverageEnv+"=") })
	env = append(env, requireCoverageEnv+"=true")
	refusal := requireCoverageEnv + ` must be 1 or unset, got "true"`
	for _, pkg := range []struct {
		name       string
		importPath string
		pattern    string
		flags      []string
	}{
		{name: "runtime", importPath: "goru/internal/runtime", pattern: "./internal/runtime/"},
		{name: "e2e", importPath: "goru/e2e", pattern: "./e2e/", flags: []string{"-tags=e2e"}},
	} {
		goTest := runCmd(t, repoRoot, env, "", 3*time.Minute, "go", slices.Concat([]string{"test", "-count=1", "-run", "TestNothing"}, pkg.flags, []string{pkg.pattern})...)
		if goTest.ExitCode == 0 || !strings.Contains(goTest.Combined, refusal) || !strings.Contains(goTest.Combined, "FAIL\t"+pkg.importPath+"\t") {
			t.Fatalf("%s: go test with an invalid %s must fail before -run filters the tests, got exit %d:\n%s", pkg.name, requireCoverageEnv, goTest.ExitCode, goTest.Combined)
		}
		bin := filepath.Join(t.TempDir(), pkg.name+".test")
		build := runCmd(t, repoRoot, nil, "", 3*time.Minute, "go", slices.Concat([]string{"test", "-c", "-o", bin}, pkg.flags, []string{pkg.pattern})...)
		if build.ExitCode != 0 {
			t.Fatalf("%s: go test -c failed (exit %d):\n%s", pkg.name, build.ExitCode, build.Combined)
		}
		direct := runCmd(t, repoRoot, env, "", time.Minute, bin, "-test.run=TestNothing")
		if direct.ExitCode != 2 || !strings.Contains(direct.Combined, refusal) {
			t.Fatalf("%s: the test binary must exit 2 with the refusal, got exit %d:\n%s", pkg.name, direct.ExitCode, direct.Combined)
		}
	}
}
