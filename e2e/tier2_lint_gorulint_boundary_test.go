//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

func TestTier2_GoLint_ArchitectureDocExact99LinesPasses100LinesFails(t *testing.T) {
	t.Parallel()
	res99 := runGorulintFixture(t, map[string]string{
		"ARCHITECTURE.md":     strings.Repeat("line\n", 99),
		"internal/agent/a.go": "package agent\n\nconst X = 1\n",
	})
	assertGorulintPasses(t, "architecture_doc_exact_99", res99)

	res100 := runGorulintFixture(t, map[string]string{
		"ARCHITECTURE.md":     strings.Repeat("line\n", 100),
		"internal/agent/a.go": "package agent\n\nconst X = 1\n",
	})
	assertGorulintRejects(t, "architecture_doc_100_lines", res100, "docs/architecture-max-lines")
	if !strings.Contains(res100.Combined, "ARCHITECTURE.md has 100 lines (maximum 99)") {
		t.Fatalf("architecture_doc_100_lines: unexpected output:\n%s", res100.Combined)
	}
}

func TestTier2_GoLint_LLMAcceptsClientSymbolsAndTestDotImport(t *testing.T) {
	t.Parallel()
	resClient := runGorulintFixture(t, map[string]string{
		"internal/llm/client.go":      "package llm\n\nimport \"net/http\"\n\nfunc Do(req *http.Request) (*http.Response, error) {\n\treq.Header.Set(\"Accept\", \"application/json\")\n\tif req.Method == http.MethodGet && req.Response.StatusCode == http.StatusOK {\n\t\treturn http.DefaultClient.Do(req.WithContext(nil))\n\t}\n\tbody, err := http.NewRequestWithContext(nil, http.MethodPost, \"http://example.com\", http.NoBody)\n\tif err != nil || body.ContentLength == 0 {\n\t\treturn nil, http.ErrUseLastResponse\n\t}\n\ttr := http.DefaultTransport.(*http.Transport)\n\ttr.MaxIdleConnsPerHost = http.DefaultMaxIdleConnsPerHost\n\treturn (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrSchemeMismatch }}).Do(body)\n}\n",
		"internal/llm/client_test.go": "package llm\n\nimport . \"net/http\"\n\nfunc TestMock(t *testing.T) {\n\t_ = HandlerFunc(nil)\n\t_ = &ServeMux{}\n}\n",
	})
	assertGorulintPasses(t, "llm_client_symbols_and_test_dot_import_allowed", resClient)

	resFirstServerSymbol := runGorulintFixture(t, map[string]string{
		"internal/llm/client.go": "package llm\n\nimport \"net/http\"\n\nvar _ = http.Handler(nil)\n",
	})
	assertGorulintRejects(t, "llm_first_server_symbol_rejected", resFirstServerSymbol, "arch/no-http-in-core")
}

func TestTier2_GoLint_MainAndInternalLayersMayImportInternalPackages(t *testing.T) {
	t.Parallel()
	resAllowed := runGorulintFixture(t, map[string]string{
		"main.go":                     "package main\n\nimport (\n\t\"goru/internal/agent\"\n\t\"goru/internal/runtime\"\n\t\"goru/internal/server\"\n\t\"goru/internal/store\"\n\t\"goru/internal/tool\"\n)\n\nfunc main() {}\n",
		"internal/server/server.go":   "package server\n\nimport \"goru/internal/runtime\"\n\nvar _ = runtime.New\n",
		"internal/runtime/runtime.go": "package runtime\n\nimport (\n\t\"goru/internal/agent\"\n\t\"goru/internal/llm\"\n\t\"goru/internal/store\"\n\t\"goru/internal/tool\"\n)\n",
		"internal/server/s_test.go":   "package server_test\n\nimport (\n\t\"goru/internal/runtime\"\n\t\"goru/internal/server\"\n)\n",
		"shim/shim.go":                "package shim\n\nimport \"goru/prefix/internal/store\"\n\nvar _ = store.X\n",
	})
	assertGorulintPasses(t, "main_and_internal_may_import_internal", resAllowed)

	resShim := runGorulintFixture(t, map[string]string{
		"main.go":                   "package main\n\nimport \"goru/internal/server\"\n\nfunc main() {}\n",
		"internal/server/server.go": "package server\n\nimport _ \"goru/shim\"\n",
		"shim/shim.go":              "package shim\n\nimport _ \"goru/internal/store\"\n",
	})
	assertGorulintRejects(t, "shim_importing_internal_rejected", resShim, "arch/no-internal-import-outside-layers")
}

