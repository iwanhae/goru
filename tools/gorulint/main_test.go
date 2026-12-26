package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func writeFixture(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func lintFixture(t *testing.T, files map[string]string) []Violation {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, files)
	violations, err := lintTargets([]string{root})
	if err != nil {
		t.Fatalf("lintTargets returned unexpected error: %v", err)
	}
	return violations
}

func requireRules(t *testing.T, violations []Violation, wantRules []string) {
	t.Helper()
	if len(violations) != len(wantRules) {
		t.Fatalf("got %d violations, want %d:\n%v", len(violations), len(wantRules), formatViolations(violations))
	}
	for i, want := range wantRules {
		if violations[i].Rule != want {
			t.Errorf("violation[%d].Rule = %q, want %q (full: %s)", i, violations[i].Rule, want, violations[i].String())
		}
		if violations[i].Message == "" || violations[i].Fix == "" {
			t.Errorf("violation[%d] missing actionable message/fix: %+v", i, violations[i])
		}
	}
}

func formatViolations(vs []Violation) string {
	var b strings.Builder
	for _, v := range vs {
		b.WriteString(v.String())
		b.WriteByte('\n')
	}
	return b.String()
}

func makeLines(n int, trailingNewline bool) string {
	var b strings.Builder
	b.WriteString("package sample\n")
	for i := 1; i < n; i++ {
		if i == n-1 && !trailingNewline {
			b.WriteString("const _ = 0")
		} else {
			b.WriteString("const _ = 0\n")
		}
	}
	return b.String()
}

