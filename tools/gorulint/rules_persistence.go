package main

import (
	"fmt"
	"go/ast"
	"strings"
)

var readOnlyOSMembers = map[string]bool{
	"Open":        true,
	"ReadFile":    true,
	"Stat":        true,
	"UserHomeDir": true,
}

var agentForbiddenImports = map[string]bool{
	"io/ioutil": true,
	"net":       true,
	"os/exec":   true,
	"syscall":   true,
}

var agentForbiddenImportPrefixes = []string{"net/", "syscall/"}

func isAgentForbiddenImport(path string) bool {
	if agentForbiddenImports[path] {
		return true
	}
	for _, prefix := range agentForbiddenImportPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

const (
	noDirectPersistenceRule = "arch/no-direct-persistence"
	noDirectPersistenceFix  = "Keep internal/agent free of filesystem, environment, and process side effects: report data through the agent callback so internal/runtime persists it through internal/store; extend readOnlyOSMembers in tools/gorulint/rules_persistence.go only with pure reads"
	noSideEffectImportFix   = "Keep internal/agent free of filesystem, network, environment, and process side effects: report data through the agent callback so internal/runtime persists it through internal/store, reach the network through internal/llm, and run subprocesses or syscalls through the tool registry in internal/tool"
)

func checkNoDirectPersistence(ctx fileContext) []Violation {
	if ctx.layer != "agent" || ctx.isTest {
		return nil
	}
	var violations []Violation
	for _, imp := range ctx.imports {
		if imp.path == "os" && imp.localName == "." {
			return []Violation{ctx.violation(imp.spec.Pos(), noDirectPersistenceRule,
				`internal/agent must not dot-import "os" because bare names bypass the read-only allow list`,
				"Import os under its package name so every os member stays visible to the read-only allow list")}
		}
		if isAgentForbiddenImport(imp.path) {
			violations = append(violations, ctx.violation(imp.spec.Pos(), noDirectPersistenceRule,
				fmt.Sprintf("internal/agent imports %q, which reaches filesystem, network, environment, or process state outside the read-only os allow list", imp.path),
				noSideEffectImportFix))
		}
	}
	osScope := importScopeFor(ctx.imports, "os")
	if len(osScope.names) == 0 {
		return violations
	}
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || !osScope.qualifies(sel.X) || readOnlyOSMembers[sel.Sel.Name] {
			return true
		}
		violations = append(violations, ctx.violation(sel.Pos(), noDirectPersistenceRule,
			fmt.Sprintf("internal/agent uses os.%s, which is not in the read-only os allow list", sel.Sel.Name),
			noDirectPersistenceFix))
		return true
	})
	return violations
}
