package main

import (
	"fmt"
	"go/ast"
	"strings"
)

func checkNoInternalImportOutsideLayers(ctx fileContext) []Violation {
	if ctx.relPath == "main.go" || strings.HasPrefix(ctx.relPath, "internal/") {
		return nil
	}

	internalPkg := ctx.modulePath + "/internal"
	var violations []Violation
	for _, imp := range collectImports(ctx.file) {
		if imp.path != internalPkg && !strings.HasPrefix(imp.path, internalPkg+"/") {
			continue
		}
		pos := ctx.fset.Position(imp.spec.Path.Pos())
		violations = append(violations, Violation{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/no-internal-import-outside-layers",
			Message: fmt.Sprintf("%s imports %s from outside the layer DAG", ctx.displayPath, imp.path),
			Fix:     "Only main.go and the registered internal layers may import internal packages; move the code under internal/ and register it in allowedLayerImports of tools/gorulint/rules_arch.go",
		})
	}
	return violations
}

var filesystemMutatingOSSymbols = map[string]bool{
	"Create":     true,
	"CreateTemp": true,
	"OpenFile":   true,
	"WriteFile":  true,
	"Mkdir":      true,
	"MkdirAll":   true,
	"Remove":     true,
	"RemoveAll":  true,
	"Rename":     true,
	"Chmod":      true,
	"Chown":      true,
	"Truncate":   true,
	"Symlink":    true,
	"Link":       true,
}

func checkNoDirectPersistence(ctx fileContext) []Violation {
	if ctx.layer != "agent" || ctx.isTest {
		return nil
	}
	osScope := importScopeFor(ctx.file, "os")

	var violations []Violation
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		var symbol string
		switch node := n.(type) {
		case *ast.SelectorExpr:
			pkg, ok := node.X.(*ast.Ident)
			if !ok || !osScope.names[pkg.Name] || !filesystemMutatingOSSymbols[node.Sel.Name] {
				return true
			}
			symbol = node.Sel.Name
		case *ast.CallExpr:
			fn, ok := node.Fun.(*ast.Ident)
			if !ok || !osScope.dot || !filesystemMutatingOSSymbols[fn.Name] {
				return true
			}
			symbol = fn.Name
		default:
			return true
		}
		pos := ctx.fset.Position(n.Pos())
		violations = append(violations, Violation{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/no-direct-persistence",
			Message: fmt.Sprintf("internal/agent writes the filesystem directly through os.%s", symbol),
			Fix:     "Report the data through the agent callback and let internal/runtime persist it through internal/store",
		})
		return true
	})
	return violations
}