func TestLayerImports(t *testing.T) {
	t.Run("valid DAG edges", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                    "module goru\n\ngo 1.26\n",
			"main.go":                   "package main\nimport (\n\t_ \"goru/internal/agent\"\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/runtime\"\n\t_ \"goru/internal/server\"\n\t_ \"goru/internal/store\"\n\t_ \"goru/internal/tool\"\n)\nfunc main() {}\n",
			"internal/server/s.go":      "package server\nimport _ \"goru/internal/runtime\"\n",
			"internal/server/s_test.go": "package server_test\nimport (\n\t_ \"goru/internal/server\"\n\t_ \"goru/internal/runtime\"\n)\n",
			"internal/runtime/r.go":     "package runtime\nimport (\n\t_ \"goru/internal/agent\"\n\t_ \"goru/internal/store\"\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/tool\"\n)\n",
			"internal/agent/a.go":       "package agent\nimport (\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/tool\"\n)\n",
			"internal/store/st.go":      "package store\nimport (\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/store/sub\"\n)\n",
			"internal/tool/t.go":        "package tool\nimport _ \"goru/internal/llm\"\n",
			"internal/llm/l.go":         "package llm\nimport _ \"fmt\"\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("unregistered internal layer is rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                    "module goru\n\ngo 1.26\n",
			"internal/config/loader.go": "package config\nimport _ \"goru/internal/server\"\n",
			"internal/llm/l.go":         "package llm\nimport _ \"fmt\"\n",
		})
		requireRules(t, vs, []string{"arch/layer-imports"})
		if !strings.Contains(vs[0].Message, "internal/config is not a registered layer") {
			t.Fatalf("unexpected message: %s", vs[0].String())
		}
	})

	t.Run("custom module valid edge", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":               "module example.com/app\n\ngo 1.26\n",
			"internal/server/s.go": "package server\nimport _ \"example.com/app/internal/runtime\"\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("forbidden edges across all layers", func(t *testing.T) {
		cases := []struct {
			name  string
			files map[string]string
			want  int
		}{
			{
				name: "server imports store agent llm tool",
				files: map[string]string{
					"go.mod":               "module goru\n\ngo 1.26\n",
					"internal/server/s.go": "package server\nimport (\n\t_ \"goru/internal/store\"\n\t_ \"goru/internal/agent\"\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/tool\"\n)\n",
				},
				want: 4,
			},
			{
				name: "server test imports store",
				files: map[string]string{
					"go.mod":                    "module goru\n\ngo 1.26\n",
					"internal/server/s_test.go": "package server_test\nimport _ \"goru/internal/store\"\n",
				},
				want: 1,
			},
			{
				name: "runtime imports server",
				files: map[string]string{
					"go.mod":                "module goru\n\ngo 1.26\n",
					"internal/runtime/r.go": "package runtime\nimport _ \"goru/internal/server\"\n",
				},
				want: 1,
			},
			{
				name: "agent imports store runtime server",
				files: map[string]string{
					"go.mod":              "module goru\n\ngo 1.26\n",
					"internal/agent/a.go": "package agent\nimport (\n\t_ \"goru/internal/store\"\n\t_ \"goru/internal/runtime\"\n\t_ \"goru/internal/server\"\n)\n",
				},
				want: 3,
			},
			{
				name: "store imports agent tool runtime server",
				files: map[string]string{
					"go.mod":              "module goru\n\ngo 1.26\n",
					"internal/store/s.go": "package store\nimport (\n\t_ \"goru/internal/agent\"\n\t_ \"goru/internal/tool\"\n\t_ \"goru/internal/runtime\"\n\t_ \"goru/internal/server\"\n)\n",
				},
				want: 4,
			},
			{
				name: "tool imports agent store runtime server",
				files: map[string]string{
					"go.mod":             "module goru\n\ngo 1.26\n",
					"internal/tool/t.go": "package tool\nimport (\n\t_ \"goru/internal/agent\"\n\t_ \"goru/internal/store\"\n\t_ \"goru/internal/runtime\"\n\t_ \"goru/internal/server\"\n)\n",
				},
				want: 4,
			},
			{
				name: "llm imports store",
				files: map[string]string{
					"go.mod":            "module goru\n\ngo 1.26\n",
					"internal/llm/l.go": "package llm\nimport _ \"goru/internal/store\"\n",
				},
				want: 1,
			},
			{
				name: "subpackage target and source",
				files: map[string]string{
					"go.mod":                  "module goru\n\ngo 1.26\n",
					"internal/agent/sub/a.go": "package sub\nimport _ \"goru/internal/store/sub\"\n",
				},
				want: 1,
			},
			{
				name: "custom module violation",
				files: map[string]string{
					"go.mod":               "module example.com/app\n\ngo 1.26\n",
					"internal/server/s.go": "package server\nimport _ \"example.com/app/internal/store\"\n",
				},
				want: 1,
			},
			{
				name: "unknown internal layer rejected",
				files: map[string]string{
					"go.mod":              "module goru\n\ngo 1.26\n",
					"internal/agent/a.go": "package agent\nimport _ \"goru/internal/unknown\"\n",
				},
				want: 1,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				vs := lintFixture(t, tc.files)
				want := make([]string, tc.want)
				for i := range want {
					want[i] = "arch/layer-imports"
				}
				requireRules(t, vs, want)
			})
		}
	})
}

