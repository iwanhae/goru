package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const defaultArchitectureDoc = "# Architecture\n\nLayers: server -> runtime -> {agent, store, llm, tool} -> llm.\n"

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
	if _, hasDoc := files[architectureDocName]; hasDoc {
		return
	}
	docPath := filepath.Join(root, architectureDocName)
	if err := os.WriteFile(docPath, []byte(defaultArchitectureDoc), 0o600); err != nil {
		t.Fatalf("write %s: %v", docPath, err)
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

	t.Run("server message separates runtime logic from main.go wiring", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":               "module goru\n\ngo 1.26\n",
			"internal/server/s.go": "package server\nimport (\n\t_ \"goru/internal/store\"\n\t_ \"goru/internal/agent\"\n)\n",
		})
		requireRules(t, vs, []string{"arch/layer-imports", "arch/layer-imports"})
		wantFix := "Move business logic into internal/runtime and expose it via server.Service; keep wiring in main.go"
		for i, v := range vs {
			if v.Fix != wantFix {
				t.Errorf("violation[%d].Fix = %q, want %q", i, v.Fix, wantFix)
			}
			if !strings.Contains(v.Message, "internal/server must only import internal/runtime (forbidden import") {
				t.Errorf("violation[%d].Message = %q", i, v.Message)
			}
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
			"internal/llm/dot_test.go":   "package llm\nimport . \"net/http\"\ntype ResponseWriter struct{}\nfunc g(b ResponseWriter) int { _ = b; return MethodGet }\n",
			"internal/runtime/r_test.go": "package runtime\nimport \"net/http/httptest\"\nfunc f() { _ = httptest.NewRecorder() }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("client-only allow list accepts every client-side symbol", func(t *testing.T) {
		allowed := make([]string, 0, len(allowedLLMHTTPSymbols))
		for symbol := range allowedLLMHTTPSymbols {
			allowed = append(allowed, symbol)
		}
		sort.Strings(allowed)
		src := "package llm\nimport (\n\t\"net/http\"\n\t\"time\"\n)\nvar _ = []any{"
		for _, symbol := range allowed {
			src += "http." + symbol + ", "
		}
		src += "http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace, http.StatusOK, http.StatusNetworkAuthenticationRequired}\nvar _ = http.NewRequestWithContext(nil, http.MethodGet, \"x\", http.NoBody)\nvar _ = func(r *http.Response, err error) http.Header { _ = time.Second; return r.Header }\n"
		vs := lintFixture(t, map[string]string{
			"go.mod":            "module goru\n\ngo 1.26\n",
			"internal/llm/c.go": src,
		})
		requireRules(t, vs, nil)
	})

	t.Run("llm prod rejects dot-import of net/http", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":            "module goru\n\ngo 1.26\n",
			"internal/llm/d.go": "package llm\nimport . \"net/http\"\nfunc f() *Client { _ = &Server{}; return DefaultClient }\n",
			"internal/llm/b.go": "package llm\nimport (\n\t. \"net/http\"\n\t\"net/http/httptest\"\n)\nfunc g() { _ = httptest.NewRecorder(); _ = NewServeMux() }\n",
		})
		requireRules(t, vs, []string{
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
		})
		for _, v := range vs {
			if !strings.Contains(v.Message, "must not dot-import") && !strings.Contains(v.Message, "httptest") {
				t.Errorf("unexpected message: %s", v.String())
			}
		}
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
		if len(vs) != 22 {
			t.Fatalf("got %d violations, want 22:\n%s", len(vs), formatViolations(vs))
		}
		if !strings.Contains(vs[3].Message, "forbidden symbol http.HandleFunc") {
			t.Errorf("the allow list must also reject the http.HandleFunc call the old deny-list missed: %s", vs[3].String())
		}
	})

	t.Run("llm prod bans httptest and server symbols including aliases", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":            "module goru\n\ngo 1.26\n",
			"internal/llm/a.go": "package llm\nimport (\n\t\"net/http\"\n\t\"net/http/httptest\"\n)\nfunc f(w http.ResponseWriter, h http.Handler) {\n\t_ = httptest.NewRecorder()\n\t_ = http.HandlerFunc(nil)\n\t_ = http.NewServeMux()\n\tvar _ *http.ServeMux\n\t_ = http.ListenAndServe(\":0\", h)\n\t_ = w\n}\n",
			"internal/llm/b.go": "package llm\nimport h \"net/http\"\nfunc g(w h.ResponseWriter) { _ = h.HandlerFunc(nil); _ = w }\n",
			"internal/llm/c.go": "package llm\nimport \"net/http\"\nvar _ = []any{http.MaxBytesReader, http.ResponseController{}, http.ConnState(0), http.ErrServerClosed, http.NewFileServer(http.Dir(\".\"))}\n",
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
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
			"arch/no-http-in-core",
		})
		for _, want := range []string{"h.HandlerFunc", "h.ResponseWriter", "http.MaxBytesReader", "http.ResponseController", "http.ConnState", "http.ErrServerClosed", "http.NewFileServer", "http.Dir"} {
			found := false
			for _, v := range vs {
				if strings.Contains(v.Message, "forbidden symbol "+want) {
					found = true
				}
			}
			if !found {
				t.Errorf("allow list must reject server symbol %s:\n%s", want, formatViolations(vs))
			}
		}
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

	t.Run("aliased and dot-imported store configs are rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/runtime/r.go": strings.Join([]string{
				"package runtime",
				"import st \"goru/internal/store\"",
				"type Aliased struct { Cfg *st.Config }",
				"type Nested struct { Providers map[string]st.ProviderConfig }",
			}, "\n"),
			"internal/runtime/d.go": strings.Join([]string{
				"package runtime",
				"import . \"goru/internal/store\"",
				"type Dotted struct { Config }",
				"type Embedded struct { *ProviderConfig }",
			}, "\n"),
			"internal/runtime/ok.go": "package runtime\nimport (\n\tst \"goru/internal/store\"\n\tl \"goru/internal/llm\"\n)\ntype Safe struct { Store *st.Store; Provider *l.Provider; Name string }\n",
		})
		requireRules(t, vs, []string{
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
			"security/no-apikey-json-leak",
		})
		for i, want := range []string{"internal/runtime/d.go", "internal/runtime/d.go", "internal/runtime/r.go", "internal/runtime/r.go"} {
			if !strings.HasSuffix(vs[i].File, "/"+want) || vs[i].Message != "field in internal/runtime carries a store config type whose JSON includes api_key" {
				t.Errorf("violation[%d] must be a secret-bearing field in %s, got %s", i, want, vs[i].String())
			}
		}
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

