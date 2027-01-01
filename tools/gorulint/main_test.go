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

func repeatRule(rule string, count int) []string {
	rules := make([]string, count)
	for i := range rules {
		rules[i] = rule
	}
	return rules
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
			"internal/runtime/r.go":     "package runtime\nimport (\n\t_ \"goru/internal/agent\"\n\t_ \"goru/internal/store\"\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/tool\"\n\t_ \"goru/internal/textutil\"\n\t_ \"goru/internal/record\"\n)\n",
			"internal/agent/a.go":       "package agent\nimport (\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/tool\"\n\t_ \"goru/internal/textutil\"\n\t_ \"goru/internal/record\"\n)\n",
			"internal/store/st.go":      "package store\nimport (\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/runner\"\n\t_ \"goru/internal/record\"\n\t_ \"goru/internal/store/sub\"\n)\n",
			"internal/tool/t.go":        "package tool\nimport (\n\t_ \"goru/internal/llm\"\n\t_ \"goru/internal/textutil\"\n\t_ \"goru/internal/record\"\n)\n",
			"internal/record/r.go":      "package record\nimport _ \"time\"\n",
			"internal/textutil/t.go":    "package textutil\nimport _ \"unicode/utf8\"\n",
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
				name: "textutil imports llm",
				files: map[string]string{
					"go.mod":                 "module goru\n\ngo 1.26\n",
					"internal/textutil/t.go": "package textutil\nimport _ \"goru/internal/llm\"\n",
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
				requireRules(t, vs, repeatRule("arch/layer-imports", tc.want))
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

	t.Run("a file directly under internal and the bare internal import are rejected everywhere", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/shim.go": strings.Join([]string{
				"package internal",
				"",
				"import (",
				"\t\"net/http\"",
				"\t\"os\"",
				"",
				"\t\"goru/internal/store\"",
				")",
				"",
				"type ProviderConfig = store.ProviderConfig",
				"",
				"func Save(p string, b []byte) error { return os.WriteFile(p, b, 0o600) }",
				"func Handler() http.Handler { return http.FileServer(http.Dir(\".\")) }",
				"",
			}, "\n"),
			"internal/agent/uses_shim.go": "package agent\n\nimport \"goru/internal\"\n\nvar _ = []any{internal.ProviderConfig{}, internal.Save, internal.Handler}\n",
			"main.go":                     "package main\n\nimport _ \"goru/internal\"\n\nfunc main() {}\n",
		})
		requireRules(t, vs, []string{"arch/layer-imports", "arch/layer-imports", "arch/layer-imports"})
		wantMessages := []string{
			`internal/agent/uses_shim.go must not import "goru/internal": the root of the internal tree is not a layer`,
			"internal/shim.go sits directly under internal/ instead of inside a registered layer package",
			`main.go must not import "goru/internal": the root of the internal tree is not a layer`,
		}
		wantFixes := []string{
			"Import a registered layer package such as goru/internal/runtime instead",
			"Move the file into internal/<package>/ and register <package> in allowedLayerImports of tools/gorulint/rules_arch.go together with the layers it may import",
			"Import a registered layer package such as goru/internal/runtime instead",
		}
		for i := range vs {
			if vs[i].Message != wantMessages[i] || vs[i].Fix != wantFixes[i] {
				t.Errorf("violation[%d] = %s\nwant message %q and fix %q", i, vs[i].String(), wantMessages[i], wantFixes[i])
			}
		}
		if vs[1].Line != 1 || vs[1].Col != 1 {
			t.Errorf("the stray file must be reported at its package clause, got %d:%d", vs[1].Line, vs[1].Col)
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
		requireRules(t, vs, repeatRule("arch/no-http-in-core", 3))
		for _, v := range vs {
			if !strings.Contains(v.Message, "must not dot-import") && !strings.Contains(v.Message, "httptest") {
				t.Errorf("unexpected message: %s", v.String())
			}
		}
	})

	t.Run("llm prod rejects every net/http subpackage", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                 "module goru\n\ngo 1.26\n",
			"internal/llm/zz.go":     "package llm\n\nimport \"net/http/httputil\"\n\nvar _ *httputil.ReverseProxy\n",
			"internal/llm/pprof.go":  "package llm\n\nimport _ \"net/http/pprof\"\n",
			"internal/llm/alias.go":  "package llm\n\nimport h \"net/http/httputil\"\n\nvar _ = h.NewSingleHostReverseProxy\n",
			"internal/llm/c_test.go": "package llm\n\nimport \"net/http/httputil\"\n\nvar _ = httputil.DumpRequest\n",
		})
		requireRules(t, vs, repeatRule("arch/no-http-in-core", 3))
		for i, want := range []string{`production file in internal/llm must not import "net/http/httputil"`, `production file in internal/llm must not import "net/http/pprof"`, `production file in internal/llm must not import "net/http/httputil"`} {
			if !strings.HasPrefix(vs[i].Message, want) {
				t.Errorf("violation[%d].Message = %q, want prefix %q", i, vs[i].Message, want)
			}
			if vs[i].Fix != "Move server-side net/http subpackages such as net/http/httputil and net/http/pprof to internal/server" {
				t.Errorf("violation[%d].Fix = %q", i, vs[i].Fix)
			}
		}
		vs = lintFixture(t, map[string]string{
			"go.mod":            "module goru\n\ngo 1.26\n",
			"internal/llm/t.go": "package llm\n\nimport \"net/http/httptest\"\n\nvar _ = httptest.NewRecorder\n",
		})
		requireRules(t, vs, []string{"arch/no-http-in-core"})
		if vs[0].Message != `production file in internal/llm must not import "net/http/httptest": net/http is client-only here` || vs[0].Fix != "Keep httptest usage strictly inside *_test.go files" {
			t.Errorf("unexpected httptest diagnostic: %s", vs[0].String())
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
		wantRules := append([]string{"arch/no-direct-persistence"}, repeatRule("arch/no-http-in-core", 8)...)
		requireRules(t, vs, wantRules)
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
			"internal/llm/a.go": "package llm\nimport (\n\t\"net/http\"\n\t\"net/http/httptest\"\n)\nfunc f(w http.ResponseWriter, h http.Handler) {\n\t_ = httptest.NewRecorder()\n\t_ = http.HandlerFunc(nil)\n\t_ = http.NewServeMux()\n\tvar _ *http.ServeMux\n\tvar _ *http.Server\n\t_ = http.ListenAndServe(\":0\", h)\n\t_ = w\n}\n",
			"internal/llm/b.go": "package llm\nimport h \"net/http\"\nfunc g(w h.ResponseWriter) { _ = h.HandlerFunc(nil); _ = w }\n",
			"internal/llm/c.go": "package llm\nimport \"net/http\"\nvar _ = []any{http.MaxBytesReader, http.ResponseController{}, http.ConnState(0), http.ErrServerClosed, http.NewFileServer(http.Dir(\".\"))}\n",
		})
		requireRules(t, vs, repeatRule("arch/no-http-in-core", 16))
		for _, want := range []string{"h.HandlerFunc", "h.ResponseWriter", "http.MaxBytesReader", "http.ResponseController", "http.ConnState", "http.ErrServerClosed", "http.NewFileServer", "http.Dir", "http.Server"} {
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
		symbolFix := "If it is a client-only symbol, add it to allowedLLMHTTPSymbols in tools/gorulint/rules_arch.go; otherwise move the server-side code to internal/server"
		for _, v := range vs {
			if strings.Contains(v.Message, "forbidden symbol http.HandlerFunc") && v.Fix != symbolFix {
				t.Errorf("a forbidden symbol must name the allow list or the move in its fix, got %s", v.String())
			}
		}
	})
}

