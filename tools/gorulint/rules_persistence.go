package main

import (
	"fmt"
	"go/ast"
)

var readOnlyOSMembers = map[string]bool{
	"Args":                true,
	"DevNull":             true,
	"DirEntry":            true,
	"DirFS":               true,
	"Environ":             true,
	"ErrClosed":           true,
	"ErrDeadlineExceeded": true,
	"ErrExist":            true,
	"ErrInvalid":          true,
	"ErrNoDeadline":       true,
	"ErrNoHandle":         true,
	"ErrNotExist":         true,
	"ErrPermission":       true,
	"ErrProcessDone":      true,
	"Executable":          true,
	"Expand":              true,
	"ExpandEnv":           true,
	"File":                true,
	"FileInfo":            true,
	"FileMode":            true,
	"Getegid":             true,
	"Getenv":              true,
	"Geteuid":             true,
	"Getgid":              true,
	"Getgroups":           true,
	"Getpagesize":         true,
	"Getpid":              true,
	"Getppid":             true,
	"Getuid":              true,
	"Getwd":               true,
	"Hostname":            true,
	"IsExist":             true,
	"IsNotExist":          true,
	"IsPathSeparator":     true,
	"IsPermission":        true,
	"IsTimeout":           true,
	"LookupEnv":           true,
	"Lstat":               true,
	"ModeAppend":          true,
	"ModeCharDevice":      true,
	"ModeDevice":          true,
	"ModeDir":             true,
	"ModeExclusive":       true,
	"ModeIrregular":       true,
	"ModeNamedPipe":       true,
	"ModePerm":            true,
	"ModeSetgid":          true,
	"ModeSetuid":          true,
	"ModeSocket":          true,
	"ModeSticky":          true,
	"ModeSymlink":         true,
	"ModeTemporary":       true,
	"ModeType":            true,
	"NewSyscallError":     true,
	"PathListSeparator":   true,
	"PathSeparator":       true,
	"ReadDir":             true,
	"ReadFile":            true,
	"Readlink":            true,
	"Root":                true,
	"SameFile":            true,
	"Stat":                true,
	"TempDir":             true,
	"UserCacheDir":        true,
	"UserConfigDir":       true,
	"UserHomeDir":         true,
}

var agentForbiddenImports = map[string]bool{
	"os/exec": true,
	"syscall": true,
}

const (
	noDirectPersistenceRule = "arch/no-direct-persistence"
	noDirectPersistenceFix  = "Keep internal/agent free of filesystem, environment, and process side effects: report data through the agent callback so internal/runtime persists it through internal/store; extend readOnlyOSMembers in tools/gorulint/rules_persistence.go only with pure reads"
	noSideEffectImportFix   = "Keep internal/agent free of filesystem, environment, and process side effects: report data through the agent callback so internal/runtime persists it through internal/store and run subprocesses or syscalls through the tool registry in internal/tool"
)

func checkNoDirectPersistence(ctx fileContext) []Violation {
	if ctx.layer != "agent" || ctx.isTest {
		return nil
	}
	var violations []Violation
	for _, imp := range collectImports(ctx.file) {
		if imp.path == "os" && imp.localName == "." {
			return []Violation{ctx.violation(imp.spec.Pos(), noDirectPersistenceRule,
				`internal/agent must not dot-import "os" because bare names bypass the read-only allow list`,
				"Import os under its package name so every os member stays visible to the read-only allow list")}
		}
		if agentForbiddenImports[imp.path] {
			violations = append(violations, ctx.violation(imp.spec.Pos(), noDirectPersistenceRule,
				fmt.Sprintf("internal/agent imports %q, which reaches filesystem, environment, or process state outside the read-only os allow list", imp.path),
				noSideEffectImportFix))
		}
	}
	osScope := importScopeFor(ctx.file, "os")
	if len(osScope.names) == 0 {
		return violations
	}
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && osScope.names[pkg.Name] && !readOnlyOSMembers[sel.Sel.Name] {
			violations = append(violations, ctx.violation(sel.Pos(), noDirectPersistenceRule,
				fmt.Sprintf("internal/agent uses os.%s, which is not in the read-only os allow list", sel.Sel.Name),
				noDirectPersistenceFix))
		}
		return true
	})
	return violations
}
