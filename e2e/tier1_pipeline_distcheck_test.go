//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

const distCheckDir = "internal/server/web/dist"

const (
	distCheckStale     = distCheckDir + " is stale: run make _web-build and commit the rebuilt bundle"
	distCheckUntracked = distCheckDir + " has build output that is not tracked (untracked or ignored): commit the rebuilt bundle and remove any .gitignore rule that matches " + distCheckDir
	distCheckStray     = "untracked files outside " + distCheckDir + ": _web-build must write only into " + distCheckDir + " (outDir in web/vite.config.ts); commit or remove them before committing the bundle"
)

func gitInFixture(t *testing.T, dir string, args ...string) {
	t.Helper()
	res := runCmd(t, dir, nil, "", time.Minute, "git", args...)
	if res.ExitCode != 0 {
		t.Fatalf("git %s failed in the fixture repository (exit %d):\n%s", strings.Join(args, " "), res.ExitCode, res.Combined)
	}
}

func newDistCheckRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFixtureFiles(t, dir, map[string]string{
		"Makefile":   readMakefile(t),
		".gitignore": "web/node_modules/\n",
		"web/package.json": `{
  "name": "dist-check-fixture",
  "private": true,
  "scripts": {
    "build": "node -e \"process.exit(0)\""
  }
}
`,
		"web/node_modules/.bin/noop":  "",
		distCheckDir + "/index.html":  "<!doctype html><title>fixture</title>\n",
		distCheckDir + "/assets/x.js": "console.log('x')\n",
	})
	gitInFixture(t, dir, "init", "-q")
	gitInFixture(t, dir, "add", "-A")
	gitInFixture(t, dir, "-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	tracked := runCmd(t, dir, nil, "", time.Minute, "git", "ls-files")
	if tracked.ExitCode != 0 || !strings.Contains(tracked.Stdout, distCheckDir+"/assets/x.js\n") || strings.Contains(tracked.Stdout, "web/node_modules") {
		t.Fatalf("the fixture must track the bundle and ignore web/node_modules/, got exit %d and:\n%s", tracked.ExitCode, tracked.Combined)
	}
	return dir
}

func TestTier1_Pipeline_DistCheckFailsOnStaleUntrackedIgnoredAndStrayOutput(t *testing.T) {
	t.Parallel()
	messages := []string{distCheckStale, distCheckUntracked, distCheckStray}
	const untrackedInBundle = distCheckDir + "/assets/y.js\n" + distCheckUntracked
	cases := []struct {
		name       string
		arrange    func(t *testing.T, dir string)
		listed     string
		stdoutTail string
		message    string
	}{
		{
			name: "a tracked bundle file was modified",
			arrange: func(t *testing.T, dir string) {
				writeFixtureFiles(t, dir, map[string]string{distCheckDir + "/assets/x.js": "console.log('changed')\n"})
			},
			listed:     distCheckDir + "/assets/x.js |",
			stdoutTail: distCheckStale,
			message:    distCheckStale,
		},
		{
			name: "an untracked file sits in the bundle",
			arrange: func(t *testing.T, dir string) {
				writeFixtureFiles(t, dir, map[string]string{distCheckDir + "/assets/y.js": ""})
			},
			listed:     distCheckDir + "/assets/y.js",
			stdoutTail: untrackedInBundle,
			message:    distCheckUntracked,
		},
		{
			name: "a git-ignored file sits in the bundle",
			arrange: func(t *testing.T, dir string) {
				writeFixtureFiles(t, dir, map[string]string{
					".gitignore":                  "web/node_modules/\n" + distCheckDir + "/assets/y.js\n",
					distCheckDir + "/assets/y.js": "",
				})
			},
			listed:     distCheckDir + "/assets/y.js",
			stdoutTail: untrackedInBundle,
			message:    distCheckUntracked,
		},
		{
			name: "an untracked file sits outside the bundle",
			arrange: func(t *testing.T, dir string) {
				writeFixtureFiles(t, dir, map[string]string{"dist2/x.js": ""})
			},
			listed:     "dist2/x.js",
			stdoutTail: "dist2/x.js\n" + distCheckStray,
			message:    distCheckStray,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := newDistCheckRepo(t)
			tc.arrange(t, dir)
			res := runCmd(t, dir, nil, "", time.Minute, "make", "_dist-check")
			if res.ExitCode == 0 {
				t.Fatalf("make _dist-check must fail when %s, got exit 0:\n%s", tc.name, res.Combined)
			}
			if !strings.Contains(res.Stderr, "_dist-check] Error 1") {
				t.Fatalf("the failure must come from the _dist-check recipe, got exit %d:\n%s", res.ExitCode, res.Combined)
			}
			if !strings.HasSuffix(res.Stdout, tc.stdoutTail+"\n") {
				t.Fatalf("make _dist-check must end with its exact message when %s, got exit %d:\n%s", tc.name, res.ExitCode, res.Combined)
			}
			if !strings.Contains(res.Stdout, tc.listed) {
				t.Fatalf("make _dist-check must name the offending file when %s, got:\n%s", tc.name, res.Combined)
			}
			for _, message := range messages {
				if message != tc.message && strings.Contains(res.Combined, message) {
					t.Fatalf("%s must fail for its own message only, got also %q:\n%s", tc.name, message, res.Combined)
				}
			}
		})
	}

	t.Run("a committed bundle with nothing else written passes", func(t *testing.T) {
		res := runCmd(t, newDistCheckRepo(t), nil, "", time.Minute, "make", "_dist-check")
		if res.ExitCode != 0 {
			t.Fatalf("make _dist-check must pass on a committed bundle, got exit %d:\n%s", res.ExitCode, res.Combined)
		}
		for _, message := range messages {
			if strings.Contains(res.Combined, message) {
				t.Fatalf("a clean checkout must not be reported, got %q:\n%s", message, res.Combined)
			}
		}
	})
}