func TestNoHTTPInCore(t *testing.T) {
	t.Run("allowed usage", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                     "module goru\n\ngo 1.26\n",
			"internal/server/s.go":       "package server\nimport \"net/http\"\nfunc f(w http.ResponseWriter, r *http.Request) { _ = w; _ = r }\n",
			"internal/llm/c.go":          "package llm\nimport \"net/http\"\ntype box struct { Handler int }\nfunc f() *http.Client { _ = http.MethodPost; _ = http.DefaultTransport; return &http.Client{} }\n",
			"internal/llm/c_test.go":     "package llm\nimport (\n\t\"net/http\"\n\t\"net/http/httptest\"\n)\nfunc f() { srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _ = w })); srv.Close() }\n",
			"internal/runtime/r_test.go": "package runtime\nimport \"net/http/httptest\"\nfunc f() { _ = httptest.NewRecorder() }\n",
			"internal/llm/dot_ok.go":     "package llm\nimport . \"net/http\"\ntype myBox struct { Handler int }\ntype ResponseWriter struct{}\nfunc g(b myBox) int { _ = myBox{Handler: 1}; _ = MethodGet; return b.Handler }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("core layers ban net/http and prod httptest", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"internal/agent/a.go":      "package agent\nimport \"net/http\"\nvar _ = http.MethodGet\n",
			"internal/store/s.go":      "package store\nimport h \"net/http\"\nvar _ = h.MethodGet\n",
			"internal/tool/t.go":       "package tool\nimport _ \"net/http\"\n",
			"internal/runtime/r.go":    "package runtime\nimport (\n\t. \"net/http\"\n\t\"net/http/httptest\"\n)\nvar _ = MethodGet\nvar _ = httptest.NewRecorder\n",
			"internal/agent/a_test.go": "package agent\nimport \"net/http\"\nvar _ = http.MethodGet\n",
			"internal/tool/misc.go":    "package tool\nimport (\n\t_ \"net/http/httputil\"\n\t_ \"net/http/cgi\"\n)\n",
		})
		requireRules(t, vs, []string{
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
		})
	})

	t.Run("llm prod bans the full server-side surface", func(t *testing.T) {
		src := strings.Join([]string{
			"package llm",
			"import \"net/http\"",
			"func f() {",
			"\th := http.FileServer(http.Dir(\".\"))",
			"\thttp.Handle(\"/\", h)",
			"\thttp.HandleFunc(\"/\", func(http.ResponseWriter, *http.Request) {})",
			"\thttp.Serve(nil, nil)",
			"\thttp.ServeTLS(nil, nil, \"\", \"\")",
			"\thttp.ServeFile(nil, nil, \"x\")",
			"\thttp.ServeContent(nil, nil, \"x\", time.Time{}, nil)",
			"\thttp.Redirect(nil, nil, \"/\", 0)",
			"\thttp.TimeoutHandler(nil, 0, \"\")",
			"\thttp.StripPrefix(\"/\", nil)",
			"\thttp.MaxBytesHandler(nil, 0)",
			"\thttp.SetCookie(nil, nil)",
			"\thttp.Error(nil, \"x\", 0)",
			"\thttp.NotFound(nil, nil)",
			"\thttp.NotFoundHandler()",
			"\tvar _ http.Handler",
			"\tvar _ http.HandlerFunc",
			"\tvar _ *http.ServeMux",
			"\thttp.ListenAndServe(\"\", nil)",
			"\thttp.ListenAndServeTLS(\"\", \"\", \"\", nil)",
			"}",
		}, "\n")
		vs := lintFixture(t, map[string]string{
			"go.mod":            "module goru\n\ngo 1.26\n",
			"internal/llm/s.go": src,
		})
		if len(vs) != 21 {
			t.Fatalf("got %d violations, want 21:\n%s", len(vs), formatViolations(vs))
		}
	})

	t.Run("llm prod bans httptest and server symbols including aliases", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":            "module goru\n\ngo 1.26\n",
			"internal/llm/a.go": "package llm\nimport (\n\t\"net/http\"\n\t\"net/http/httptest\"\n)\nfunc f(w http.ResponseWriter, h http.Handler) {\n\t_ = httptest.NewRecorder()\n\t_ = http.HandlerFunc(nil)\n\t_ = http.NewServeMux()\n\tvar _ *http.ServeMux\n\t_ = http.ListenAndServe(\":0\", h)\n\t_ = w\n}\n",
			"internal/llm/b.go": "package llm\nimport h \"net/http\"\nfunc g(w h.ResponseWriter) { _ = h.HandlerFunc(nil); _ = w }\n",
		})
		requireRules(t, vs, []string{
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
		})
	})
}

