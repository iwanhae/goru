//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

func assertGorulintReportsExactly(t *testing.T, name string, res CmdResult, rule string, count int) {
	t.Helper()
	assertGorulintRejects(t, name, res, rule)
	if got := strings.Count(res.Combined, "["+rule+"]"); got != count {
		t.Fatalf("%s: expected %d %s diagnostics, got %d\noutput:\n%s", name, count, rule, got, res.Combined)
	}
}

func TestTier1_GoLint_LLMRejectsDotImportAndNonClientHTTPSymbols(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "llm_dot_import_net_http",
			files: map[string]string{
				"internal/llm/client.go": "package llm\n\nimport . \"net/http\"\n\nfunc f() *Client { return DefaultClient }\n",
			},
			want: `internal/llm must not dot-import "net/http"`,
		},
		{
			name: "llm_dot_import_bare_serve_mux",
			files: map[string]string{
				"internal/llm/client.go": "package llm\n\nimport . \"net/http\"\n\nfunc f() { _ = NewServeMux() }\n",
			},
			want: `internal/llm must not dot-import "net/http"`,
		},
		{
			name: "llm_handle_func_call",
			files: map[string]string{
				"internal/llm/client.go": "package llm\n\nimport \"net/http\"\n\nfunc f() { http.HandleFunc(\"/\", nil) }\n",
			},
			want: "forbidden symbol http.HandleFunc",
		},
		{
			name: "llm_max_bytes_reader",
			files: map[string]string{
				"internal/llm/client.go": "package llm\n\nimport \"net/http\"\n\nvar _ = http.MaxBytesReader\n",
			},
			want: "forbidden symbol http.MaxBytesReader",
		},
		{
			name: "llm_err_server_closed",
			files: map[string]string{
				"internal/llm/client.go": "package llm\n\nimport \"net/http\"\n\nvar _ = http.ErrServerClosed\n",
			},
			want: "forbidden symbol http.ErrServerClosed",
		},
		{
			name: "llm_aliased_server",
			files: map[string]string{
				"internal/llm/client.go": "package llm\n\nimport h \"net/http\"\n\nvar _ = &h.Server{}\n",
			},
			want: "forbidden symbol h.Server",
		},
	}

	for _, tc := range cases {
		res := runGorulintFixture(t, tc.files)
		assertGorulintRejects(t, tc.name, res, "arch/no-http-in-core")
		if !strings.Contains(res.Combined, tc.want) || !strings.Contains(res.Combined, "Move HTTP server handlers and routing to internal/server") {
			t.Fatalf("%s: expected output to contain %q and the routing fix, got:\n%s", tc.name, tc.want, res.Combined)
		}
	}
}

func TestTier1_GoLint_NoInternalImportOutsideLayersRejectsShims(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "shim_package_imports_store",
			files: map[string]string{
				"internal/store/s.go":  "package store\n\nconst X = 1\n",
				"shim/shim.go":         "package shim\n\nimport \"goru/internal/store\"\n\nvar _ = store.X\n",
				"internal/server/s.go": "package server\n\nimport _ \"goru/shim\"\n",
			},
			want: "shim/shim.go imports goru/internal/store from outside the layer DAG",
		},
		{
			name: "tools_package_imports_llm",
			files: map[string]string{
				"tools/gen/gen.go": "package gen\n\nimport . \"goru/internal/llm\"\n",
			},
			want: "tools/gen/gen.go imports goru/internal/llm from outside the layer DAG",
		},
		{
			name: "root_helper_in_package_main",
			files: map[string]string{
				"main.go":        "package main\n\nfunc main() {}\n",
				"helper.go":      "package main\n\nimport _ \"goru/internal/store\"\n",
				"helper_test.go": "package main\n\nimport _ \"goru/internal/agent\"\n",
			},
			want: "helper.go imports goru/internal/store from outside the layer DAG",
		},
		{
			name: "second_binary_main_go",
			files: map[string]string{
				"cmd/second/main.go": "package main\n\nimport _ \"goru/internal/runtime\"\n\nfunc main() {}\n",
			},
			want: "cmd/second/main.go imports goru/internal/runtime from outside the layer DAG",
		},
	}

	for _, tc := range cases {
		res := runGorulintFixture(t, tc.files)
		assertGorulintRejects(t, tc.name, res, "arch/no-internal-import-outside-layers")
		if !strings.Contains(res.Combined, tc.want) || !strings.Contains(res.Combined, "move the code under internal/ and register it in allowedLayerImports of tools/gorulint/rules_arch.go") {
			t.Fatalf("%s: expected output to contain %q and the registration fix, got:\n%s", tc.name, tc.want, res.Combined)
		}
	}
}

