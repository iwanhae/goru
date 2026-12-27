//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

func TestTier2_GoLint_LooseInternalFileAndBareInternalImportAreRejected(t *testing.T) {
	t.Parallel()
	res := runGorulintFixture(t, map[string]string{
		"internal/store/store.go": "package store\n\ntype ProviderConfig struct {\n\tAPIKey string `json:\"api_key\"`\n}\n",
		"internal/shim.go":        "package internal\n\nimport (\n\t\"net/http\"\n\t\"os\"\n\n\t\"goru/internal/store\"\n)\n\ntype ProviderConfig = store.ProviderConfig\n\nfunc Save(p string, b []byte) error { return os.WriteFile(p, b, 0o600) }\n\nfunc Handler() http.Handler     { return http.FileServer(http.Dir(\".\")) }\n",
		"internal/agent/uses.go":  "package agent\n\nimport \"goru/internal\"\n\nvar _ = []any{internal.ProviderConfig{}, internal.Save, internal.Handler}\n",
		"main.go":                 "package main\n\nimport _ \"goru/internal\"\n\nfunc main() {}\n",
	})
	assertGorulintReportsExactly(t, "loose_internal_file_and_bare_import", res, "arch/layer-imports", 3)
	for _, want := range []string{
		`internal/agent/uses.go:3:8: [arch/layer-imports] internal/agent/uses.go must not import "goru/internal": the root of the internal tree is not a layer. Import a registered layer package such as goru/internal/runtime instead`,
		"internal/shim.go:1:1: [arch/layer-imports] internal/shim.go sits directly under internal/ instead of inside a registered layer package. Move the file into internal/<package>/ and register <package> in allowedLayerImports of tools/gorulint/rules_arch.go together with the layers it may import",
		`main.go:3:10: [arch/layer-imports] main.go must not import "goru/internal": the root of the internal tree is not a layer. Import a registered layer package such as goru/internal/runtime instead`,
	} {
		if !strings.Contains(res.Combined, want) {
			t.Fatalf("loose_internal_file_and_bare_import: expected output to contain %q, got:\n%s", want, res.Combined)
		}
	}

	resLookalike := runGorulintFixture(t, map[string]string{
		"internal/runtime/r.go": "package runtime\n\nimport _ \"goru/internal/llm\"\n",
		"internalx/shim.go":     "package internalx\n\nimport _ \"example.com/other/internal/store\"\n",
		"main.go":               "package main\n\nimport _ \"goru/internal/runtime\"\n\nfunc main() {}\n",
	})
	assertGorulintPasses(t, "layer_files_and_lookalike_directories_stay_accepted", resLookalike)
}

func TestTier2_GoLint_APIKeyLeakRejectsLocalTypeAliasesOfStoreConfigs(t *testing.T) {
	t.Parallel()
	res := runGorulintFixture(t, map[string]string{
		"internal/store/store.go":  "package store\n\ntype ProviderConfig struct {\n\tAPIKey string `json:\"api_key\"`\n}\n",
		"internal/runtime/dto.go":  "package runtime\n\nimport \"goru/internal/store\"\n\ntype providerSettings = store.ProviderConfig\n\ntype providerConfig store.Config\n\ntype wrapper struct{ providerConfig }\n\ntype Snapshot struct {\n\tProviders []providerSettings `json:\"providers\"`\n\tCfg       providerConfig\n\tW         wrapper\n}\n",
		"internal/runtime/safe.go": "package runtime\n\nimport st \"goru/internal/store\"\n\ntype safeLocal struct{ Name string }\n\ntype Holder struct {\n\tStore *st.Store\n\tMeta  safeLocal\n}\n",
	})
	assertGorulintReportsExactly(t, "local_alias_of_secret_bearing_store_type", res, "security/no-apikey-json-leak", 4)
	for _, want := range []string{
		"internal/runtime/dto.go:9:22: [security/no-apikey-json-leak] field in internal/runtime carries a store config type whose JSON includes api_key",
		"internal/runtime/dto.go:12:2: [security/no-apikey-json-leak] field in internal/runtime carries a store config type whose JSON includes api_key",
		"internal/runtime/dto.go:13:2: [security/no-apikey-json-leak] field in internal/runtime carries a store config type whose JSON includes api_key",
		"internal/runtime/dto.go:14:2: [security/no-apikey-json-leak] field in internal/runtime carries a store config type whose JSON includes api_key",
	} {
		if !strings.Contains(res.Combined, want) {
			t.Fatalf("local_alias_of_secret_bearing_store_type: expected output to contain %q, got:\n%s", want, res.Combined)
		}
	}
	if strings.Contains(res.Combined, "safe.go") {
		t.Fatalf("local_alias_of_secret_bearing_store_type: a struct that only carries the store handle must stay accepted, got:\n%s", res.Combined)
	}
}