func TestNoFatalOutsideMain(t *testing.T) {
	t.Run("allowed usage", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                 "module goru\n\ngo 1.26\n",
			"main.go":                "package main\nimport (\n\t\"log\"\n\t\"os\"\n)\nfunc main() {\n\tlog.Fatal(\"a\")\n\tlog.Fatalf(\"%s\", \"b\")\n\tlog.Fatalln(\"c\")\n\tos.Exit(1)\n}\n",
			"tools/gorulint/main.go": "package main\nimport \"os\"\nfunc main() { os.Exit(0) }\n",
			"internal/agent/a.go":    "package agent\nimport (\n\t\"log\"\n\t\"os\"\n)\ntype logger struct{}\nfunc (logger) Fatal() {}\nfunc f() { log.Printf(\"ok\"); _, _ = os.ReadFile(\"x\"); logger{}.Fatal() }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("TestMain may exit from a test file", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"internal/agent/a_test.go": "package agent\nimport (\n\t\"os\"\n\t\"testing\"\n)\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\nfunc TestX(t *testing.T) { _ = t }\n",
			"internal/agent/b_test.go": "package agent\nimport \"os\"\nfunc TestY(t *testing.T) { os.Exit(1) }\n",
		})
		requireRules(t, vs, []string{"arch/no-fatal-outside-main"})
		if !strings.Contains(vs[0].File, "b_test.go") {
			t.Fatalf("only os.Exit outside TestMain must be reported, got %s", vs[0].String())
		}
	})

	t.Run("forbidden usage outside package main main.go", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                          "module goru\n\ngo 1.26\n",
			"internal/agent/a.go":             "package agent\nimport (\n\t\"log\"\n\t\"os\"\n)\nfunc f() {\n\tlog.Fatal(\"a\")\n\tlog.Fatalf(\"%s\", \"b\")\n\tlog.Fatalln(\"c\")\n\tos.Exit(1)\n\tfn := os.Exit\n\t_ = fn\n}\n",
			"internal/server/s_test.go":       "package server\nimport \"os\"\nfunc f() { os.Exit(1) }\n",
			"helper.go":                       "package main\nimport \"os\"\nfunc h() { os.Exit(1) }\n",
			"internal/runtime/nested/main.go": "package nested\nimport \"log\"\nfunc f() { log.Fatalf(\"boom\") }\n",
			"internal/store/alias.go":         "package store\nimport (\n\tl \"log\"\n\to \"os\"\n)\nfunc f() { l.Fatalf(\"x\"); o.Exit(2) }\n",
		})
		requireRules(t, vs, []string{
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
			"arch/no-fatal-outside-main",
		})
	})
}

func TestNoInitFunc(t *testing.T) {
	t.Run("allowed non-init functions and methods", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":              "module goru\n\ngo 1.26\n",
			"internal/store/s.go": "package store\ntype S struct{}\nfunc New() *S { init := 1; _ = init; return &S{} }\nfunc (s *S) init() {}\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("forbidden package-level init funcs", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"main.go":                  "package main\nfunc init() {}\nfunc main() {}\n",
			"internal/store/s.go":      "package store\nfunc init() {}\nfunc init() {}\n",
			"internal/store/s_test.go": "package store\nfunc init() {}\n",
		})
		requireRules(t, vs, []string{
			"arch/no-init-func",
			"arch/no-init-func",
			"arch/no-init-func",
			"arch/no-init-func",
		})
	})
}

