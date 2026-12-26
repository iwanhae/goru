package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

var errorLogFunctions = map[string]bool{
	"Print":   true,
	"Printf":  true,
	"Println": true,
}

func isErrorVariableName(name string) bool {
	lower := strings.ToLower(name)
	return lower == "e" || strings.HasPrefix(lower, "err") || strings.HasSuffix(lower, "err") || strings.HasSuffix(lower, "error")
}

func errorIdentComparedToNil(expr ast.Expr) *ast.Ident {
	switch node := expr.(type) {
	case *ast.ParenExpr:
		return errorIdentComparedToNil(node.X)
	case *ast.BinaryExpr:
		if node.Op == token.LAND || node.Op == token.LOR {
			if ident := errorIdentComparedToNil(node.X); ident != nil {
				return ident
			}
			return errorIdentComparedToNil(node.Y)
		}
		if node.Op == token.NEQ {
			if left, ok := node.X.(*ast.Ident); ok && isErrorVariableName(left.Name) && isNilIdent(node.Y) {
				return left
			}
			if right, ok := node.Y.(*ast.Ident); ok && isErrorVariableName(right.Name) && isNilIdent(node.X) {
				return right
			}
		}
	}
	return nil
}

func isNilIdent(expr ast.Expr) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == "nil"
}

func functionDisplayName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return fn.Name.Name
	}
	recv := types.ExprString(fn.Recv.List[0].Type)
	if _, isPointer := fn.Recv.List[0].Type.(*ast.StarExpr); isPointer {
		recv = "(" + recv + ")"
	}
	return recv + "." + fn.Name.Name
}

func isImportedFunctionCall(call *ast.CallExpr, scope importScope, functions map[string]bool) bool {
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		pkg, ok := fun.X.(*ast.Ident)
		return ok && scope.names[pkg.Name] && functions[fun.Sel.Name]
	case *ast.Ident:
		return scope.dot && functions[fun.Name]
	}
	return false
}

func isErrorLogCall(call *ast.CallExpr, logScope importScope) bool {
	return isImportedFunctionCall(call, logScope, errorLogFunctions)
}

var processExitOSFunctions = map[string]bool{
	"Exit": true,
}

func isProcessExitCall(call *ast.CallExpr, osScope importScope) bool {
	if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == "panic" {
		return true
	}
	return isImportedFunctionCall(call, osScope, processExitOSFunctions)
}

func bodyLogsErrorWithoutLeaving(body *ast.BlockStmt, logScope, osScope importScope) bool {
	logs, leaves := false, false
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		switch node := n.(type) {
		case *ast.ReturnStmt:
			leaves = true
		case *ast.BranchStmt:
			leaves = true
		case *ast.CallExpr:
			if isErrorLogCall(node, logScope) {
				logs = true
			}
			if isProcessExitCall(node, osScope) {
				leaves = true
			}
		}
		return !logs || !leaves
	})
	return logs && !leaves
}

func checkNoSwallowedError(ctx fileContext) []Violation {
	if ctx.isTest || !strings.HasPrefix(ctx.relPath, "internal/") {
		return nil
	}
	logScope := importScopeFor(ctx.file, "log")
	if len(logScope.names) == 0 && !logScope.dot {
		return nil
	}
	osScope := importScopeFor(ctx.file, "os")

	var violations []Violation
	for _, decl := range ctx.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			ifStmt, ok := n.(*ast.IfStmt)
			if !ok || errorIdentComparedToNil(ifStmt.Cond) == nil {
				return true
			}
			if !bodyLogsErrorWithoutLeaving(ifStmt.Body, logScope, osScope) {
				return true
			}
			pos := ctx.fset.Position(ifStmt.If)
			violations = append(violations, Violation{
				File:    ctx.displayPath,
				Line:    pos.Line,
				Col:     pos.Column,
				Rule:    "arch/no-swallowed-error",
				Message: fmt.Sprintf("%s logs the error without returning it", functionDisplayName(fn)),
				Fix:     "Return the error to the caller; only main.go may log and continue",
			})
			return true
		})
	}
	return violations
}