func TestNoFatalOutsideMain(t *testing.T) {
	t.Run("allowed usage", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"main.go":                  "package main\nimport (\n\t\"log\"\n\t\"os\"\n)\nfunc main() {\n\tlog.Fatal(\"a\")\n\tlog.Fatalf(\"%s\", \"b\")\n\tlog.Fatalln(\"c\")\n\tos.Exit(1)\n}\n",
			"tools/gorulint/main.go":   "package main\nimport \"os\"\nfunc main() { os.Exit(0) }\n",
			"internal/agent/a.go":      "package agent\nimport (\n\t\"log\"\n\t\"os\"\n)\nfunc f() { log.Printf(\"ok\"); _, _ = os.ReadFile(\"x\") }\n",
			"internal/agent/t_test.go": "package agent\nimport (\n\t\"testing\"\n)\nfunc TestX(t *testing.T) {\n\tt.Fatal(\"a\")\n\tt.Fatalf(\"%s\", \"b\")\n\tt.Fatalln(\"c\")\n\tcheck := func() { t.Fatalf(\"closure %s\", \"d\") }\n\t_ = check\n\tvar _ = t.Fatal\n}\nfunc BenchmarkX(b *testing.B) { b.Fatal(\"x\") }\nfunc FuzzX(f *testing.F) { f.Fatalf(\"%s\", \"x\") }\nfunc helper(tb testing.TB) { tb.Fatalf(\"%s\", \"x\") }\n",
			"e2e/helper.go":            "//go:build e2e\n\npackage e2e\nimport \"testing\"\nfunc check(t *testing.T) bool {\n\tt.Fatalf(\"failed %s\", \"x\")\n\treturn true\n}\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("TestMain may exit from a test file", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"internal/agent/a_test.go": "package agent\nimport (\n\t\"log\"\n\t\"os\"\n\t\"testing\"\n)\nfunc TestMain(m *testing.M) {\n\tlog.New(os.Stderr, \"\", 0).Fatalf(\"setup failed: %v\", m)\n\tos.Exit(m.Run())\n}\nfunc TestX(t *testing.T) { _ = t }\n",
			"internal/agent/b_test.go": "package agent\nimport \"os\"\nfunc TestY(t *testing.T) { os.Exit(1) }\n",
		})
		requireRules(t, vs, []string{"arch/no-fatal-outside-main"})
		if !strings.Contains(vs[0].File, "b_test.go") {
			t.Fatalf("only os.Exit outside TestMain must be reported, got %s", vs[0].String())
		}
	})

	t.Run("test handles are exempt only in test-only files and only as parameters, receivers, or their fields", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/agent/h_test.go": strings.Join([]string{
				"package agent",
				"import \"testing\"",
				"type harness struct{ t *testing.T; b *testing.B }",
				"func (h *harness) fail() { h.t.Fatalf(\"%s\", \"receiver\") }",
				"func check(h harness) { h.t.Fatal(\"parameter\"); h.b.Fatalf(\"%s\", \"field\") }",
				"func TestX(t *testing.T, b *testing.B) {",
				"\tcheck(harness{t: t, b: b})",
				"\tnew(harness).fail()",
				"\th := harness{t: t}",
				"\tif false {",
				"\t\th.t.Fatalf(\"local %s\", \"variable\")",
				"\t}",
				"}",
			}, "\n"),
			"internal/agent/prod.go": "package agent\nimport \"testing\"\nfunc prodHelper(t *testing.T) { t.Fatalf(\"%s\", \"production\") }\n",
			"internal/agent/fake.go": "package agent\nimport \"testing\"\ntype fakeT struct{}\nfunc (fakeT) Fatalf(string, ...any) {}\nfunc helper(t fakeT) { t.Fatalf(\"%s\", \"not a testing handle\") }\n",
		})
		requireRules(t, vs, repeatRule("arch/no-fatal-outside-main", 3))
		for i, want := range []string{
			"forbidden use of t.Fatalf outside a package main main.go entrypoint",
			"forbidden use of h.t.Fatalf outside a package main main.go entrypoint",
			"forbidden use of t.Fatalf outside a package main main.go entrypoint",
		} {
			if vs[i].Message != want {
				t.Errorf("violation[%d].Message = %q, want %q (%s)", i, vs[i].Message, want, vs[i].String())
			}
		}
	})

	t.Run("forbidden usage outside package main main.go", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                          "module goru\n\ngo 1.26\n",
			"internal/llm/a.go":               "package llm\nimport (\n\t\"log\"\n\t\"os\"\n)\nfunc f() {\n\tlog.Fatal(\"a\")\n\tlog.Fatalf(\"%s\", \"b\")\n\tlog.Fatalln(\"c\")\n\tos.Exit(1)\n\tfn := os.Exit\n\t_ = fn\n}\n",
			"internal/server/s_test.go":       "package server\nimport (\n\t\"log\"\n\t\"os\"\n)\nfunc f() { os.Exit(1); log.Fatal(\"x\") }\n",
			"helper.go":                       "package main\nimport \"os\"\nfunc h() { os.Exit(1) }\n",
			"internal/runtime/nested/main.go": "package nested\nimport \"log\"\nfunc f() { log.Fatalf(\"boom\") }\n",
			"internal/store/alias.go":         "package store\nimport (\n\tl \"log\"\n\to \"os\"\n)\nfunc f() { l.Fatalf(\"x\"); o.Exit(2) }\n",
		})
		requireRules(t, vs, repeatRule("arch/no-fatal-outside-main", 11))
		for i, want := range []string{
			"forbidden use of os.Exit outside a package main main.go entrypoint",
			"forbidden use of log.Fatal outside a package main main.go entrypoint",
			"forbidden use of log.Fatalf outside a package main main.go entrypoint",
			"forbidden use of log.Fatalln outside a package main main.go entrypoint",
			"forbidden use of os.Exit outside a package main main.go entrypoint",
			"forbidden use of os.Exit outside a package main main.go entrypoint",
			"forbidden use of log.Fatalf outside a package main main.go entrypoint",
			"forbidden use of os.Exit outside a package main main.go entrypoint",
			"forbidden use of log.Fatal outside a package main main.go entrypoint",
			"forbidden use of l.Fatalf outside a package main main.go entrypoint",
			"forbidden use of os.Exit outside a package main main.go entrypoint",
		} {
			if vs[i].Message != want {
				t.Errorf("violation[%d].Message = %q, want %q (%s)", i, vs[i].Message, want, vs[i].String())
			}
		}
	})

	t.Run("logger instances, embedded loggers, and custom Fatal methods are rejected on any receiver", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/runtime/r.go": strings.Join([]string{
				"package runtime",
				"import (",
				"\t\"log\"",
				"\t\"os\"",
				")",
				"type service struct{ *log.Logger }",
				"func (s *service) stop() {",
				"\ts.Fatal(\"x\")",
				"\ts.Logger.Fatalf(\"%s\", \"y\")",
				"\ts.Fatalln(\"z\")",
				"}",
				"func f() {",
				"\tlg := log.New(os.Stderr, \"\", 0)",
				"\tlg.Fatal(\"a\")",
				"\tlg.Fatalf(\"%s\", \"b\")",
				"\tlg.Fatalln(\"c\")",
				"\tlog.Default().Fatal(\"d\")",
				"\tlog.Default().Fatalln(\"e\")",
				"\thandler := lg.Fatal",
				"\t_ = handler",
				"}",
			}, "\n"),
			"internal/runtime/custom.go": "package runtime\ntype logger struct{}\nfunc (logger) Fatal() {}\nfunc f() { logger{}.Fatal() }\n",
		})
		requireRules(t, vs, repeatRule("arch/no-fatal-outside-main", 10))
		wantSymbols := []string{"logger{}.Fatal", "s.Fatal", "s.Logger.Fatalf", "s.Fatalln", "lg.Fatal", "lg.Fatalf", "lg.Fatalln", "log.Default().Fatal", "log.Default().Fatalln", "lg.Fatal"}
		for i, symbol := range wantSymbols {
			if wantMessage := fmt.Sprintf("forbidden use of %s outside a package main main.go entrypoint", symbol); vs[i].Message != wantMessage {
				t.Errorf("violation[%d].Message = %q, want %q (%s)", i, vs[i].Message, wantMessage, vs[i].String())
			}
			if vs[i].Fix != "Return an error to the caller instead of terminating the process directly; handle fatal errors in main.go" {
				t.Errorf("violation[%d].Fix = %q", i, vs[i].Fix)
			}
		}
	})

	t.Run("dot imports and syscall.Exit are rejected under the real package name", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                 "module goru\n\ngo 1.26\n",
			"main.go":                "package main\n\nimport \"syscall\"\n\nfunc main() { syscall.Exit(0) }\n",
			"internal/llm/alias.go":  "package llm\n\nimport sys \"syscall\"\n\nfunc f() { sys.Exit(2) }\n",
			"internal/llm/d_test.go": "package llm\n\nimport (\n\t. \"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { Exit(m.Run()) }\n\nfunc TestX(t *testing.T) { Exit(1) }\n",
			"internal/llm/dot.go":    "package llm\n\nimport (\n\t. \"log\"\n\t. \"os\"\n)\n\nfunc f() {\n\tFatal(\"a\")\n\tFatalf(\"%s\", \"b\")\n\tFatalln(\"c\")\n\tExit(1)\n}\n",
			"internal/llm/shadow.go": "package llm\n\ntype syscall struct{ Exit int }\n\nfunc f(s syscall) int { return s.Exit }\n",
			"internal/llm/sys.go":    "package llm\n\nimport \"syscall\"\n\nfunc f() { syscall.Exit(1) }\n\nvar _ = syscall.Exit\n",
		})
		requireRules(t, vs, repeatRule("arch/no-fatal-outside-main", 8))
		wantMessages := []string{
			"forbidden use of syscall.Exit outside a package main main.go entrypoint",
			"forbidden use of os.Exit outside a package main main.go entrypoint",
			"forbidden use of log.Fatal outside a package main main.go entrypoint",
			"forbidden use of log.Fatalf outside a package main main.go entrypoint",
			"forbidden use of log.Fatalln outside a package main main.go entrypoint",
			"forbidden use of os.Exit outside a package main main.go entrypoint",
			"forbidden use of syscall.Exit outside a package main main.go entrypoint",
			"forbidden use of syscall.Exit outside a package main main.go entrypoint",
		}
		for i := range vs {
			if vs[i].Message != wantMessages[i] {
				t.Errorf("violation[%d].Message = %q, want %q (%s)", i, vs[i].Message, wantMessages[i], vs[i].String())
			}
		}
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
		requireRules(t, vs, repeatRule("arch/no-init-func", 4))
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

	t.Run("malformed or empty module directive fails closed", func(t *testing.T) {
		cases := []struct {
			name    string
			content string
		}{
			{name: "missing directive", content: "go 1.26\n"},
			{name: "empty directive", content: "module\n\ngo 1.26\n"},
			{name: "empty quoted path", content: "module \"\"\n\ngo 1.26\n"},
			{name: "block syntax", content: "module (\n\tgoru\n)\n"},
			{name: "extra trailing text", content: "module goru extra\n\ngo 1.26\n"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				writeFixture(t, root, map[string]string{
					"go.mod":  tc.content,
					"main.go": "package main\n\nfunc main() {}\n",
				})
				for _, target := range []string{root, filepath.Join(root, "go.mod")} {
					if _, err := lintTargets([]string{target}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "module") {
						t.Fatalf("target %q: expected a malformed go.mod module directive to fail explicitly, got %v", target, err)
					}
				}
			})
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
		requireRules(t, vs, repeatRule("arch/zero-external-deps", 5))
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
			"internal/runtime/d.go": "package runtime\nimport . \"goru/internal/store\"\ntype Holder struct { Store *Store; Names []string }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("safe api key envelope types are allowed", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/runtime/r.go": strings.Join([]string{
				"package runtime",
				"type ApiKeyView struct { Configured bool `json:\"configured\"` }",
				"type SecretWrite struct { action string; value string }",
				"type ProviderSettings struct { APIKey ApiKeyView `json:\"api_key\"` }",
				"type ProviderCreateRequest struct { APIKey *SecretWrite `json:\"api_key,omitempty\"` }",
			}, "\n"),
			"internal/server/s.go": strings.Join([]string{
				"package server",
				"import rt \"goru/internal/runtime\"",
				"type View struct { APIKey rt.ApiKeyView `json:\"api_key\"` }",
				"type Req struct { APIKey *rt.SecretWrite `json:\"api_key\"` }",
			}, "\n"),
		})
		requireRules(t, vs, nil)
	})

	t.Run("unsafe api key envelope shapes are rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/runtime/bad.go": strings.Join([]string{
				"package runtime",
				"type ApiKeyView struct { Configured bool `json:\"configured\"` }",
				"type SecretWrite struct { action string }",
				"type WrongValue struct { APIKey string `json:\"api_key\"` }",
				"type WrongPtr struct { APIKey *ApiKeyView `json:\"api_key\"` }",
				"type WrongSecret struct { APIKey SecretWrite `json:\"api_key\"` }",
				"type Untagged struct { APIKey ApiKeyView }",
				"type Renamed struct { APIKey ApiKeyView `json:\"key\"` }",
				"func f() { _ = map[string]any{\"api_key\": ApiKeyView{}} }",
			}, "\n"),
			"internal/server/bad.go": strings.Join([]string{
				"package server",
				"import (",
				"\trt \"goru/internal/runtime\"",
				"\tother \"image\"",
				")",
				"type WrongValue struct { APIKey string `json:\"api_key\"` }",
				"type WrongPtr struct { APIKey *rt.ApiKeyView `json:\"api_key\"` }",
				"type WrongSecret struct { APIKey rt.SecretWrite `json:\"api_key\"` }",
				"type WrongPkg struct { APIKey other.ApiKeyView `json:\"api_key\"` }",
				"var _ = map[string]any{\"api_key\": rt.ApiKeyView{}}",
			}, "\n"),
		})
		requireRules(t, vs, repeatRule("security/no-apikey-json-leak", 11))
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
		requireRules(t, vs, repeatRule("security/no-apikey-json-leak", 10))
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
		requireRules(t, vs, repeatRule("security/no-apikey-json-leak", 9))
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
		requireRules(t, vs, repeatRule("security/no-apikey-json-leak", 4))
		for i, want := range []string{"internal/runtime/d.go", "internal/runtime/d.go", "internal/runtime/r.go", "internal/runtime/r.go"} {
			if !strings.HasSuffix(vs[i].File, "/"+want) || vs[i].Message != "field in internal/runtime carries a store config type whose JSON includes api_key" {
				t.Errorf("violation[%d] must be a secret-bearing field in %s, got %s", i, want, vs[i].String())
			}
		}
	})

	t.Run("local aliases of secret-bearing store types are rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/runtime/alias.go": strings.Join([]string{
				"package runtime",
				"",
				"import \"goru/internal/store\"",
				"",
				"type providerSettings = store.ProviderConfig",
				"type providerConfig = store.Config",
				"type settings providerSettings",
				"type wrapper struct{ providerConfig }",
				"type pair struct{ Left, Right *settings }",
				"",
				"type Snapshot struct {",
				"\tProviders []providerSettings `json:\"providers\"`",
				"\tCfg providerConfig",
				"\tS settings",
				"\tW wrapper",
				"\tP pair",
				"}",
				"",
				"type Safe struct {",
				"\tName string",
				"\tOther safeLocal",
				"}",
				"",
				"type safeLocal struct{ Name string }",
				"type cycleA cycleB",
				"type cycleB cycleA",
			}, "\n"),
			"internal/runtime/d.go": strings.Join([]string{
				"package runtime",
				"",
				"import . \"goru/internal/store\"",
				"",
				"type dotted = ProviderConfig",
				"",
				"type Holder struct {",
				"\tValue dotted",
				"}",
			}, "\n"),
		})
		requireRules(t, vs, repeatRule("security/no-apikey-json-leak", 8))
		wantPositions := []struct {
			file string
			line int
		}{
			{"internal/runtime/alias.go", 8},
			{"internal/runtime/alias.go", 9},
			{"internal/runtime/alias.go", 12},
			{"internal/runtime/alias.go", 13},
			{"internal/runtime/alias.go", 14},
			{"internal/runtime/alias.go", 15},
			{"internal/runtime/alias.go", 16},
			{"internal/runtime/d.go", 8},
		}
		for i, want := range wantPositions {
			if !strings.HasSuffix(vs[i].File, "/"+want.file) || vs[i].Line != want.line || vs[i].Message != "field in internal/runtime carries a store config type whose JSON includes api_key" {
				t.Errorf("violation[%d] must be the secret-bearing field at %s:%d, got %s", i, want.file, want.line, vs[i].String())
			}
		}
	})

	t.Run("aliases resolve across the package, generics instantiate, and names match by substring", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/runtime/a.go": strings.Join([]string{
				"package runtime",
				"import \"goru/internal/store\"",
				"type providerView struct{ Conf store.ProviderConfig }",
				"type plain struct{ Name string }",
			}, "\n"),
			"internal/runtime/b.go": strings.Join([]string{
				"package runtime",
				"type wrapper struct{ P providerView; N plain }",
				"func keep(providerView) {}",
			}, "\n"),
			"internal/runtime/g.go": strings.Join([]string{
				"package runtime",
				"import st \"goru/internal/store\"",
				"type box[T any] struct{ Inner T }",
				"type pair[K, V any] struct{ Key K; Value V }",
				"type boxed = box[st.ProviderConfig]",
				"type holder struct {",
				"\tB boxed",
				"\tP pair[string, st.Config]",
				"\tS box[string]",
				"}",
				"type secretBox[T any] struct {",
				"\tConf st.ProviderConfig",
				"\tTag  T",
				"}",
				"type secretPair[K, V any] struct {",
				"\tConf st.Config",
				"\tKey  K",
				"\tVal  V",
				"}",
				"type genericHolder struct {",
				"\tOne secretBox[string]",
				"\tTwo secretPair[string, int]",
				"}",
			}, "\n"),
			"internal/server/c.go": "package server\ntype Resp struct{ ProviderAPIKey string `json:\"provider_api_key\"` }\n",
			"internal/server/d.go": "package server\ntype Resp2 struct{ ProviderAPIKey string }\ntype Resp3 struct{ Key string `json:\"key\"` }\nvar _ = map[string]any{\"provider_api_key\": \"x\", \"OpenAIKey\": \"y\"}\n",
		})
		requireRules(t, vs, repeatRule("security/no-apikey-json-leak", 11))
		carriesStoreConfig := "field in internal/runtime carries a store config type whose JSON includes api_key"
		wantPositions := []struct {
			file    string
			line    int
			message string
		}{
			{"internal/runtime/a.go", 3, carriesStoreConfig},
			{"internal/runtime/b.go", 2, carriesStoreConfig},
			{"internal/runtime/g.go", 7, carriesStoreConfig},
			{"internal/runtime/g.go", 8, carriesStoreConfig},
			{"internal/runtime/g.go", 12, carriesStoreConfig},
			{"internal/runtime/g.go", 16, carriesStoreConfig},
			{"internal/runtime/g.go", 21, carriesStoreConfig},
			{"internal/runtime/g.go", 22, carriesStoreConfig},
			{"internal/server/c.go", 2, `struct JSON tag "provider_api_key" in internal/server exposes api_key`},
			{"internal/server/d.go", 2, `field "ProviderAPIKey" in internal/server serialises an API key under its own or a renamed JSON name`},
			{"internal/server/d.go", 4, `map literal key "provider_api_key" in internal/server risks leaking api_key in API responses`},
		}
		for i, want := range wantPositions {
			if !strings.HasSuffix(vs[i].File, "/"+want.file) || vs[i].Line != want.line || vs[i].Message != want.message {
				t.Errorf("violation[%d] = %s, want %q at %s:%d", i, vs[i].String(), want.message, want.file, want.line)
			}
		}
	})

	t.Run("malformed struct tags are reported instead of skipped", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/server/s.go": strings.Join([]string{
				"package server",
				"type Unterminated struct { K string `json:\"api_key` }",
				"type GarbageFirst struct { K string `foo:bar json:\"api_key\"` }",
				"type Unquoted struct { K string `json:api_key` }",
				"type WellFormed struct { K string `yaml:\"k\" xml:\"l\"`; L string `json:\"name\"` }",
				"type Trailing struct { K string `json:\"api_key\" trailing` }",
			}, "\n"),
		})
		requireRules(t, vs, repeatRule("security/no-apikey-json-leak", 4))
		for i, want := range []string{
			"struct tag `json:\"api_key` in internal/server is malformed, so its json name cannot be verified",
			"struct tag `foo:bar json:\"api_key\"` in internal/server is malformed, so its json name cannot be verified",
			"struct tag `json:api_key` in internal/server is malformed, so its json name cannot be verified",
			"struct JSON tag \"api_key\" in internal/server exposes api_key",
		} {
			if vs[i].Message != want {
				t.Errorf("violation[%d].Message = %q, want %q (%s)", i, vs[i].Message, want, vs[i].String())
			}
		}
		if vs[0].Fix != "Write the struct tag as key:\"value\" pairs such as `json:\"-\"` so the lint can verify that it does not expose api_key" {
			t.Errorf("violation[0].Fix = %q", vs[0].Fix)
		}
	})

	t.Run("function-result, channel, and function-local store config shapes are rejected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"internal/runtime/shapes.go": strings.Join([]string{
				"package runtime",
				"import \"goru/internal/store\"",
				"type factory func(string, store.ProviderConfig) store.Config",
				"type Holder struct {",
				"\tFn   func() store.Config",
				"\tCh   chan store.ProviderConfig",
				"\tCfg  factory",
				"\tSink func(store.Config)",
				"\tPipe chan<- int",
				"}",
			}, "\n"),
			"internal/runtime/local.go": strings.Join([]string{
				"package runtime",
				"import \"goru/internal/store\"",
				"func view(cfg store.Config) any {",
				"\ttype ProviderDTO store.ProviderConfig",
				"\ttype S struct { Provider ProviderDTO `json:\"provider\"`; Plain store.Store }",
				"\treturn S{Provider: cfg.Providers[\"x\"]}",
				"}",
			}, "\n"),
		})
		requireRules(t, vs, repeatRule("security/no-apikey-json-leak", 4))
		for i, want := range []struct {
			file string
			line int
		}{{"internal/runtime/local.go", 5}, {"internal/runtime/shapes.go", 5}, {"internal/runtime/shapes.go", 6}, {"internal/runtime/shapes.go", 7}} {
			if !strings.HasSuffix(vs[i].File, "/"+want.file) || vs[i].Line != want.line || vs[i].Message != "field in internal/runtime carries a store config type whose JSON includes api_key" {
				t.Errorf("violation[%d] must be the secret-bearing field at %s:%d, got %s", i, want.file, want.line, vs[i].String())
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
		{name: "crlf line endings", src: "a\r\nb\r\n", want: 2},
		{name: "cr line endings", src: "a\rb\rc", want: 3},
		{name: "mixed line endings", src: "a\r\nb\rc\nd", want: 4},
		{name: "carriage returns inside a raw string are lines", src: "var s = `" + strings.Repeat("x\r", 700) + "`\n", want: 701},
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
			"exact_crlf.go": strings.ReplaceAll(makeLines(600, true), "\n", "\r\n"),
			"large_test.go": makeLines(650, true),
		})
		requireRules(t, vs, nil)
	})

	t.Run("non-test files exceeding 600 lines fail", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":       "module goru\n\ngo 1.26\n",
			"over_nl.go":   makeLines(601, true),
			"over_nonl.go": makeLines(601, false),
			"over_crlf.go": strings.ReplaceAll(makeLines(601, true), "\n", "\r\n"),
		})
		requireRules(t, vs, repeatRule("arch/max-file-lines", 3))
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
				"//go:embed\ta.go",
				"var embeddedTab string",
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
		requireRules(t, vs, repeatRule("style/no-comments", 15))
	})

	t.Run("unknown directive names the allowed toolchain directives", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"a.go":   "package a\n\n//go:generate echo hi\n//go:note this is prose\nconst X = 1\n",
		})
		requireRules(t, vs, []string{"style/no-comments"})
		if vs[0].Message != "unknown //go: directive; only //go:build, //go:debug, //go:embed, //go:generate are toolchain directives, everything else is a comment" {
			t.Errorf("unexpected message: %s", vs[0].String())
		}
		if vs[0].Fix != "Remove this comment and express intent via clear naming and structure" {
			t.Errorf("unexpected fix: %s", vs[0].String())
		}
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
		requireRules(t, vs, repeatRule("arch/no-internal-import-outside-layers", 9))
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
		requireRules(t, vs, []string{"arch/layer-imports", "arch/no-internal-import-outside-layers"})
		if vs[0].Message != "internal/x.go sits directly under internal/ instead of inside a registered layer package" {
			t.Errorf("unexpected message: %s", vs[0].String())
		}
		if !strings.HasSuffix(vs[1].Message, "/pkg/p.go imports example.com/app/internal/runtime from outside the layer DAG") {
			t.Errorf("unexpected message: %s", vs[1].String())
		}
	})
}