func TestNoInternalImportOutsideLayers(t *testing.T) {
	t.Run("main.go and files under internal may import internal packages", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                    "module goru\n\ngo 1.26\n",
			"main.go":                   "package main\nimport _ \"goru/internal/server\"\nfunc main() {}\n",
			"internal/server/s.go":      "package server\nimport _ \"goru/internal/runtime\"\n",
			"internal/server/s_test.go": "package server_test\nimport (\n\t\"goru/internal/server\"\n\t\"goru/internal/runtime\"\n)\nvar _ = []any{server.New, runtime.New}\n",
			"shim/other.go":             "package shim\nimport (\n\t\"goru\"\n\t\"goru/internalx/store\"\n\t\"example.com/other/internal/store\"\n)\nvar _ = []any{goru.X, internalx.X}\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("any other file importing the module internal tree is rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":             "module goru\n\ngo 1.26\n",
			"shim/shim.go":       "package shim\nimport _ \"goru/internal/store\"\n",
			"tools/gen/gen.go":   "package gen\nimport . \"goru/internal/llm\"\n",
			"helper.go":          "package main\nimport _ \"goru/internal/store\"\n",
			"main_test.go":       "package main\nimport _ \"goru/internal/store\"\n",
			"cmd/second/main.go": "package main\nimport _ \"goru/internal/store\"\nfunc main() {}\n",
			"e2e/probe.go":       "package e2e\nimport _ \"goru/internal/agent\"\n",
			"shim/two.go":        "package shim\nimport (\n\t_ \"goru/internal/store\"\n\t_ \"goru/internal/runtime\"\n)\n",
			"other/o.go":         "package other\nimport _ \"goru/internal/store\"\n",
		})
		requireRules(t, vs, []string{
			"arch/no-internal-import-outside-layers",
			"arch/no-internal-import-outside-layers",
			"arch/no-internal-import-outside-layers",
			"arch/no-internal-import-outside-layers",
			"arch/no-internal-import-outside-layers",
			"arch/no-internal-import-outside-layers",
			"arch/no-internal-import-outside-layers",
			"arch/no-internal-import-outside-layers",
			"arch/no-internal-import-outside-layers",
		})
		wantMessage := "shim/two.go imports goru/internal/store from outside the layer DAG"
		wantFix := "Only main.go and the registered internal layers may import internal packages; move the code under internal/ and register it in allowedLayerImports of tools/gorulint/rules_arch.go"
		found := false
		for _, v := range vs {
			if v.Fix != wantFix {
				t.Errorf("unexpected fix: %s", v.String())
			}
			if strings.HasSuffix(v.Message, "/"+wantMessage) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing message %q in:\n%s", wantMessage, formatViolations(vs))
		}
	})

	t.Run("custom module path", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":        "module example.com/app\n\ngo 1.26\n",
			"main.go":       "package main\nimport _ \"example.com/app/internal/runtime\"\nfunc main() {}\n",
			"pkg/p.go":      "package p\nimport _ \"example.com/app/internal/runtime\"\n",
			"internal/x.go": "package x\nimport _ \"example.com/app/internal/runtime\"\n",
		})
		requireRules(t, vs, []string{"arch/no-internal-import-outside-layers"})
		if !strings.HasSuffix(vs[0].Message, "/pkg/p.go imports example.com/app/internal/runtime from outside the layer DAG") {
			t.Errorf("unexpected message: %s", vs[0].String())
		}
	})
}