func TestTier1_GoLint_NoDirectPersistenceRejectsAgentFilesystemWrites(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "agent_write_file",
			files: map[string]string{
				"internal/agent/w.go": "package agent\n\nimport \"os\"\n\nfunc Save(p string, b []byte) error { return os.WriteFile(p, b, 0o600) }\n",
			},
			want: "internal/agent writes the filesystem directly through os.WriteFile",
		},
		{
			name: "agent_remove_all",
			files: map[string]string{
				"internal/agent/w.go": "package agent\n\nimport \"os\"\n\nfunc Clean(p string) error { return os.RemoveAll(p) }\n",
			},
			want: "internal/agent writes the filesystem directly through os.RemoveAll",
		},
		{
			name: "agent_aliased_os",
			files: map[string]string{
				"internal/agent/w.go": "package agent\n\nimport o \"os\"\n\nfunc f(p string) { _ = o.MkdirAll(p, 0o700) }\n",
			},
			want: "internal/agent writes the filesystem directly through os.MkdirAll",
		},
		{
			name: "agent_dot_imported_os",
			files: map[string]string{
				"internal/agent/w.go": "package agent\n\nimport . \"os\"\n\nfunc f(p string) { _ = Rename(p, p+\".bak\") }\n",
			},
			want: "internal/agent writes the filesystem directly through os.Rename",
		},
		{
			name: "agent_open_file",
			files: map[string]string{
				"internal/agent/w.go": "package agent\n\nimport \"os\"\n\nvar _ = os.OpenFile\n",
			},
			want: "internal/agent writes the filesystem directly through os.OpenFile",
		},
	}

	for _, tc := range cases {
		res := runGorulintFixture(t, tc.files)
		assertGorulintRejects(t, tc.name, res, "arch/no-direct-persistence")
		if !strings.Contains(res.Combined, tc.want) || !strings.Contains(res.Combined, "Report the data through the agent callback and let internal/runtime persist it through internal/store") {
			t.Fatalf("%s: expected output to contain %q and the callback fix, got:\n%s", tc.name, tc.want, res.Combined)
		}
	}
}

func TestTier1_GoLint_NoSwallowedErrorRejectsLoggedAndDroppedErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "runtime_logs_and_returns_nil",
			files: map[string]string{
				"internal/runtime/r.go": "package runtime\n\nimport \"log\"\n\nfunc load(p string) error {\n\tif err := read(p); err != nil {\n\t\tlog.Printf(\"read %s: %v\", p, err)\n\t}\n\treturn nil\n}\n",
			},
			want: "load logs the error without returning it",
		},
		{
			name: "store_method_logs_and_continues",
			files: map[string]string{
				"internal/store/s.go": "package store\n\nimport \"log\"\n\nfunc (s *Store) refresh() {\n\tif loadErr := s.reload(); loadErr != nil {\n\t\tlog.Printf(\"reload: %v\", loadErr)\n\t}\n}\n",
			},
			want: "(*Store).refresh logs the error without returning it",
		},
		{
			name: "server_logs_aliased_log",
			files: map[string]string{
				"internal/server/s.go": "package server\n\nimport l \"log\"\n\nfunc f(err error) {\n\tif err != nil {\n\t\tl.Println(err)\n\t}\n}\n",
			},
			want: "f logs the error without returning it",
		},
		{
			name: "agent_logs_dot_imported_log",
			files: map[string]string{
				"internal/agent/a.go": "package agent\n\nimport . \"log\"\n\nfunc f(err error) {\n\tif err != nil {\n\t\tPrint(err)\n\t}\n}\n",
			},
			want: "f logs the error without returning it",
		},
		{
			name: "closure_return_does_not_count",
			files: map[string]string{
				"internal/runtime/r.go": "package runtime\n\nimport \"log\"\n\nfunc f(err error) {\n\tif err != nil {\n\t\treport := func() error { return err }\n\t\t_ = report\n\t\tlog.Printf(\"dropped: %v\", err)\n\t}\n}\n",
			},
			want: "f logs the error without returning it",
		},
	}

	for _, tc := range cases {
		res := runGorulintFixture(t, tc.files)
		assertGorulintRejects(t, tc.name, res, "arch/no-swallowed-error")
		if !strings.Contains(res.Combined, tc.want) || !strings.Contains(res.Combined, "Return the error to the caller; only main.go may log and continue") {
			t.Fatalf("%s: expected output to contain %q and the return fix, got:\n%s", tc.name, tc.want, res.Combined)
		}
	}
}