func TestZeroExternalDeps(t *testing.T) {
	t.Run("allowed go.mod files", func(t *testing.T) {
		cases := []struct {
			name  string
			files map[string]string
		}{
			{
				name:  "clean go.mod",
				files: map[string]string{"go.mod": "module goru\n\ngo 1.26\n"},
			},
			{
				name:  "commented require",
				files: map[string]string{"go.mod": "module goru\n\ngo 1.26\n// require github.com/a/b v1.0.0\n"},
			},
			{
				name:  "empty require blocks",
				files: map[string]string{"go.mod": "module goru\n\ngo 1.26\nrequire ()\nrequire (\n\t// comment\n)\n"},
			},
			{
				name:  "module name with require prefix",
				files: map[string]string{"go.mod": "module example.com/require-svc\n\ngo 1.26\n"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				vs := lintFixture(t, tc.files)
				requireRules(t, vs, nil)
			})
		}
	})

	t.Run("missing go.mod is a hard error", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{"a.go": "package a\n"})
		if _, err := lintTargets([]string{root}); err == nil || !strings.Contains(err.Error(), "not inside a Go module") {
			t.Fatalf("expected a missing go.mod to fail explicitly, got %v", err)
		}
	})

	t.Run("forbidden require directives", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": strings.Join([]string{
				"module goru",
				"",
				"go 1.26",
				"require github.com/a/b v1.0.0",
				"require github.com/c/d v1.2.3 // indirect",
				"require (",
				"\tgithub.com/e/f v0.1.0",
				"\tgithub.com/g/h v2.0.0 // indirect",
				")",
				"require ( github.com/i/j v3.0.0 )",
				"",
			}, "\n"),
		})
		requireRules(t, vs, []string{
			"arch/zero-external-deps",
			"arch/zero-external-deps",
			"arch/zero-external-deps",
			"arch/zero-external-deps",
			"arch/zero-external-deps",
		})
		wantLines := []int{4, 5, 7, 8, 10}
		for i, wantLine := range wantLines {
			if vs[i].Line != wantLine {
				t.Errorf("violation[%d].Line = %d, want %d", i, vs[i].Line, wantLine)
			}
		}
	})

	t.Run("direct go.mod target argument", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\nrequire github.com/foo/bar v1.0.0\n",
		})
		vs, err := lintTargets([]string{filepath.Join(root, "go.mod")})
		if err != nil {
			t.Fatalf("lintTargets go.mod error: %v", err)
		}
		requireRules(t, vs, []string{"arch/zero-external-deps"})
	})
}

func TestNoAPIKeyJSONLeak(t *testing.T) {
	t.Run("allowed usage", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                "module goru\n\ngo 1.26\n",
			"internal/store/cfg.go": "package store\ntype Cfg struct { APIKey string `json:\"api_key\"` }\nvar M = map[string]any{\"api_key\": \"k\"}\n",
			"internal/llm/l.go":     "package llm\ntype Req struct { APIKey string `json:\"api_key\"` }\n",
			"internal/server/s.go":  "package server\nimport \"strings\"\ntype DTO struct { APIKey string `json:\"-\"` }\nfunc f(m map[string]string, body string) bool { _ = m[\"api_key\"]; return strings.Contains(body, \"api_key\") }\n",
			"internal/runtime/r.go": "package runtime\ntype DTO struct { APIKey string `json:\"-\"` }\n",
			"internal/store/o.go":   "package store\ntype Wrapper struct { ProviderConfig; Config }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("forbidden struct tags and map literals in server and runtime", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/server/s.go": strings.Join([]string{
				"package server",
				"type A struct { K string `json:\"api_key\"` }",
				"type B struct { K string `json:\"API_KEY\"` }",
				"type C struct { K string \"json:\\\"api_key\\\"\" }",
				"func f() {",
				"\t_ = struct{ K string `json:\"api_key\"` }{}",
				"\t_ = map[string]any{\"api_key\": \"x\"}",
				"\t_ = map[string]string{`api_key`: \"x\"}",
				"\t_ = map[string]any{\"API_KEY\": \"x\"}",
				"\t_ = map[string]map[string]any{\"p\": {\"api_key\": \"x\"}}",
				"}",
				"",
			}, "\n"),
			"internal/runtime/r.go": strings.Join([]string{
				"package runtime",
				"type Outer struct {",
				"\tK string `json:\"api_key,omitempty\"`",
				"\tInner struct {",
				"\t\tNested string `json:\"Api_Key,string\"`",
				"\t}",
				"}",
				"",
			}, "\n"),
		})
		requireRules(t, vs, []string{
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
		})
	})

	t.Run("renamed, untagged, and carried secrets are rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/server/s.go": strings.Join([]string{
				"package server",
				"type Untagged struct { APIKey string }",
				"type Renamed struct { Key string `json:\"key\"`; ApiKey string `json:\"apikey\"`; Token string `json:\"api-key\"` }",
				"type Dash struct { K string `json:\"API-KEY\"` }",
				"func f() {",
				"\t_ = map[string]any{\"ApiKey\": \"x\"}",
				"\t_ = map[string]any{\"api-key\": \"x\"}",
				"\tconst fieldName = \"api_key\"",
				"\t_ = map[string]any{fieldName: \"x\"}",
				"}",
			}, "\n"),
			"internal/runtime/r.go": strings.Join([]string{
				"package runtime",
				"import \"goru/internal/store\"",
				"type Snapshot struct { store.ProviderConfig }",
				"type Holder struct { Cfg *store.Config; Providers map[string]store.ProviderConfig }",
			}, "\n"),
		})
		requireRules(t, vs, []string{
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
		})
	})
}