func TestNoDirectPersistence(t *testing.T) {
	t.Run("reads, other layers, tests, and main.go are unaffected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"internal/agent/prompt.go": "package agent\nimport (\n\t\"os\"\n\t\"path/filepath\"\n)\nfunc f(p string) any {\n\tinfo, _ := os.Stat(p)\n\tdata, _ := os.ReadFile(p)\n\tentries, _ := os.ReadDir(p)\n\tfh, _ := os.Open(p)\n\tdir, _ := os.UserHomeDir()\n\treturn []any{info, data, entries, fh, dir, filepath.Join(p, \"x\"), os.Stdout}\n}\n",
			"internal/agent/w_test.go": "package agent\nimport \"os\"\nfunc f() { _ = os.WriteFile(\"x\", nil, 0o600) }\n",
			"internal/agent/shadow.go": "package agent\ntype os struct{ Remove int }\nfunc f(s os) int { return s.Remove }\n",
			"internal/store/s.go":      "package store\nimport \"os\"\nfunc f() { _ = os.MkdirAll(\"x\", 0o700) }\n",
			"internal/tool/t.go":       "package tool\nimport \"os\"\nfunc f() { _ = os.Remove(\"x\") }\n",
			"internal/runtime/r.go":    "package runtime\nimport \"os\"\nfunc f() { _ = os.Rename(\"a\", \"b\") }\n",
			"main.go":                  "package main\nimport \"os\"\nfunc main() { _ = os.WriteFile(\"x\", nil, 0o600) }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("every filesystem-mutating os call in agent production files is rejected", func(t *testing.T) {
		symbols := []string{
			"Create", "CreateTemp", "OpenFile", "WriteFile", "Mkdir", "MkdirAll", "Remove", "RemoveAll",
			"Rename", "Chmod", "Chown", "Truncate", "Symlink", "Link",
		}
		src := strings.Join([]string{
			"package agent",
			"import \"os\"",
			"func f() {",
			"\t_, _ = os.Create(\"a\")",
			"\t_, _ = os.CreateTemp(\"\", \"x\")",
			"\t_, _ = os.OpenFile(\"a\", 0, 0)",
			"\t_ = os.WriteFile(\"a\", nil, 0)",
			"\t_ = os.Mkdir(\"a\", 0)",
			"\t_ = os.MkdirAll(\"a\", 0)",
			"\t_ = os.Remove(\"a\")",
			"\t_ = os.RemoveAll(\"a\")",
			"\t_ = os.Rename(\"a\", \"b\")",
			"\t_ = os.Chmod(\"a\", 0)",
			"\t_ = os.Chown(\"a\", 0, 0)",
			"\t_ = os.Truncate(\"a\", 0)",
			"\t_ = os.Symlink(\"a\", \"b\")",
			"\t_ = os.Link(\"a\", \"b\")",
			"\tvar _ = os.Remove",
			"}",
		}, "\n")
		vs := lintFixture(t, map[string]string{
			"go.mod":              "module goru\n\ngo 1.26\n",
			"internal/agent/w.go": src,
		})
		want := make([]string, len(symbols)+1)
		for i := range want {
			want[i] = "arch/no-direct-persistence"
		}
		requireRules(t, vs, want)
		for i, symbol := range symbols {
			wantMessage := fmt.Sprintf("internal/agent writes the filesystem directly through os.%s", symbol)
			if vs[i].Message != wantMessage {
				t.Errorf("violation[%d].Message = %q, want %q", i, vs[i].Message, wantMessage)
			}
			if vs[i].Fix != "Report the data through the agent callback and let internal/runtime persist it through internal/store" {
				t.Errorf("violation[%d].Fix = %q", i, vs[i].Fix)
			}
		}
		if vs[len(vs)-1].Line != 18 || vs[len(vs)-1].Message != "internal/agent writes the filesystem directly through os.Remove" {
			t.Errorf("value reference to os.Remove must be reported at its line: %s", vs[len(vs)-1].String())
		}
	})

	t.Run("aliased and dot-imported os are rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":              "module goru\n\ngo 1.26\n",
			"internal/agent/a.go": "package agent\nimport o \"os\"\nfunc f() { _, _ = o.CreateTemp(\"\", \"x\"); _ = o.Rename(\"a\", \"b\"); _, _ = o.ReadFile(\"a\") }\n",
			"internal/agent/b.go": "package agent\nimport . \"os\"\ntype holder struct{ Remove int }\nfunc f(h holder) { _ = Mkdir(\"a\", 0); _ = Chmod(\"a\", 0); _ = h.Remove; _, _ = Stat(\"a\") }\n",
		})
		requireRules(t, vs, []string{
			"arch/no-direct-persistence",
			"arch/no-direct-persistence",
			"arch/no-direct-persistence",
			"arch/no-direct-persistence",
		})
		for i, want := range []string{"os.CreateTemp", "os.Rename", "os.Mkdir", "os.Chmod"} {
			if !strings.HasSuffix(vs[i].Message, "through "+want) {
				t.Errorf("violation[%d].Message = %q, want suffix %q", i, vs[i].Message, want)
			}
		}
	})
}

