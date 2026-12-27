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
	webDir := filepath.Join(findRepoRoot(t), "web")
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
	for _, want := range [][2]string{
		{"eslint.config.js", "goru/no-comments"},
		{"stylelint.config.mjs", "no-unused-vars"},
		{"vite.config.ts", "@typescript-eslint/no-unused-vars"},
		{"Foo.tsx", "goru/no-comments"},
		{"foo.ts", "goru/max-file-lines"},
		{"Foo.jsx", "goru/no-comments"},
		{"root-probe.mts", "goru/no-comments"},
		{"root-probe.mts", "no-restricted-globals"},
		{"root-probe.cts", "goru/no-comments"},
		{"root-probe.cts", "no-restricted-properties"},
		{"src/state/probe.mts", "goru/no-comments"},
		{"src/state/probe.mts", "goru/layer-boundaries"},
		{"src/state/probe.mts", "goru/no-raw-colors"},
		{"src/hooks/probe.cts", "goru/no-comments"},
	} {
		if !eslintOutputPairsRuleWithFile(res.Combined, want[0], want[1]) {
			t.Fatalf("expected npm run lint to report %s under %s, got output:\n%s", want[1], want[0], res.Combined)
		}
	}

	cssRes := runCmd(t, lintCopy, nil, "", 2*time.Minute, "npm", "run", "lint:css")
	if cssRes.ExitCode != 2 {
		t.Fatalf("expected npm run lint:css to fail on a raw-hex root stylesheet, got %d\noutput:\n%s", cssRes.ExitCode, cssRes.Combined)
	}
	for _, want := range []string{"theme.css", "color-no-hex", "Hex colors are raw colors."} {
		if !strings.Contains(cssRes.Combined, want) {
			t.Fatalf("expected npm run lint:css output to contain %q, got:\n%s", want, cssRes.Combined)
		}
	}
}