func TestTier2_GoLint_SkippedDirectoryNamesAreStillLintedUnderInternalAndTools(t *testing.T) {
	t.Parallel()
	res := runGorulintFixture(t, map[string]string{
		"internal/store/store.go":                  "package store\n\nconst X = 1\n",
		"internal/agent/node_modules/evil/evil.go": "package evil\n\nimport (\n\t\"net/http\"\n\n\t\"goru/internal/store\"\n)\n\nvar _ = store.X\n\nvar _ http.Handler\n",
		"tools/gorulint/vendor/hidden/hidden.go":   "package hidden\n\nfunc init() {}\n",
	})
	assertGorulintRejects(t, "node_modules_under_internal_is_linted", res, "arch/no-http-in-core")
	if !strings.Contains(res.Combined, "internal/agent/node_modules/evil/evil.go") || !strings.Contains(res.Combined, "[arch/layer-imports]") || !strings.Contains(res.Combined, "tools/gorulint/vendor/hidden/hidden.go") {
		t.Fatalf("node_modules_under_internal_is_linted: expected both nested sources to be reported, got:\n%s", res.Combined)
	}

	resOutside := runGorulintFixture(t, map[string]string{
		"web/node_modules/pkg/ignored.go": "package ignored\n\n// skipped outside internal/ and tools/\n",
	})
	assertGorulintPasses(t, "skipped_directory_names_outside_source_trees_stay_skipped", resOutside)
}