func TestMaxFileLines(t *testing.T) {
	lineCases := []struct {
		name string
		src  string
		want int
	}{
		{name: "empty", src: "", want: 0},
		{name: "single line no newline", src: "a", want: 1},
		{name: "single line with newline", src: "a\n", want: 1},
		{name: "600 lines with newline", src: makeLines(600, true), want: 600},
		{name: "600 lines without newline", src: makeLines(600, false), want: 600},
		{name: "601 lines with newline", src: makeLines(601, true), want: 601},
		{name: "601 lines without newline", src: makeLines(601, false), want: 601},
	}
	for _, tc := range lineCases {
		if got := countPhysicalLines([]byte(tc.src)); got != tc.want {
			t.Errorf("%s: countPhysicalLines = %d, want %d", tc.name, got, tc.want)
		}
	}

	t.Run("allowed files at limit and test exemption", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":        "module goru\n\ngo 1.26\n",
			"exact_nl.go":   makeLines(600, true),
			"exact_nonl.go": makeLines(600, false),
			"large_test.go": makeLines(650, true),
		})
		requireRules(t, vs, nil)
	})

	t.Run("non-test files exceeding 600 lines fail", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":       "module goru\n\ngo 1.26\n",
			"over_nl.go":   makeLines(601, true),
			"over_nonl.go": makeLines(601, false),
		})
		requireRules(t, vs, []string{"arch/max-file-lines", "arch/max-file-lines"})
		for i, v := range vs {
			if v.Line != 601 || v.Col != 1 {
				t.Errorf("violation[%d] pos = %d:%d, want 601:1", i, v.Line, v.Col)
			}
		}
	})
}

func TestNoComments(t *testing.T) {
	t.Run("allowed directives and string literals", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"a.go": strings.Join([]string{
				"//go:build e2e",
				"",
				"package a",
				"",
				"import _ \"embed\"",
				"",
				"//go:embed a.go",
				"var embedded string",
				"",
				"//go:generate echo hi",
				"var s1 = \"// fake comment\"",
				"var s2 = `/* fake block */`",
				"",
			}, "\n"),
		})
		requireRules(t, vs, nil)
	})

	t.Run("forbidden comments and directives variants", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"a.go": strings.Join([]string{
				"// +build e2e",
				"// doc comment",
				"package a",
				"var x = 1 // inline",
				"/* block */",
				"// go:embed foo",
				"/*go:embed foo*/",
				"//go:",
				"//go: fake",
				"//go:note this is prose",
				"//go:why not",
				"//nolint:errcheck",
				"// nolint",
				"//gorulint:ignore",
				"",
			}, "\n"),
			"a_test.go":           "package a\n// test comment\n",
			"tools/gorulint/x.go": "package main\n// tool comment\n",
		})
		want := make([]string, 15)
		for i := range want {
			want[i] = "style/no-comments"
		}
		requireRules(t, vs, want)
	})
}