func TestNoSwallowedError(t *testing.T) {
	t.Run("returned, panicking, and loop-exiting error paths pass", func(t *testing.T) {
		handled := strings.Join([]string{
			"package runtime",
			"import (",
			"\t\"errors\"",
			"\t\"fmt\"",
			"\t\"log\"",
			"\t\"os\"",
			")",
			"func returned(p string) error {",
			"\terr := load(p)",
			"\tif err != nil {",
			"\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t\treturn err",
			"\t}",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Println(err)",
			"\t\treturn fmt.Errorf(\"wrap: %w\", err)",
			"\t}",
			"\tif err != nil && !errors.Is(err, os.ErrNotExist) {",
			"\t\tlog.Print(err)",
			"\t\treturn err",
			"\t}",
			"\tif err != nil {",
			"\t\tlog.Printf(\"nested %v\", err)",
			"\t\tif p != \"\" {",
			"\t\t\treturn err",
			"\t\t}",
			"\t\treturn err",
			"\t} else {",
			"\t\tlog.Print(\"ok\")",
			"\t}",
			"\tif err != nil {",
			"\t\tlog.Printf(\"panic %v\", err)",
			"\t\tpanic(err)",
			"\t}",
			"\treturn nil",
			"}",
			"func loops(items []string) {",
			"\tfor _, item := range items {",
			"\t\tif err := load(item); err != nil {",
			"\t\t\tlog.Printf(\"skipping %s: %v\", item, err)",
			"\t\t\tcontinue",
			"\t\t}",
			"\t\tif loadErr := validate(item); loadErr != nil {",
			"\t\t\tlog.Printf(\"stopping at %s: %v\", item, loadErr)",
			"\t\t\tbreak",
			"\t\t}",
			"\t}",
			"}",
			"func gotoExit(p string) {",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Printf(\"goto %v\", err)",
			"\t\tgoto done",
			"\t}",
			"done:",
			"}",
		}, "\n")
		unrelated := strings.Join([]string{
			"package runtime",
			"import \"log\"",
			"type logger struct{}",
			"func (logger) Printf(format string, args ...any) {}",
			"func shapes(err error, node *int) {",
			"\tlog.Printf(\"plain log %v\", err)",
			"\tif err == nil {",
			"\t\tlog.Printf(\"loaded %v\", err)",
			"\t}",
			"\tif node != nil {",
			"\t\tlog.Printf(\"node %v\", node)",
			"\t}",
			"\tif err != nil {",
			"\t\tlogger{}.Printf(\"custom logger %v\", err)",
			"\t}",
			"}",
		}, "\n")
		vs := lintFixture(t, map[string]string{
			"go.mod":                     "module goru\n\ngo 1.26\n",
			"internal/runtime/a.go":      handled,
			"internal/runtime/b.go":      unrelated,
			"internal/runtime/t_test.go": "package runtime\nimport \"log\"\nfunc f(err error) { if err != nil { log.Printf(\"%v\", err) } }\n",
			"helper.go":                  "package main\nimport \"log\"\nfunc h(err error) { if err != nil { log.Printf(\"%v\", err) } }\n",
			"main.go":                    "package main\nimport \"log\"\nfunc main() { if err := prune(); err != nil { log.Printf(\"warning: %v\", err) } }\n",
			"internal/store/c_test.go":   "package store\nimport . \"log\"\nfunc f(err error) { if err != nil { Println(err) } }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("logged errors that fall through are rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/runtime/a.go": strings.Join([]string{
				"package runtime",
				"import \"log\"",
				"func load(p string) error {",
				"\terr := read(p)",
				"\tif err != nil {",
				"\t\tlog.Printf(\"read %s: %v\", p, err)",
				"\t}",
				"\treturn nil",
				"}",
			}, "\n"),
			"internal/runtime/c.go": "package runtime\nimport l \"log\"\nfunc f(err error) { if err != nil { l.Println(err) } }\n",
			"internal/runtime/d.go": "package runtime\nimport . \"log\"\nfunc f(err error) { if err != nil { Print(err) } }\n",
			"internal/runtime/e.go": strings.Join([]string{
				"package runtime",
				"import \"log\"",
				"func f(err error) {",
				"\tif err != nil {",
				"\t\tcleanup := func() error { return err }",
				"\t\t_ = cleanup",
				"\t\tlog.Printf(\"cleanup: %v\", err)",
				"\t}",
				"}",
			}, "\n"),
			"internal/runtime/g.go": strings.Join([]string{
				"package runtime",
				"import \"log\"",
				"func outer(err error) {",
				"\tcb := func() {",
				"\t\tif err != nil {",
				"\t\t\tlog.Printf(\"closure %v\", err)",
				"\t\t}",
				"\t}",
				"\tcb()",
				"}",
			}, "\n"),
			"internal/store/b.go": strings.Join([]string{
				"package store",
				"import \"log\"",
				"func (s *Store) reload() {",
				"\tif loadErr := s.refresh(); loadErr != nil {",
				"\t\tlog.Printf(\"reload: %v\", loadErr)",
				"\t}",
				"}",
			}, "\n"),
			"internal/store/h.go": strings.Join([]string{
				"package store",
				"import \"log\"",
				"func names(err, parseErr error, e error) {",
				"\tif err2 := wrap(err); err2 != nil {",
				"\t\tlog.Print(err2)",
				"\t}",
				"\tif parseErr != nil {",
				"\t\tlog.Print(parseErr)",
				"\t}",
				"\tif e != nil {",
				"\t\tlog.Print(e)",
				"\t}",
				"}",
			}, "\n"),
		})
		requireRules(t, vs, []string{
			"arch/no-swallowed-error",
			"arch/no-swallowed-error",
			"arch/no-swallowed-error",
			"arch/no-swallowed-error",
			"arch/no-swallowed-error",
			"arch/no-swallowed-error",
			"arch/no-swallowed-error",
			"arch/no-swallowed-error",
			"arch/no-swallowed-error",
		})
		wantNames := []string{"load", "f", "f", "f", "outer", "(*Store).reload", "names", "names", "names"}
		for i, want := range wantNames {
			if wantMessage := want + " logs the error without returning it"; vs[i].Message != wantMessage {
				t.Errorf("violation[%d].Message = %q, want %q (%s)", i, vs[i].Message, wantMessage, vs[i].String())
			}
			if vs[i].Fix != "Return the error to the caller; only main.go may log and continue" {
				t.Errorf("violation[%d].Fix = %q", i, vs[i].Fix)
			}
		}
		if vs[0].Line != 5 || vs[0].Col != 2 {
			t.Errorf("violation must point at the if statement, got %d:%d", vs[0].Line, vs[0].Col)
		}
	})
}