func TestTier2_GoLint_AgentMayReadButNotWriteFilesystem(t *testing.T) {
	t.Parallel()
	resRead := runGorulintFixture(t, map[string]string{
		"internal/agent/prompt.go":    "package agent\n\nimport (\n\t\"os\"\n\t\"path/filepath\"\n)\n\nfunc readInstruction(home string) (string, bool) {\n\tinfo, err := os.Stat(filepath.Join(home, \"SYSTEM.md\"))\n\tif err != nil || info.IsDir() {\n\t\treturn \"\", false\n\t}\n\tdata, err := os.ReadFile(info.Name())\n\tif err != nil {\n\t\treturn \"\", false\n\t}\n\tif fh, err := os.OpenFile(info.Name(), os.O_RDONLY, 0); err == nil {\n\t\t_ = fh.Close()\n\t}\n\treturn string(data), true\n}\n",
		"internal/agent/save_test.go": "package agent\n\nimport \"os\"\n\nfunc TestSave(t *testing.T) { _ = os.WriteFile(t.TempDir()+\"/x\", nil, 0o600) }\n",
		"internal/tool/write.go":      "package tool\n\nimport \"os\"\n\nfunc f() { _ = os.WriteFile(\"x\", nil, 0o600) }\n",
		"internal/store/store.go":     "package store\n\nimport \"os\"\n\nfunc f() { _ = os.MkdirAll(\"x\", 0o700) }\n",
	})
	assertGorulintPasses(t, "agent_reads_and_other_layers_write", resRead)

	resWrite := runGorulintFixture(t, map[string]string{
		"internal/agent/prompt.go": "package agent\n\nimport \"os\"\n\nfunc f() { _, _ = os.CreateTemp(\"\", \"x\") }\n",
	})
	assertGorulintRejects(t, "agent_create_temp_rejected", resWrite, "arch/no-direct-persistence")
}

func TestTier2_GoLint_SwallowedErrorOnlyWhenLoggedWithoutLeaving(t *testing.T) {
	t.Parallel()
	resHandled := runGorulintFixture(t, map[string]string{
		"internal/runtime/r.go":      "package runtime\n\nimport \"log\"\n\nfunc returned(err error) error {\n\tif err != nil {\n\t\tlog.Printf(\"%v\", err)\n\t\treturn err\n\t}\n\treturn nil\n}\n\nfunc loggedThenReturned(p string) error {\n\terr := load(p)\n\tif err != nil {\n\t\tlog.Printf(\"load %s: %v\", p, err)\n\t}\n\treturn err\n}\n\nfunc resultlessReload(p string) {\n\tif err := load(p); err != nil {\n\t\tlog.Printf(\"reload: %v\", err)\n\t\treturn\n\t}\n\tuse(p)\n}\n\nfunc panics(err error) {\n\tif err != nil {\n\t\tlog.Print(err)\n\t\tpanic(err)\n\t}\n}\n\nfunc skips(items []string) {\n\tfor _, item := range items {\n\t\tif loadErr := load(item); loadErr != nil {\n\t\t\tlog.Printf(\"skipping %s: %v\", item, loadErr)\n\t\t\tcontinue\n\t\t}\n\t\tif err := validate(item); err != nil {\n\t\t\tlog.Printf(\"stopping at %s: %v\", item, err)\n\t\t\tbreak\n\t\t}\n\t}\n}\n\nfunc logsWithoutErrorCheck(err error, node *int) {\n\tlog.Printf(\"plain %v\", err)\n\tif node != nil {\n\t\tlog.Printf(\"node %v\", node)\n\t}\n\tif err == nil {\n\t\tlog.Print(\"ok\")\n\t}\n}\n",
		"internal/runtime/r_test.go": "package runtime\n\nimport \"log\"\n\nfunc TestSwallow(t *testing.T) {\n\tif err := load(\"x\"); err != nil {\n\t\tlog.Printf(\"%v\", err)\n\t}\n}\n",
		"main.go":                    "package main\n\nimport \"log\"\n\nfunc main() {\n\tif err := prune(); err != nil {\n\t\tlog.Printf(\"warning: %v\", err)\n\t}\n}\n",
	})
	assertGorulintPasses(t, "returned_panicked_and_loop_exiting_error_paths", resHandled)

	resSwallowed := runGorulintFixture(t, map[string]string{
		"internal/runtime/r.go": "package runtime\n\nimport \"log\"\n\nfunc f(err error) {\n\tif err != nil {\n\t\tlog.Printf(\"%v\", err)\n\t}\n}\n",
	})
	assertGorulintRejects(t, "logged_error_falls_through", resSwallowed, "arch/no-swallowed-error")
}

func TestTier2_GoLint_AliasedStoreImportWithoutSecretTypePasses(t *testing.T) {
	t.Parallel()
	res := runGorulintFixture(t, map[string]string{
		"internal/runtime/r.go": "package runtime\n\nimport st \"goru/internal/store\"\n\ntype Holder struct {\n\tStore *st.Store\n\tName  string\n}\n",
		"internal/runtime/d.go": "package runtime\n\nimport . \"goru/internal/store\"\n\ntype Holder2 struct {\n\tStore *Store\n}\n",
	})
	assertGorulintPasses(t, "aliased_and_dot_imported_store_without_secret_types", res)
}