func TestCLIRunOrderingSkippedDirsAndErrors(t *testing.T) {
	t.Run("clean fixture exits 0 with empty output", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":  "module goru\n\ngo 1.26\n",
			"main.go": "package main\nfunc main() {}\n",
		})
		var stdout, stderr bytes.Buffer
		code := run([]string{root + "/..."}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("code = %d, want 0 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
		}
		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("expected empty output, got stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("violations exit 1 with sorted deduped format", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"b.go":   "package main\nfunc init() {}\n",
			"a.go":   "package main\n// bad\nfunc init() {}\n",
		})
		var stdout, stderr bytes.Buffer
		code := run([]string{root + "/...", filepath.Join(root, "a.go")}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("code = %d, want 1 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", stderr.String())
		}
		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 3 {
			t.Fatalf("got %d lines, want 3:\n%s", len(lines), stdout.String())
		}
		diagRe := regexp.MustCompile(`^.+:\d+:\d+: \[[a-z]+/[a-z-]+\] .+\. .+$`)
		for i, line := range lines {
			if !diagRe.MatchString(line) {
				t.Errorf("line %d does not match diagnostic format: %q", i, line)
			}
		}
		if !strings.Contains(lines[0], "/a.go:2:1: [style/no-comments]") {
			t.Errorf("unexpected first line: %q", lines[0])
		}
		if !strings.Contains(lines[1], "/a.go:3:1: [arch/no-init-func]") {
			t.Errorf("unexpected second line: %q", lines[1])
		}
		if !strings.Contains(lines[2], "/b.go:2:1: [arch/no-init-func]") {
			t.Errorf("unexpected third line: %q", lines[2])
		}
	})

	t.Run("skipped directories ignored unless root target", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":              "module goru\n\ngo 1.26\n",
			"main.go":             "package main\nfunc main() {}\n",
			".git/bad.go":         "package bad\n// ignored\n",
			"vendor/bad.go":       "package bad\n// ignored\n",
			"node_modules/bad.go": "package bad\n// ignored\n",
		})
		var stdout, stderr bytes.Buffer
		if code := run([]string{root}, &stdout, &stderr); code != 0 {
			t.Fatalf("expected skipped dirs ignored, got code %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}

		root = t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":                       "module goru\n\ngo 1.26\n",
			"internal/server/web/embed.go": "package web\n// embedded assets\n",
			"tools/gorulint/x.go":          "package main\n// tool comment\n",
		})
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{root}, &stdout, &stderr); code != 1 || strings.Count(stdout.String(), "style/no-comments") != 2 {
			t.Fatalf("expected nested web and tools sources to be linted, got code %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("usage io and parse errors exit 2", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"README.txt": "not go\n",
			"broken.go":  "package broken\nfunc (\n",
		})

		cases := [][]string{
			{"-unknown-flag"},
			{""},
			{filepath.Join(root, "does-not-exist")},
			{filepath.Join(root, "README.txt")},
			{filepath.Join(root, "broken.go")},
		}
		for _, args := range cases {
			var stdout, stderr bytes.Buffer
			code := run(args, &stdout, &stderr)
			if code != 2 {
				t.Errorf("args %v: code = %d, want 2 (stdout=%q stderr=%q)", args, code, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("args %v: expected empty stdout, got %q", args, stdout.String())
			}
			if stderr.Len() == 0 {
				t.Errorf("args %v: expected non-empty stderr", args)
			}
		}
	})
}

func TestSelfLint(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"."}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("self-lint failed with code %d:\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("self-lint produced unexpected output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}