func TestNoDirectPersistence(t *testing.T) {
	t.Run("the four read-only os members, other layers, tests, and main.go are unaffected", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"internal/agent/prompt.go": "package agent\nimport (\n\t\"os\"\n\t\"path/filepath\"\n)\nfunc instruction(home string) (string, bool) {\n\tinfo, err := os.Stat(filepath.Join(home, \"SYSTEM.md\"))\n\tif err != nil || info.IsDir() {\n\t\treturn \"\", false\n\t}\n\tf, err := os.Open(info.Name())\n\tif err != nil {\n\t\treturn \"\", false\n\t}\n\t_ = f.Close()\n\tdata, err := os.ReadFile(info.Name())\n\tif err != nil {\n\t\treturn \"\", false\n\t}\n\treturn string(data), true\n}\nvar _, _ = os.Stat, os.UserHomeDir\n",
			"internal/agent/w_test.go": "package agent\nimport (\n\t\"os\"\n\t\"os/exec\"\n)\nfunc f() { _ = os.WriteFile(\"x\", nil, 0o600); _, _ = os.Open(\"x\"); c, _ := exec.Command(\"sh\").Output(); _ = c }\n",
			"internal/agent/shadow.go": "package agent\ntype os struct{ Remove int }\nfunc f(s os) int { return s.Remove }\n",
			"internal/store/s.go":      "package store\nimport \"os\"\nfunc f() { _ = os.MkdirAll(\"x\", 0o700) }\n",
			"internal/tool/t.go":       "package tool\nimport \"os\"\nfunc f() { _ = os.Remove(\"x\") }\n",
			"internal/runtime/r.go":    "package runtime\nimport \"os\"\nfunc f() { _ = os.Rename(\"a\", \"b\") }\n",
			"main.go":                  "package main\nimport \"os\"\nfunc main() { _ = os.WriteFile(\"x\", nil, 0o600) }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("every read-only os member is accepted in agent production files", func(t *testing.T) {
		members := make([]string, 0, len(readOnlyOSMembers))
		for symbol := range readOnlyOSMembers {
			members = append(members, symbol)
		}
		sort.Strings(members)
		if strings.Join(members, ",") != "Open,ReadFile,Stat,UserHomeDir" {
			t.Fatalf("the agent allow list must stay exactly the four members internal/agent uses, got %v", members)
		}

		lines := []string{
			"package agent",
			"import (",
			"\t\"os\"",
			"\to \"os\"",
			")",
			"func reads(p string) {",
		}
		for _, symbol := range members {
			lines = append(lines, "\tvar _ = os."+symbol)
			lines = append(lines, "\tvar _ o."+symbol)
		}
		lines = append(lines, "}")

		vs := lintFixture(t, map[string]string{
			"go.mod":              "module goru\n\ngo 1.26\n",
			"internal/agent/r.go": strings.Join(lines, "\n"),
		})
		requireRules(t, vs, nil)
	})

	t.Run("every other os member in agent production files is rejected", func(t *testing.T) {
		denied := []string{"Chmod", "CopyFS", "Create", "CreateTemp", "DirFS", "File", "Getenv", "IsNotExist", "Lchown", "MkdirAll", "MkdirTemp", "O_WRONLY", "OpenFile", "OpenInRoot", "OpenRoot", "ReadDir", "Remove", "RemoveAll", "Rename", "Root", "Setenv", "Stderr", "Stdin", "Stdout", "Symlink", "WriteFile"}
		lines := []string{"package agent", "", "import \"os\"", "", "func writes(name string) error {"}
		for _, symbol := range denied {
			if symbol == "File" || symbol == "Root" {
				lines = append(lines, "\tvar _ os."+symbol)
				continue
			}
			lines = append(lines, "\t_ = os."+symbol)
		}
		lines = append(lines, "\treturn nil", "}")

		vs := lintFixture(t, map[string]string{
			"go.mod":              "module goru\n\ngo 1.26\n",
			"internal/agent/w.go": strings.Join(lines, "\n"),
		})
		requireRules(t, vs, repeatRule("arch/no-direct-persistence", len(denied)))
		for i, symbol := range denied {
			if wantMessage := fmt.Sprintf("internal/agent uses os.%s, which is not in the read-only os allow list", symbol); vs[i].Message != wantMessage || vs[i].Line != 6+i {
				t.Errorf("violation[%d] = %s, want %q at line %d", i, vs[i].String(), wantMessage, 6+i)
			}
			if vs[i].Fix != "Keep internal/agent free of filesystem, environment, and process side effects: report data through the agent callback so internal/runtime persists it through internal/store; extend readOnlyOSMembers in tools/gorulint/rules_persistence.go only with pure reads" {
				t.Errorf("violation[%d].Fix = %q", i, vs[i].Fix)
			}
		}
	})

	t.Run("aliased os is checked and a dot-imported os is rejected outright", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"internal/agent/a.go":      "package agent\nimport o \"os\"\nfunc f() { _, _ = o.CreateTemp(\"\", \"x\"); _ = o.Rename(\"a\", \"b\"); _, _ = o.ReadFile(\"a\") }\n",
			"internal/agent/b.go":      "package agent\nimport . \"os\"\nfunc f(h holder) { _ = Mkdir(\"a\", 0); _ = h.Remove; _, _ = Stat(\"a\") }\ntype holder struct{ Remove int }\n",
			"internal/agent/c_test.go": "package agent\nimport . \"os\"\nfunc TestX(t *testing.T) { _ = Mkdir(t.TempDir(), 0) }\n",
		})
		requireRules(t, vs, repeatRule("arch/no-direct-persistence", 3))
		for i, want := range []string{"os.CreateTemp", "os.Rename"} {
			if wantMessage := fmt.Sprintf("internal/agent uses %s, which is not in the read-only os allow list", want); vs[i].Message != wantMessage {
				t.Errorf("violation[%d].Message = %q, want %q", i, vs[i].Message, wantMessage)
			}
		}
		if vs[2].Line != 2 || vs[2].Col != 8 || vs[2].Message != `internal/agent must not dot-import "os" because bare names bypass the read-only allow list` || vs[2].Fix != "Import os under its package name so every os member stays visible to the read-only allow list" {
			t.Errorf("the dot import must be reported at its import spec, got %s", vs[2].String())
		}
	})

	t.Run("a file handle or root type cannot even be named in the agent", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":              "module goru\n\ngo 1.26\n",
			"internal/agent/w.go": "package agent\n\nimport \"os\"\n\nfunc size(f *os.File) int64 { info, _ := f.Stat(); _ = f.Close(); return info.Size() }\n\nfunc names(r *os.Root) ([]string, error) { return r.ReadDir(1) }\n",
		})
		requireRules(t, vs, repeatRule("arch/no-direct-persistence", 2))
		for i, want := range []string{"internal/agent uses os.File, which is not in the read-only os allow list", "internal/agent uses os.Root, which is not in the read-only os allow list"} {
			if vs[i].Message != want {
				t.Errorf("violation[%d].Message = %q, want %q", i, vs[i].Message, want)
			}
		}
	})

	t.Run("io/ioutil, net, os/exec, and syscall imports including subpackages are rejected in agent production files only", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                   "module goru\n\ngo 1.26\n",
			"internal/agent/s.go":      "package agent\n\nimport (\n\tsh \"os/exec\"\n\tsys \"syscall\"\n)\n\nfunc run(path, script string) error {\n\tfd, _ := sys.Open(path, sys.O_WRONLY|sys.O_CREAT, 0o644)\n\t_, _ = sys.Write(fd, nil)\n\treturn sh.Command(\"sh\", \"-c\", script).Run()\n}\n",
			"internal/agent/t.go":      "package agent\n\nimport _ \"syscall\"\n",
			"internal/agent/net.go":    "package agent\n\nimport \"net\"\n\nfunc dial(addr string) error {\n\tconn, err := net.Dial(\"tcp\", addr)\n\tif err != nil {\n\t\treturn err\n\t}\n\treturn conn.Close()\n}\n",
			"internal/agent/rpc.go":    "package agent\n\nimport _ \"net/rpc\"\n",
			"internal/agent/smtp.go":   "package agent\n\nimport _ \"net/smtp\"\n",
			"internal/agent/js.go":     "package agent\n\nimport _ \"syscall/js\"\n",
			"internal/agent/legacy.go": "package agent\n\nimport \"io/ioutil\"\n\nfunc save(p string, b []byte) error { return ioutil.WriteFile(p, b, 0o600) }\n",
			"internal/agent/e_test.go": "package agent\n\nimport \"os/exec\"\n\nfunc TestX(t *testing.T) { _, _ = exec.Command(\"true\").Output() }\n",
			"internal/tool/t.go":       "package tool\n\nimport \"os/exec\"\n\nfunc f() error { return exec.Command(\"sh\").Run() }\n",
		})
		requireRules(t, vs, repeatRule("arch/no-direct-persistence", 8))
		wantFix := "Keep internal/agent free of filesystem, network, environment, and process side effects: report data through the agent callback so internal/runtime persists it through internal/store, reach the network through internal/llm, and run subprocesses or syscalls through the tool registry in internal/tool"
		for i, want := range []struct {
			file    string
			line    int
			message string
		}{
			{"internal/agent/js.go", 3, `internal/agent imports "syscall/js", which reaches filesystem, network, environment, or process state outside the read-only os allow list`},
			{"internal/agent/legacy.go", 3, `internal/agent imports "io/ioutil", which reaches filesystem, network, environment, or process state outside the read-only os allow list`},
			{"internal/agent/net.go", 3, `internal/agent imports "net", which reaches filesystem, network, environment, or process state outside the read-only os allow list`},
			{"internal/agent/rpc.go", 3, `internal/agent imports "net/rpc", which reaches filesystem, network, environment, or process state outside the read-only os allow list`},
			{"internal/agent/s.go", 4, `internal/agent imports "os/exec", which reaches filesystem, network, environment, or process state outside the read-only os allow list`},
			{"internal/agent/s.go", 5, `internal/agent imports "syscall", which reaches filesystem, network, environment, or process state outside the read-only os allow list`},
			{"internal/agent/smtp.go", 3, `internal/agent imports "net/smtp", which reaches filesystem, network, environment, or process state outside the read-only os allow list`},
			{"internal/agent/t.go", 3, `internal/agent imports "syscall", which reaches filesystem, network, environment, or process state outside the read-only os allow list`},
		} {
			if !strings.HasSuffix(vs[i].File, "/"+want.file) || vs[i].Line != want.line || vs[i].Message != want.message || vs[i].Fix != wantFix {
				t.Errorf("violation[%d] = %s, want %q at %s:%d", i, vs[i].String(), want.message, want.file, want.line)
			}
		}
	})
}