func TestTier1_GoLint_ArchitectureDocRejectsMissingAndOversized(t *testing.T) {
	t.Parallel()

	missingDir := t.TempDir()
	writeFixtureFiles(t, missingDir, map[string]string{
		"go.mod":              "module goru\n\ngo 1.26\n",
		"internal/agent/a.go": "package agent\n\nconst X = 1\n",
	})
	missing := runGorulintIn(t, missingDir)
	assertGorulintReportsExactly(t, "architecture_doc_missing", missing, "docs/architecture-max-lines", 1)
	if !strings.Contains(missing.Combined, "ARCHITECTURE.md:1:1: [docs/architecture-max-lines] ARCHITECTURE.md is missing. Add it at the repository root and describe the layers, data flow, and conventions in under 100 lines") {
		t.Fatalf("architecture_doc_missing: unexpected output:\n%s", missing.Combined)
	}

	oversized := runGorulintFixture(t, map[string]string{
		"ARCHITECTURE.md":     strings.Repeat("detail line\n", 120),
		"internal/agent/a.go": "package agent\n\nconst X = 1\n",
	})
	assertGorulintReportsExactly(t, "architecture_doc_oversized", oversized, "docs/architecture-max-lines", 1)
	if !strings.Contains(oversized.Combined, "ARCHITECTURE.md:100:1: [docs/architecture-max-lines] ARCHITECTURE.md has 120 lines (maximum 99). Do not delete information: compress the description by stating microscopic detail at a higher level of abstraction (per-file and per-function detail becomes layer responsibilities; usage goes to README.md; fix instructions live in lint messages)") {
		t.Fatalf("architecture_doc_oversized: unexpected output:\n%s", oversized.Combined)
	}

	multipleTargets := runCmd(t, missingDir, nil, "", 30*time.Second, ensureGorulintBinary(t), "./...", "go.mod", "internal")
	assertGorulintReportsExactly(t, "architecture_doc_reported_once_per_module", multipleTargets, "docs/architecture-max-lines", 1)
}

func TestTier1_GoLint_ServerLayerMessageKeepsWiringInMain(t *testing.T) {
	t.Parallel()
	res := runGorulintFixture(t, map[string]string{
		"internal/server/s.go": "package server\n\nimport _ \"goru/internal/store\"\n",
	})
	assertGorulintRejects(t, "server_imports_store_fix_text", res, "arch/layer-imports")
	if !strings.Contains(res.Combined, "Move business logic into internal/runtime and expose it via server.Service; keep wiring in main.go") {
		t.Fatalf("server_imports_store_fix_text: expected the server fix to keep wiring in main.go, got:\n%s", res.Combined)
	}
	if strings.Contains(res.Combined, "dependency wiring into internal/runtime") {
		t.Fatalf("server_imports_store_fix_text: stale wiring wording must be gone, got:\n%s", res.Combined)
	}
}