func TestTier2_GoLint_AgentReadOnlyOSSurfacePassesAndEveryOtherSymbolIsRejected(t *testing.T) {
	t.Parallel()
	resRead := runGorulintFixture(t, map[string]string{
		"internal/agent/prompt.go": "package agent\n\nimport (\n\t\"os\"\n\to \"os\"\n)\n\nfunc read(name string, f *os.File) ([]byte, error) {\n\tinfo, err := os.Stat(name)\n\tif os.IsNotExist(err) || info.IsDir() {\n\t\treturn nil, err\n\t}\n\t_, _ = os.ReadDir(name)\n\t_, _ = os.UserHomeDir()\n\t_ = o.Getenv(\"HOME\")\n\tif f != nil {\n\t\tsub, _ := f.Stat()\n\t\t_ = sub\n\t}\n\treturn o.ReadFile(name)\n}\n",
	})
	assertGorulintPasses(t, "agent_read_only_os_surface_and_handles_handed_in", resRead)

	resGaps := runGorulintFixture(t, map[string]string{
		"internal/agent/gaps.go": "package agent\n\nimport \"os\"\n\nfunc gaps(dir, name string) error {\n\troot, _ := os.OpenRoot(dir)\n\t_ = os.Lchown(name, 0, 0)\n\t_, _ = os.MkdirTemp(\"\", \"x\")\n\t_ = os.CopyFS(dir, nil)\n\tfh, _ := os.Open(name)\n\t_ = os.OpenInRoot(dir, name)\n\t_, _ = os.OpenFile(name, os.O_WRONLY, 0)\n\t_ = os.WriteFile(name, nil, 0o600)\n\t_ = os.Setenv(\"GORU_X\", \"1\")\n\t_ = os.Stdout\n\treturn nil\n}\n",
	})
	rejected := []string{
		"internal/agent uses os.OpenRoot, which is not in the read-only os allow list",
		"internal/agent uses os.Lchown, which is not in the read-only os allow list",
		"internal/agent uses os.MkdirTemp, which is not in the read-only os allow list",
		"internal/agent uses os.CopyFS, which is not in the read-only os allow list",
		"internal/agent uses os.Open, which is not in the read-only os allow list",
		"internal/agent uses os.OpenInRoot, which is not in the read-only os allow list",
		"internal/agent uses os.OpenFile, which is not in the read-only os allow list",
		"internal/agent uses os.O_WRONLY, which is not in the read-only os allow list",
		"internal/agent uses os.WriteFile, which is not in the read-only os allow list",
		"internal/agent uses os.Setenv, which is not in the read-only os allow list",
		"internal/agent uses os.Stdout, which is not in the read-only os allow list",
	}
	assertGorulintReportsExactly(t, "agent_os_gaps_outside_the_allow_list", resGaps, "arch/no-direct-persistence", len(rejected))
	for _, want := range append(rejected, "report data through the agent callback so internal/runtime persists it through internal/store; extend readOnlyOSMembers in tools/gorulint/rules_persistence.go only with pure reads") {
		if !strings.Contains(resGaps.Combined, want) {
			t.Fatalf("agent_os_gaps_outside_the_allow_list: expected output to contain %q, got:\n%s", want, resGaps.Combined)
		}
	}
}

func TestTier2_GoLint_FatalRuleCoversDotImportsAndSyscallExit(t *testing.T) {
	t.Parallel()
	res := runGorulintFixture(t, map[string]string{
		"internal/llm/dot.go": "package llm\n\nimport (\n\t. \"log\"\n\t. \"os\"\n)\n\nfunc f(code int) {\n\tFatal(\"boom\")\n\tFatalf(\"code %d\", code)\n\tFatalln(\"boom\")\n\tExit(code)\n}\n",
		"internal/llm/sys.go": "package llm\n\nimport sys \"syscall\"\n\nfunc f(code int) { sys.Exit(code) }\n\nvar _ = sys.Exit\n",
	})
	assertGorulintReportsExactly(t, "dot_imported_and_syscall_exits", res, "arch/no-fatal-outside-main", 6)
	for _, want := range []string{
		"forbidden use of log.Fatal outside a package main main.go entrypoint",
		"forbidden use of log.Fatalf outside a package main main.go entrypoint",
		"forbidden use of log.Fatalln outside a package main main.go entrypoint",
		"forbidden use of os.Exit outside a package main main.go entrypoint",
		"forbidden use of syscall.Exit outside a package main main.go entrypoint",
	} {
		if !strings.Contains(res.Combined, want) || !strings.Contains(res.Combined, "Return an error to the caller instead of terminating the process directly; handle fatal errors in main.go") {
			t.Fatalf("dot_imported_and_syscall_exits: expected output to contain %q and the return-the-error fix, got:\n%s", want, res.Combined)
		}
	}

	resLogger := runGorulintFixture(t, map[string]string{
		"internal/runtime/r.go": "package runtime\n\nimport (\n\t\"log\"\n\t\"os\"\n)\n\ntype service struct{ *log.Logger }\n\nfunc (s *service) stop() {\n\tlogger := log.New(os.Stderr, \"\", 0)\n\tlogger.Fatal(\"a\")\n\tlogger.Fatalf(\"%s\", \"b\")\n\tlogger.Fatalln(\"c\")\n\ts.Logger.Fatalln(\"d\")\n\tlog.Default().Fatalln(\"e\")\n}\n",
	})
	assertGorulintReportsExactly(t, "logger_instances_and_embedded_loggers", resLogger, "arch/no-fatal-outside-main", 5)
	for _, want := range []string{
		"forbidden use of logger.Fatal outside a package main main.go entrypoint",
		"forbidden use of logger.Fatalf outside a package main main.go entrypoint",
		"forbidden use of logger.Fatalln outside a package main main.go entrypoint",
		"forbidden use of s.Logger.Fatalln outside a package main main.go entrypoint",
		"forbidden use of log.Default().Fatalln outside a package main main.go entrypoint",
	} {
		if !strings.Contains(resLogger.Combined, want) {
			t.Fatalf("logger_instances_and_embedded_loggers: expected output to contain %q, got:\n%s", want, resLogger.Combined)
		}
	}

	resMain := runGorulintFixture(t, map[string]string{
		"main.go": "package main\n\nimport (\n\t\"log\"\n\t\"os\"\n\t\"syscall\"\n)\n\nfunc main() {\n\tlog.Fatal(\"entrypoint may exit\")\n\tlog.New(os.Stderr, \"\", 0).Fatalf(\"so may a logger instance in main.go\")\n\t_ = os.Exit\n\t_ = syscall.Exit\n}\n",
	})
	assertGorulintPasses(t, "package_main_entrypoint_may_exit", resMain)
}