func TestToolDecodeArgs(t *testing.T) {
	t.Run("tool.go, tests, and other packages may decode JSON directly", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                     "module goru\n\ngo 1.26\n",
			"internal/tool/tool.go":      "package tool\nimport (\n\t\"bytes\"\n\t\"encoding/json\"\n)\nfunc decode(raw json.RawMessage, dst any) error {\n\t_ = json.Unmarshal(raw, dst)\n\treturn json.NewDecoder(bytes.NewReader(raw)).Decode(dst)\n}\n",
			"internal/tool/read.go":      "package tool\nimport \"encoding/json\"\nfunc readArgs(raw json.RawMessage) json.RawMessage { return raw }\n",
			"internal/tool/read_test.go": "package tool\nimport \"encoding/json\"\nfunc raw() { var v any; _ = json.Unmarshal([]byte(\"{}\"), &v) }\n",
			"internal/server/s.go":       "package server\nimport \"encoding/json\"\nfunc f() { var v any; _ = json.Unmarshal([]byte(\"{}\"), &v) }\n",
		})
		requireRules(t, vs, nil)
	})

	t.Run("direct JSON decoding in a tool file is rejected for plain, aliased, and dot imports", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                 "module goru\n\ngo 1.26\n",
			"internal/tool/alias.go": "package tool\n\nimport j \"encoding/json\"\n\nfunc alias(raw j.RawMessage) error {\n\tvar v any\n\treturn j.Unmarshal(raw, &v)\n}\n",
			"internal/tool/dot.go":   "package tool\n\nimport . \"encoding/json\"\n\nfunc bare() {\n\tvar v any\n\t_ = Unmarshal([]byte(\"{}\"), &v)\n}\n",
			"internal/tool/raw.go":   "package tool\n\nimport (\n\t\"bytes\"\n\t\"encoding/json\"\n)\n\nfunc rawA(raw json.RawMessage) error {\n\tvar v any\n\treturn json.Unmarshal(raw, &v)\n}\n\nfunc rawB(raw json.RawMessage) error {\n\tvar v any\n\treturn json.NewDecoder(bytes.NewReader(raw)).Decode(&v)\n}\n",
		})
		requireRules(t, vs, repeatRule("arch/tool-decode-args", 4))
		want := []struct {
			file    string
			line    int
			message string
			fix     string
		}{
			{"internal/tool/alias.go", 7, "internal/tool uses encoding/json.Unmarshal, which bypasses the strict argument decoder", toolDecodeArgsFix},
			{"internal/tool/dot.go", 3, `internal/tool must not dot-import "encoding/json" because bare Unmarshal and NewDecoder bypass decodeArgs`, "Import encoding/json under its package name so the rule can check every decode call"},
			{"internal/tool/raw.go", 10, "internal/tool uses encoding/json.Unmarshal, which bypasses the strict argument decoder", toolDecodeArgsFix},
			{"internal/tool/raw.go", 15, "internal/tool uses encoding/json.NewDecoder, which bypasses the strict argument decoder", toolDecodeArgsFix},
		}
		for i, w := range want {
			if !strings.HasSuffix(vs[i].File, "/"+w.file) || vs[i].Line != w.line || vs[i].Message != w.message || vs[i].Fix != w.fix {
				t.Errorf("violation[%d] = %s, want %q at %s:%d", i, vs[i].String(), w.message, w.file, w.line)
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
			"type DiscoveryError struct{ Error string }",
			"var ErrNotFound = errors.New(\"not found\")",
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
			"func loggedThenReturned(p string) error {",
			"\terr := load(p)",
			"\tif err != nil {",
			"\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t}",
			"\treturn err",
			"}",
			"func loggedThenWrapped(p string) error {",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t\treturn fmt.Errorf(\"load %s: %w\", p, err)",
			"\t}",
			"\treturn nil",
			"}",
			"func typedExit(p string) (int, error) {",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Printf(\"discover %v\", err)",
			"\t\treturn 0, &DiscoveryError{Error: err.Error()}",
			"\t}",
			"\treturn 1, nil",
			"}",
			"func resultlessExit(p string) {",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Printf(\"reload: %v\", err)",
			"\t\treturn",
			"\t}",
			"\tuse(p)",
			"}",
			"func namedResult(p string) (err error) {",
			"\tif err = load(p); err != nil {",
			"\t\tlog.Printf(\"named: %v\", err)",
			"\t\treturn",
			"\t}",
			"\treturn nil",
			"}",
			"func closure(p string) func() error {",
			"\treturn func() error {",
			"\t\terr := load(p)",
			"\t\tif err != nil {",
			"\t\t\tlog.Printf(\"closure %v\", err)",
			"\t\t}",
			"\t\treturn err",
			"\t}",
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
			"\t\tif err := load(item); err != nil {",
			"\t\t\tlog.Printf(\"leaving %s: %v\", item, err)",
			"\t\t}",
			"\t\tbreak",
			"\t}",
			"}",
			"func labelledLoop(items []string) {",
			"outer:",
			"\tfor _, item := range items {",
			"\t\tswitch item {",
			"\t\tcase \"skip\":",
			"\t\t\tcontinue outer",
			"\t\t}",
			"\t\tif err := load(item); err != nil {",
			"\t\t\tlog.Printf(\"leaving %s: %v\", item, err)",
			"\t\t\tbreak outer",
			"\t\t}",
			"\t}",
			"}",
			"func elseIfChain(err error, node *int) error {",
			"\tif node == nil {",
			"\t\treturn nil",
			"\t} else if err != nil {",
			"\t\tlog.Printf(\"chain %v\", err)",
			"\t}",
			"\treturn err",
			"}",
			"func labelledContinue(err error) {",
			"outer:",
			"\tfor {",
			"\t\tswitch {",
			"\t\tcase true:",
			"\t\t\tif err != nil {",
			"\t\t\t\tlog.Printf(\"labelled %v\", err)",
			"\t\t\t\tcontinue outer",
			"\t\t\t}",
			"\t\t}",
			"\t}",
			"}",
			"func nestedInLoop(items []string) error {",
			"\tfor _, item := range items {",
			"\t\tif item == \"\" {",
			"\t\t\tcontinue",
			"\t\t}",
			"\t\tif err := load(item); err != nil {",
			"\t\t\tlog.Printf(\"retry %s: %v\", item, err)",
			"\t\t\tif item == \"last\" {",
			"\t\t\t\tbreak",
			"\t\t\t}",
			"\t\t\tcontinue",
			"\t\t}",
			"\t}",
			"\treturn nil",
			"}",
			"func sentinel(p string) error {",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t\treturn ErrNotFound",
			"\t}",
			"\treturn nil",
			"}",
			"func wrapped(p string) error {",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t\twrapped := fmt.Errorf(\"load %s: %w\", p, err)",
			"\t\treturn wrapped",
			"\t}",
			"\treturn nil",
			"}",
			"func afterLogging(p string) error {",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t\treturn fmt.Errorf(\"load %s failed\", p)",
			"\t}",
			"\treturn nil",
			"}",
			"func booleanResult(p string) (string, bool) {",
			"\tif err := load(p); err != nil {",
			"\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t\treturn \"\", false",
			"\t}",
			"\treturn p, true",
			"}",
			"func loggedInsideBranch(p string, started bool) error {",
			"\tif err := load(p); err != nil {",
			"\t\tif started {",
			"\t\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t\t\treturn err",
			"\t\t}",
			"\t\treturn err",
			"\t}",
			"\treturn nil",
			"}",
			"func exitAfterInnerLoop(p string) error {",
			"\tif err := load(p); err != nil {",
			"\t\tfor range []string{p} {",
			"\t\t\tlog.Printf(\"load %s: %v\", p, err)",
			"\t\t\tbreak",
			"\t\t}",
			"\t\treturn err",
			"\t}",
			"\treturn nil",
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
			"internal/runtime/fallthrough.go": strings.Join([]string{
				"package runtime",
				"import \"log\"",
				"func fallthroughExit(p string) string {",
				"\tswitch p {",
				"\tcase \"a\":",
				"\t\tif err := load(p); err != nil {",
				"\t\t\tlog.Printf(\"fall %v\", err)",
				"\t\t}",
				"\t\tfallthrough",
				"\tcase \"b\":",
				"\t\treturn p",
				"\t}",
				"\treturn \"\"",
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
			"internal/runtime/goto.go": strings.Join([]string{
				"package runtime",
				"import \"log\"",
				"func gotoExit(p string) error {",
				"\tif err := load(p); err != nil {",
				"\t\tlog.Printf(\"goto %v\", err)",
				"\t\tgoto done",
				"\t}",
				"\treturn nil",
				"done:",
				"\treturn nil",
				"}",
			}, "\n"),
			"internal/runtime/labelled.go": strings.Join([]string{
				"package runtime",
				"import \"log\"",
				"func labelledSwitch(err error) {",
				"outer:",
				"\tswitch {",
				"\tcase true:",
				"\t\tif err != nil {",
				"\t\t\tlog.Printf(\"labelled %v\", err)",
				"\t\t\tbreak outer",
				"\t\t}",
				"\t}",
				"}",
			}, "\n"),
			"internal/runtime/nested.go": strings.Join([]string{
				"package runtime",
				"import \"log\"",
				"func nestedSwitch(err error) error {",
				"\tif err != nil {",
				"\t\tswitch {",
				"\t\tcase true:",
				"\t\t\tlog.Printf(\"switch %v\", err)",
				"\t\t\tbreak",
				"\t\t}",
				"\t}",
				"\treturn nil",
				"}",
				"func nestedSelect(ch chan int, err error) {",
				"\tfor {",
				"\t\tselect {",
				"\t\tcase <-ch:",
				"\t\t\tif err != nil {",
				"\t\t\t\tlog.Printf(\"select %v\", err)",
				"\t\t\t\tbreak",
				"\t\t\t}",
				"\t\t}",
				"\t}",
				"}",
			}, "\n"),
			"internal/runtime/z.go": strings.Join([]string{
				"package runtime",
				"import (",
				"\t\"context\"",
				"\t\"log\"",
				")",
				"var fallback bool",
				"func conditional(p string) error {",
				"\tif err := load(p); err != nil {",
				"\t\tlog.Printf(\"load %s: %v\", p, err)",
				"\t\tif p != \"\" {",
				"\t\t\treturn err",
				"\t\t}",
				"\t\tfallback = true",
				"\t}",
				"\treturn nil",
				"}",
				"func deadline(ctx context.Context, err error) error {",
				"\tif err != nil {",
				"\t\tlog.Printf(\"%v\", err)",
				"\t\tselect {",
				"\t\tcase <-ctx.Done():",
				"\t\t\treturn err",
				"\t\tdefault:",
				"\t\t}",
				"\t}",
				"\treturn nil",
				"}",
				"func terminatesWithoutLeaving(p string) error {",
				"\tif err := load(p); err != nil {",
				"\t\tlog.Printf(\"%v\", err)",
				"\t\treturn nil",
				"\t}",
				"\treturn err",
				"}",
				"func innerBreak(p string) error {",
				"\tif err := load(p); err != nil {",
				"\t\tfor range []string{p} {",
				"\t\t\tlog.Printf(\"%v\", err)",
				"\t\t\tbreak",
				"\t\t}",
				"\t}",
				"\treturn nil",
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
		wantNames := []string{"load", "f", "f", "f", "fallthroughExit", "outer", "gotoExit", "labelledSwitch", "nestedSwitch", "nestedSelect", "conditional", "deadline", "terminatesWithoutLeaving", "innerBreak", "(*Store).reload", "names", "names", "names"}
		requireRules(t, vs, repeatRule("arch/no-swallowed-error", len(wantNames)))
		for i, want := range wantNames {
			if wantMessage := want + " logs the error without returning it"; vs[i].Message != wantMessage {
				t.Errorf("violation[%d].Message = %q, want %q (%s)", i, vs[i].Message, wantMessage, vs[i].String())
			}
			if vs[i].Fix != noSwallowedErrorFix {
				t.Errorf("violation[%d].Fix = %q", i, vs[i].Fix)
			}
		}
		if vs[0].Line != 5 || vs[0].Col != 2 {
			t.Errorf("violation must point at the if statement, got %d:%d", vs[0].Line, vs[0].Col)
		}
	})

	t.Run("return nil, nested break, goto, and fallthrough never count as leaving", func(t *testing.T) {
		cases := []struct {
			name string
			src  string
		}{
			{
				name: "return nil inside the if body",
				src:  "package runtime\nimport \"log\"\nfunc f(err error) error {\n\tif err != nil {\n\t\tlog.Printf(\"%v\", err)\n\t\treturn nil\n\t}\n\treturn nil\n}\n",
			},
			{
				name: "break inside a nested select within a loop",
				src:  "package runtime\nimport \"log\"\nfunc f(ch chan int, err error) {\n\tfor {\n\t\tselect {\n\t\tcase <-ch:\n\t\t\tif err != nil {\n\t\t\t\tlog.Printf(\"%v\", err)\n\t\t\t\tbreak\n\t\t\t}\n\t\t}\n\t}\n}\n",
			},
			{
				name: "goto to a label that returns nil",
				src:  "package runtime\nimport \"log\"\nfunc f(p string) error {\n\tif err := load(p); err != nil {\n\t\tlog.Printf(\"%v\", err)\n\t\tgoto done\n\t}\n\treturn nil\ndone:\n\treturn nil\n}\n",
			},
			{
				name: "fallthrough after the if in the same case clause",
				src:  "package runtime\nimport \"log\"\nfunc f(p string) string {\n\tswitch p {\n\tcase \"a\":\n\t\tif err := load(p); err != nil {\n\t\t\tlog.Printf(\"%v\", err)\n\t\t}\n\t\tfallthrough\n\tcase \"b\":\n\t\treturn p\n\t}\n\treturn \"\"\n}\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				vs := lintFixture(t, map[string]string{
					"go.mod":                "module goru\n\ngo 1.26\n",
					"internal/runtime/x.go": tc.src,
				})
				requireRules(t, vs, []string{"arch/no-swallowed-error"})
				if !strings.HasSuffix(vs[0].File, "/internal/runtime/x.go") {
					t.Errorf("unexpected file: %s", vs[0].String())
				}
			})
		}
	})

	t.Run("a Fatal call after logging is owned by arch/no-fatal-outside-main only", func(t *testing.T) {
		vs := lintFixture(t, map[string]string{
			"go.mod":                "module goru\n\ngo 1.26\n",
			"internal/runtime/f.go": "package runtime\nimport \"log\"\nfunc f(err error) {\n\tif err != nil {\n\t\tlog.Printf(\"%v\", err)\n\t\tlog.Default().Fatal(err)\n\t}\n}\n",
			"internal/runtime/g.go": "package runtime\nimport (\n\t\"log\"\n\t\"os\"\n)\nfunc g(err error) {\n\tlg := log.New(os.Stderr, \"\", 0)\n\tif err != nil {\n\t\tlog.Printf(\"%v\", err)\n\t\tlg.Fatalf(\"%v\", err)\n\t}\n}\n",
			"internal/runtime/h.go": "package runtime\nimport . \"log\"\nfunc h(err error) {\n\tif err != nil {\n\t\tPrint(err)\n\t\tFatal(err)\n\t}\n}\n",
		})
		requireRules(t, vs, []string{"arch/no-fatal-outside-main", "arch/no-fatal-outside-main", "arch/no-fatal-outside-main"})
		for i, want := range []string{"log.Default().Fatal", "lg.Fatalf", "log.Fatal"} {
			if wantMessage := fmt.Sprintf("forbidden use of %s outside a package main main.go entrypoint", want); vs[i].Message != wantMessage {
				t.Errorf("violation[%d].Message = %q, want %q (%s)", i, vs[i].Message, wantMessage, vs[i].String())
			}
		}
	})
}

func TestArchitectureDoc(t *testing.T) {
	t.Run("99 lines pass and 100 lines fail with or without trailing newline", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			content   string
			wantLines int
		}{
			{name: "99 lines", content: strings.Repeat("line\n", 99)},
			{name: "99 lines no trailing newline", content: strings.TrimSuffix(strings.Repeat("line\n", 99), "\n")},
			{name: "padded with leading blank lines", content: "\n\n# Architecture\n\nLayers: server -> runtime.\n\n"},
			{name: "99 crlf lines", content: strings.Repeat("line\r\n", 99)},
			{name: "100 lines", content: strings.Repeat("line\n", 100), wantLines: 100},
			{name: "100 lines no trailing newline", content: strings.TrimSuffix(strings.Repeat("line\n", 100), "\n"), wantLines: 100},
			{name: "100 crlf lines", content: strings.Repeat("line\r\n", 100), wantLines: 100},
			{name: "300 cr-separated lines", content: strings.Repeat("line\r", 300), wantLines: 300},
		} {
			t.Run(tc.name, func(t *testing.T) {
				vs := lintFixture(t, map[string]string{
					"go.mod":            "module goru\n\ngo 1.26\n",
					"main.go":           "package main\nfunc main() {}\n",
					architectureDocName: tc.content,
				})
				if tc.wantLines == 0 {
					requireRules(t, vs, nil)
					return
				}
				requireRules(t, vs, []string{"docs/architecture-max-lines"})
				if !strings.HasSuffix(vs[0].File, "/ARCHITECTURE.md") || vs[0].Line != 100 || vs[0].Col != 1 {
					t.Errorf("violation position = %s:%d:%d, want ARCHITECTURE.md:100:1", vs[0].File, vs[0].Line, vs[0].Col)
				}
				if want := fmt.Sprintf("ARCHITECTURE.md has %d lines (maximum 99)", tc.wantLines); vs[0].Message != want {
					t.Errorf("unexpected message: %q, want %q", vs[0].Message, want)
				}
				if vs[0].Fix != "Describe only the layers, package dependencies, and data flow in under 100 lines" {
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
		if vs[0].Fix != "Describe only the layers, package dependencies, and data flow in under 100 lines" {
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

	t.Run("empty or whitespace-only doc is rejected", func(t *testing.T) {
		for name, content := range map[string]string{"empty file": "", "blank lines": "\n\n", "spaces and tabs": "  \n\t\n"} {
			t.Run(name, func(t *testing.T) {
				vs := lintFixture(t, map[string]string{
					"go.mod":            "module goru\n\ngo 1.26\n",
					"main.go":           "package main\n\nfunc main() {}\n",
					architectureDocName: content,
				})
				requireRules(t, vs, []string{"docs/architecture-max-lines"})
				if !strings.HasSuffix(vs[0].File, "/ARCHITECTURE.md") || vs[0].Line != 1 || vs[0].Col != 1 {
					t.Errorf("violation position = %s:%d:%d, want ARCHITECTURE.md:1:1", vs[0].File, vs[0].Line, vs[0].Col)
				}
				if vs[0].Message != "ARCHITECTURE.md is empty" || vs[0].Fix != "Describe only the layers, package dependencies, and data flow in under 100 lines" {
					t.Errorf("unexpected diagnostic: %s", vs[0].String())
				}
			})
		}
	})

	t.Run("a BOM-only or CR-only doc is empty and a BOM before content is ignored", func(t *testing.T) {
		for name, content := range map[string]string{"bom only": "\xEF\xBB\xBF", "bom and carriage returns": "\xEF\xBB\xBF\r\r\n\r", "carriage returns only": "\r\r\r"} {
			t.Run(name, func(t *testing.T) {
				vs := lintFixture(t, map[string]string{
					"go.mod":            "module goru\n\ngo 1.26\n",
					"main.go":           "package main\n\nfunc main() {}\n",
					architectureDocName: content,
				})
				requireRules(t, vs, []string{"docs/architecture-max-lines"})
				if vs[0].Line != 1 || vs[0].Message != "ARCHITECTURE.md is empty" {
					t.Errorf("unexpected diagnostic: %s", vs[0].String())
				}
			})
		}

		for name, content := range map[string]string{"bom and 99 lines": "\xEF\xBB\xBF" + strings.Repeat("line\n", 99), "bom and 100 lines": "\xEF\xBB\xBF" + strings.Repeat("line\n", 100)} {
			t.Run(name, func(t *testing.T) {
				vs := lintFixture(t, map[string]string{
					"go.mod":            "module goru\n\ngo 1.26\n",
					"main.go":           "package main\n\nfunc main() {}\n",
					architectureDocName: content,
				})
				if strings.Contains(name, "99") {
					requireRules(t, vs, nil)
					return
				}
				requireRules(t, vs, []string{"docs/architecture-max-lines"})
				if vs[0].Message != "ARCHITECTURE.md has 100 lines (maximum 99)" {
					t.Errorf("unexpected diagnostic: %s", vs[0].String())
				}
			})
		}
	})

	t.Run("doc is checked for every module that owns a linted go file", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":                    "module goru\n\ngo 1.26\n",
			"main.go":                   "package main\n\nfunc main() {}\n",
			"internal/store/session.go": "package store\n\nconst X = 1\n",
			"sub/go.mod":                "module goru/sub\n\ngo 1.26\n",
			"sub/sub.go":                "package sub\n\nconst Y = 1\n",
			"sub/ARCHITECTURE.md":       defaultArchitectureDoc,
		})
		if err := os.Remove(filepath.Join(root, architectureDocName)); err != nil {
			t.Fatalf("remove doc: %v", err)
		}

		vs, err := lintTargets([]string{filepath.Join(root, "internal", "store", "session.go")})
		if err != nil {
			t.Fatalf("lintTargets returned unexpected error: %v", err)
		}
		requireRules(t, vs, []string{"docs/architecture-max-lines"})
		if !strings.HasSuffix(vs[0].File, "/ARCHITECTURE.md") || vs[0].Message != "ARCHITECTURE.md is missing" {
			t.Errorf("a single go file target must still check the module doc, got %s", vs[0].String())
		}

		vs, err = lintTargets([]string{filepath.Join(root, "sub", "sub.go")})
		if err != nil {
			t.Fatalf("lintTargets returned unexpected error: %v", err)
		}
		requireRules(t, vs, nil)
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
		if !unreadableArchitectureDocError(err) {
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

	for name, tc := range map[string]struct {
		broken Violation
		want   string
	}{
		"missing fix": {
			broken: Violation{File: "a.go", Line: 3, Rule: "arch/broken", Message: "violation"},
			want:   "rule arch/broken reported a.go:3 with an empty Violation.Fix; every violation must set both Violation.Message and Violation.Fix",
		},
		"missing message": {
			broken: Violation{File: "a.go", Line: 3, Rule: "arch/broken", Fix: "fix"},
			want:   "rule arch/broken reported a.go:3 with an empty Violation.Message; every violation must set both Violation.Message and Violation.Fix",
		},
		"missing both": {
			broken: Violation{File: "a.go", Line: 3, Rule: "arch/broken"},
			want:   "rule arch/broken reported a.go:3 with an empty Violation.Message and Violation.Fix; every violation must set both Violation.Message and Violation.Fix",
		},
	} {
		if err := incompleteViolationError([]Violation{complete, tc.broken}); err == nil || err.Error() != tc.want {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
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

	t.Run("node_modules and vendor are skipped only under web/ and .git everywhere unless root target", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":                                  "module goru\n\ngo 1.26\n",
			"main.go":                                 "package main\nfunc main() {}\n",
			".git/bad.go":                             "package bad\n// ignored\n",
			"web/vendor/bad.go":                       "package bad\n// ignored\n",
			"web/node_modules/bad.go":                 "package bad\n// ignored\n",
			"web/deep/node_modules/bad.go":            "package bad\n// ignored\n",
			"webx/node_modules/bad.go":                "package bad\n// not under web/\n",
			"internal/server/web/node_modules/bad.go": "package web\n// embedded assets\n",
			"e2e/node_modules/x/x.go":                 "package x\n// go list ./e2e/... includes this package\n",
			"shim/vendor/v/v.go":                      "package v\n// vendored source is committed like any other package\n",
		})
		var stdout, stderr bytes.Buffer
		if code := run([]string{root}, &stdout, &stderr); code != 1 || strings.Count(stdout.String(), "style/no-comments") != 4 {
			t.Fatalf("expected every non-web source to be linted, got code %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		rootSlash := filepath.ToSlash(root)
		for _, want := range []string{"/webx/node_modules/bad.go:", "/internal/server/web/node_modules/bad.go:", "/e2e/node_modules/x/x.go:", "/shim/vendor/v/v.go:"} {
			if !strings.Contains(stdout.String(), rootSlash+want) {
				t.Errorf("expected %s to be linted, got:\n%s", want, stdout.String())
			}
		}
		for _, skipped := range []string{"/.git/bad.go:", "/web/vendor/bad.go:", "/web/node_modules/bad.go:", "/web/deep/node_modules/bad.go:"} {
			if strings.Contains(stdout.String(), rootSlash+skipped) {
				t.Errorf("expected %s to be skipped, got:\n%s", skipped, stdout.String())
			}
		}

		stdout.Reset()
		stderr.Reset()
		if code := run([]string{filepath.Join(root, "web", "node_modules")}, &stdout, &stderr); code != 1 || strings.Count(stdout.String(), "style/no-comments") != 1 {
			t.Fatalf("a skipped directory named as the root target must still be linted, got code %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("usage io and parse errors exit 2", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":     "module goru\n\ngo 1.26\n",
			"README.txt": "not go\n",
			"broken.go":  "package broken\nfunc (\n",
		})

		cases := []struct {
			args       []string
			wantStderr []string
		}{
			{args: []string{"-unknown-flag"}},
			{args: []string{""}},
			{args: []string{filepath.Join(root, "does-not-exist")}},
			{args: []string{filepath.Join(root, "README.txt")}},
			{args: []string{filepath.Join(root, "broken.go")}, wantStderr: []string{"parse", "broken.go"}},
		}
		for _, tc := range cases {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != 2 {
				t.Errorf("args %v: code = %d, want 2 (stdout=%q stderr=%q)", tc.args, code, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("args %v: expected empty stdout, got %q", tc.args, stdout.String())
			}
			if stderr.Len() == 0 {
				t.Errorf("args %v: expected non-empty stderr", tc.args)
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("args %v: expected stderr to contain %q because an unparseable file must fail closed, got %q", tc.args, want, stderr.String())
				}
			}
		}
	})

	t.Run("skipped directory names inside internal/ and tools/ are still linted", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":  "module goru\n\ngo 1.26\n",
			"main.go": "package main\n\nfunc main() {}\n",
			"internal/agent/node_modules/evil/evil.go": strings.Join([]string{
				"package evil",
				"",
				"import (",
				"\t\"net/http\"",
				"",
				"\t\"goru/internal/store\"",
				")",
				"",
				"var _ = store.X",
				"var _ http.Handler",
				"",
			}, "\n"),
			"tools/gorulint/vendor/skipme/skipme.go": "package skipme\n\nfunc init() {}\n",
			"web/node_modules/ignored/ignored.go":    "package ignored\n\n// ignored\n",
		})
		var stdout, stderr bytes.Buffer
		code := run([]string{root}, &stdout, &stderr)
		out := stdout.String()
		if code != 1 || strings.Count(out, "arch/no-http-in-core") != 1 || strings.Count(out, "arch/no-init-func") != 1 || strings.Contains(out, "style/no-comments") {
			t.Fatalf("expected only the sources under internal/ and tools/ to be linted, got code %d stdout=%q stderr=%q", code, out, stderr.String())
		}
	})

	t.Run("a symlinked root target is linted like the directory it points at", func(t *testing.T) {
		link := symlinkedFixture(t, symlinkedProbeSources)
		for _, target := range []string{link, link + string(filepath.Separator), link + "/..."} {
			var stdout, stderr bytes.Buffer
			code := run([]string{target}, &stdout, &stderr)
			if code != 1 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "/internal/runtime/zz_probe.go:3:1: [style/no-comments]") {
				t.Errorf("target %q: a symlinked directory must be linted like its target, got code %d stdout=%q stderr=%q", target, code, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("a symlinked working directory reports relative paths like the real one", func(t *testing.T) {
		link := symlinkedFixture(t, symlinkedProbeSources)
		t.Setenv("PWD", link)
		t.Chdir(link)
		var stdout, stderr bytes.Buffer
		code := run([]string{".", "./..."}, &stdout, &stderr)
		if code != 1 || stderr.Len() != 0 || !strings.HasPrefix(stdout.String(), "internal/runtime/zz_probe.go:3:1: [style/no-comments]") {
			t.Fatalf("gorulint started through a symlinked working directory must report the violation under its relative path, got code %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("a symlinked file target is linted like the file it points at", func(t *testing.T) {
		real := t.TempDir()
		writeFixture(t, real, map[string]string{
			"go.mod": "module goru\n\ngo 1.26\n",
			"a.go":   "package main\n\n// probe comment\n\nfunc main() {}\n",
		})
		link := filepath.Join(t.TempDir(), "probe.go")
		symlinkOrSkip(t, filepath.Join(real, "a.go"), link)
		var stdout, stderr bytes.Buffer
		code := run([]string{link}, &stdout, &stderr)
		if code != 1 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "/a.go:3:1: [style/no-comments]") {
			t.Fatalf("a symlinked file target must be linted like its target, got code %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("a directory target with neither a Go file nor a go.mod exits 2 instead of passing silently", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"go.mod":         "module goru\n\ngo 1.26\n",
			"web/index.html": "<!doctype html>\n",
		})
		for _, target := range []string{filepath.Join(root, "web"), filepath.Join(root, "web") + "/..."} {
			var stdout, stderr bytes.Buffer
			code := run([]string{target}, &stdout, &stderr)
			if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "holds neither a Go file nor a go.mod, so there is nothing to lint") || !strings.Contains(stderr.String(), "pass the module root, a directory with .go files, a go.mod, or a .go file") {
				t.Errorf("target %q: a directory without a Go file or go.mod must exit 2 with the reason and the fix, got code %d stdout=%q stderr=%q", target, code, stdout.String(), stderr.String())
			}
		}
		var stdout, stderr bytes.Buffer
		if code := run([]string{root}, &stdout, &stderr); code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("a module root that holds only a go.mod is a valid target (the zero-external-deps check applies to it), got code %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		writeFixture(t, root, map[string]string{"web/embed.go": "package web\n\nconst X = 1\n"})
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{filepath.Join(root, "web")}, &stdout, &stderr); code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("the same directory must pass once it holds a Go file, got code %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})
}

var symlinkedProbeSources = map[string]string{
	"go.mod":                       "module goru\n\ngo 1.26\n",
	"internal/runtime/zz_probe.go": "package runtime\n\n// probe comment\n\nconst probe = 1\n",
}

func symlinkOrSkip(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if symlinkNeedsPrivileges(err) {
			t.Skipf("symlinks require privileges unavailable on this host: %v", err)
		}
		t.Fatalf("symlink %s -> %s: %v", oldname, newname, err)
	}
}

func symlinkedFixture(t *testing.T, sources map[string]string) string {
	t.Helper()
	real := t.TempDir()
	writeFixture(t, real, sources)
	link := filepath.Join(t.TempDir(), "link")
	symlinkOrSkip(t, real, link)
	return link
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