func TestArchitectureDoc(t *testing.T) {
	t.Run("99 lines pass and 100 lines fail with or without trailing newline", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			content string
			wantNil bool
		}{
			{name: "99 lines", content: strings.Repeat("line\n", 99), wantNil: true},
			{name: "99 lines no trailing newline", content: strings.TrimSuffix(strings.Repeat("line\n", 99), "\n"), wantNil: true},
			{name: "100 lines", content: strings.Repeat("line\n", 100)},
			{name: "100 lines no trailing newline", content: strings.TrimSuffix(strings.Repeat("line\n", 100), "\n")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				vs := lintFixture(t, map[string]string{
					"go.mod":            "module goru\n\ngo 1.26\n",
					"main.go":           "package main\nfunc main() {}\n",
					architectureDocName: tc.content,
				})
				if tc.wantNil {
					requireRules(t, vs, nil)
					return
				}
				requireRules(t, vs, []string{"docs/architecture-max-lines"})
				if !strings.HasSuffix(vs[0].File, "/ARCHITECTURE.md") || vs[0].Line != 100 || vs[0].Col != 1 {
					t.Errorf("violation position = %s:%d:%d, want ARCHITECTURE.md:100:1", vs[0].File, vs[0].Line, vs[0].Col)
				}
				if vs[0].Message != "ARCHITECTURE.md has 100 lines (maximum 99)" {
					t.Errorf("unexpected message: %q", vs[0].Message)
				}
				if vs[0].Fix != "Do not delete information: compress the description by stating microscopic detail at a higher level of abstraction (per-file and per-function detail becomes layer responsibilities; usage goes to README.md; fix instructions live in lint messages)" {
					t.Errorf("unexpected fix: %q", vs[0].Fix)
				}
			})
		}
	})

	t.Run("missing doc is reported once per module without any go file", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":         "module goru\n\ngo 1.26\n",
			"internal/x.txt": "not go",
		})
		if err := os.Remove(filepath.Join(root, architectureDocName)); err != nil {
			t.Fatalf("remove doc: %v", err)
		}
		vs, err := lintTargets([]string{root + "/...", filepath.Join(root, "go.mod")})
		if err != nil {
			t.Fatalf("lintTargets returned unexpected error: %v", err)
		}
		requireRules(t, vs, []string{"docs/architecture-max-lines"})
		if !strings.HasSuffix(vs[0].File, "/ARCHITECTURE.md") || vs[0].Line != 1 || vs[0].Col != 1 {
			t.Errorf("violation position = %s:%d:%d, want ARCHITECTURE.md:1:1", vs[0].File, vs[0].Line, vs[0].Col)
		}
		if vs[0].Message != "ARCHITECTURE.md is missing" {
			t.Errorf("unexpected message: %q", vs[0].Message)
		}
		if vs[0].Fix != "Add it at the repository root and describe the layers, data flow, and conventions in under 100 lines" {
			t.Errorf("unexpected fix: %q", vs[0].Fix)
		}

		nested := t.TempDir()
		writeFixture(t, nested, map[string]string{
			"go.mod":      "module goru\n\ngo 1.26\n",
			"sub/go.mod":  "module goru/sub\n\ngo 1.26\n",
			"sub/sub.txt": "not go",
		})
		if err := os.Remove(filepath.Join(nested, architectureDocName)); err != nil {
			t.Fatalf("remove doc: %v", err)
		}
		vs, err = lintTargets([]string{nested})
		if err != nil {
			t.Fatalf("lintTargets returned unexpected error: %v", err)
		}
		requireRules(t, vs, []string{"docs/architecture-max-lines", "docs/architecture-max-lines"})
		if !strings.HasSuffix(vs[0].File, "/ARCHITECTURE.md") || !strings.HasSuffix(vs[1].File, "/sub/ARCHITECTURE.md") {
			t.Errorf("each module must report its own doc, got %s and %s", vs[0].File, vs[1].File)
		}
	})

	t.Run("unreadable doc is a hard error", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{"go.mod": "module goru\n\ngo 1.26\n"})
		docPath := filepath.Join(root, architectureDocName)
		if err := os.Remove(docPath); err != nil {
			t.Fatalf("remove doc: %v", err)
		}
		if err := os.Mkdir(docPath, 0o750); err != nil {
			t.Fatalf("mkdir doc: %v", err)
		}
		_, err := lintTargets([]string{root})
		if err == nil || !strings.HasSuffix(err.Error(), "ARCHITECTURE.md: is a directory") {
			t.Fatalf("expected a hard error for an unreadable doc, got %v", err)
		}
	})
}

func TestIncompleteViolationError(t *testing.T) {
	complete := Violation{File: "z.go", Line: 9, Rule: "arch/complete", Message: "violation", Fix: "fix"}
	if err := incompleteViolationError(nil); err != nil {
		t.Fatalf("nil violations must pass, got %v", err)
	}
	if err := incompleteViolationError([]Violation{complete}); err != nil {
		t.Fatalf("complete violation must pass, got %v", err)
	}

	want := "rule arch/broken reported a.go:3 without a fix; every violation must set both Violation.Message and Violation.Fix"
	for name, broken := range map[string]Violation{
		"missing fix":     {File: "a.go", Line: 3, Rule: "arch/broken", Message: "violation"},
		"missing message": {File: "a.go", Line: 3, Rule: "arch/broken", Fix: "fix"},
	} {
		err := incompleteViolationError([]Violation{complete, broken})
		if err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
	}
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
