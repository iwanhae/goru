package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		dst := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dst, err)
		}
		if err := os.WriteFile(dst, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", dst, err)
		}
	}
}

func hasRule(violations []Violation, rule string) bool {
	for _, v := range violations {
		if v.Rule == rule {
			return true
		}
	}
	return false
}

func TestZeroExternalDepsScopedToRootModuleOnly(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":              "module goru\n\ngo 1.26\n\nrequire example.com/heavy v1.0.0\n",
		"ARCHITECTURE.md":     "# Architecture\n",
		"apps/coding/go.mod":  "module goru/apps/coding\n\ngo 1.26\n\nrequire example.com/heavy v1.0.0\n",
		"apps/coding/main.go": "package main\n\nfunc main() {}\n",
	})
	violations, err := lintTargets([]string{dir})
	if err != nil {
		t.Fatalf("lintTargets: %v", err)
	}
	rootHits := 0
	appHits := 0
	for _, v := range violations {
		if v.Rule == "arch/zero-external-deps" {
			if strings.Contains(v.File, "apps/coding") {
				appHits++
			} else {
				rootHits++
			}
		}
	}
	if rootHits != 1 || appHits != 0 {
		t.Fatalf("zero-external-deps rootHits=%d appHits=%d (want 1, 0): %v", rootHits, appHits, violations)
	}
}

func TestLayerImportsEnforceMonorepoDAG(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":                    "module goru\n\ngo 1.26\n",
		"ARCHITECTURE.md":           "# Architecture\n",
		"core/session/bad.go":       "package session\n\nimport _ \"goru/tools/fs\"\n",
		"core/llm/bad.go":           "package llm\n\nimport _ \"goru/core/record\"\n",
		"apps/coding/go.mod":        "module goru/apps/coding\n\ngo 1.26\n",
		"apps/coding/server/bad.go": "package server\n\nimport _ \"goru/apps/coding/config\"\n",
	})
	violations, err := lintTargets([]string{dir})
	if err != nil {
		t.Fatalf("lintTargets: %v", err)
	}
	count := 0
	for _, v := range violations {
		if v.Rule == "arch/layer-imports" {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("got %d layer violations, want 3: %v", count, violations)
	}
}

func TestNoHTTPInCoreAndNoDirectPersistenceInCoreSession(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":              "module goru\n\ngo 1.26\n",
		"ARCHITECTURE.md":     "# Architecture\n",
		"core/session/bad.go": "package session\n\nimport (\n\t\"net/http\"\n\t\"os\"\n)\n\nvar _ = http.NewServeMux\nvar _ = os.WriteFile\n",
		"tools/fs/bad.go":     "package fs\n\nimport \"encoding/json\"\n\nfunc f(b []byte) { var x any; _ = json.Unmarshal(b, &x) }\n",
	})
	violations, err := lintTargets([]string{dir})
	if err != nil {
		t.Fatalf("lintTargets: %v", err)
	}
	for _, rule := range []string{"arch/no-http-in-core", "arch/no-direct-persistence", "arch/tool-decode-args"} {
		if !hasRule(violations, rule) {
			t.Fatalf("expected rule %s in %v", rule, violations)
		}
	}
}

func TestNoAPIKeyJSONLeakInServerAndWorkspace(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":                       "module goru\n\ngo 1.26\n",
		"ARCHITECTURE.md":              "# Architecture\n",
		"apps/coding/go.mod":           "module goru/apps/coding\n\ngo 1.26\n",
		"apps/coding/server/leak.go":   "package server\n\ntype Resp struct {\n\tAPIKey string `json:\"api_key\"`\n}\n",
		"apps/coding/workspace/bad.go": "package workspace\n\nvar m = map[string]any{\"api_key\": \"x\"}\n",
	})
	violations, err := lintTargets([]string{dir})
	if err != nil {
		t.Fatalf("lintTargets: %v", err)
	}
	hits := 0
	for _, v := range violations {
		if v.Rule == "security/no-apikey-json-leak" {
			hits++
		}
	}
	if hits < 2 {
		t.Fatalf("expected >= 2 api_key leak violations, got %d: %v", hits, violations)
	}
}
