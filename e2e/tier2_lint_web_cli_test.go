//go:build e2e

package e2e

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTier2_WebLint_LintScriptsCoverRootSourceAndModuleFiles(t *testing.T) {
	t.Parallel()
	webDir := filepath.Join(findRepoRoot(t), "apps", "coding", "web")
	lintCopy := stageWebLintCopy(t, webDir, map[string]string{
		"eslint.config.js":     "/* stray note */\n",
		"stylelint.config.mjs": "const unusedStyleOption = 1;\n",
		"vite.config.ts":       "const unusedViteOption = 1;\n",
	})
	writeFixtureFiles(t, lintCopy, map[string]string{
		"Foo.tsx":             "// stray note\nexport const x = 1;\n",
		"foo.ts":              generateTSLines(401),
		"Foo.jsx":             "// stray note\nexport const x = <div />;\n",
		"theme.css":           ".probe-box {\n  color: #fff;\n}\n",
		"root-probe.mts":      "// root probe note\nexport const load = () => fetch('/api/config');\n",
		"root-probe.cts":      "/* root probe note */\nexport const hash = () => window.location.hash;\n",
		"src/state/probe.mts": "/* probe note */\nimport { useTheme } from '../hooks/useTheme';\nexport const ink = 'white';\n",
		"src/hooks/probe.cts": "// probe note\nexport const x = 1;\n",
	})

	res := runCmd(t, lintCopy, nil, "", 2*time.Minute, "npm", "run", "lint")
	if res.ExitCode != 1 {
		t.Fatalf("expected npm run lint to fail on root, config, and module violations, got %d\noutput:\n%s", res.ExitCode, res.Combined)
	}
	for _, file := range []string{
		"eslint.config.js",
		"stylelint.config.mjs",
		"vite.config.ts",
		"Foo.tsx",
		"foo.ts",
		"Foo.jsx",
		"root-probe.mts",
		"root-probe.cts",
		"src/state/probe.mts",
		"src/hooks/probe.cts",
	} {
		if !strings.Contains(res.Combined, file) {
			t.Fatalf("expected npm run lint to report a violation in %s, got output:\n%s", file, res.Combined)
		}
	}

	cssRes := runCmd(t, lintCopy, nil, "", 2*time.Minute, "npm", "run", "lint:css")
	if cssRes.ExitCode != 2 {
		t.Fatalf("expected npm run lint:css to fail on a root stylesheet violation, got %d\noutput:\n%s", cssRes.ExitCode, cssRes.Combined)
	}
	if !strings.Contains(cssRes.Combined, "theme.css") {
		t.Fatalf("expected npm run lint:css output to contain theme.css, got:\n%s", cssRes.Combined)
	}
}