func TestTier2_GoLint_ArchitectureDocRejectsEmptyAndChecksSingleFileTargets(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{"empty": "", "whitespace_only": "\n  \n\t\n", "bom_only": "\xEF\xBB\xBF", "bom_and_carriage_returns": "\xEF\xBB\xBF\r\n\r", "carriage_returns_only": "\r\r"} {
		res := runGorulintFixture(t, map[string]string{
			"ARCHITECTURE.md":     content,
			"internal/agent/a.go": "package agent\n\nconst X = 1\n",
		})
		assertGorulintReportsExactly(t, "architecture_doc_"+name, res, "docs/architecture-max-lines", 1)
		if !strings.Contains(res.Combined, "ARCHITECTURE.md:1:1: [docs/architecture-max-lines] ARCHITECTURE.md is empty. Describe the layers, data flow, and conventions in under 100 lines") {
			t.Fatalf("architecture_doc_%s: unexpected output:\n%s", name, res.Combined)
		}
	}

	resPadded := runGorulintFixture(t, map[string]string{
		"ARCHITECTURE.md":     "\n\n# Architecture\n\nLayers: server -> runtime -> {agent, store, llm, tool} -> llm.\n\n",
		"internal/agent/a.go": "package agent\n\nconst X = 1\n",
	})
	assertGorulintPasses(t, "architecture_doc_with_leading_blank_lines", resPadded)

	fixtureDir := t.TempDir()
	writeFixtureFiles(t, fixtureDir, map[string]string{
		"go.mod":              "module goru\n\ngo 1.26\n",
		"internal/store/s.go": "package store\n\nconst X = 1\n",
		"sub/go.mod":          "module goru/sub\n\ngo 1.26\n",
		"sub/ARCHITECTURE.md": defaultArchitectureDoc,
		"sub/sub.go":          "package sub\n\nconst Y = 1\n",
	})
	resFile := runCmd(t, fixtureDir, nil, "", 30*time.Second, ensureGorulintBinary(t), "internal/store/s.go")
	assertGorulintReportsExactly(t, "architecture_doc_checked_for_a_single_go_file_target", resFile, "docs/architecture-max-lines", 1)
	if !strings.Contains(resFile.Combined, "ARCHITECTURE.md is missing. Add it next to go.mod and describe the layers, data flow, and conventions in under 100 lines") {
		t.Fatalf("architecture_doc_checked_for_a_single_go_file_target: unexpected output:\n%s", resFile.Combined)
	}

	resNested := runCmd(t, fixtureDir, nil, "", 30*time.Second, ensureGorulintBinary(t), "sub/sub.go")
	assertGorulintPasses(t, "architecture_doc_of_a_nested_module_with_its_own_doc", resNested)
}
