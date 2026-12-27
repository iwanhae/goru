package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

var errorLogFunctions = map[string]bool{
	"Print":   true,
	"Printf":  true,
	"Println": true,
}

var processExitOSFunctions = map[string]bool{
	"Exit": true,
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

func isProcessExitCall(call *ast.CallExpr, osScope, logScope importScope) bool {
	if isImportedFunctionCall(call, osScope, processExitOSFunctions) {
		return true
	}
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name == "panic" || (logScope.dot && fatalMethods[fun.Name])
	case *ast.SelectorExpr:
		return fatalMethods[fun.Sel.Name]
	}
	return false
}

func bodyLogsError(body *ast.BlockStmt, logScope importScope) bool {
	logs := false
	ast.Inspect(body, func(n ast.Node) bool {
		switch typed := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if isErrorLogCall(typed, logScope) {
				logs = true
			}
		}
		return !logs
	})
	return logs
}

func mentionsIdent(expr ast.Expr, name string) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		switch typed := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.SelectorExpr:
			found = mentionsIdent(typed.X, name)
			return false
		case *ast.Ident:
			if typed.Name == name {
				found = true
			}
		}
		return !found
	})
	return found
}

func returnsErrorValue(ret *ast.ReturnStmt, errName string) bool {
	if len(ret.Results) == 0 {
		return true
	}
	for _, result := range ret.Results {
		if mentionsIdent(result, errName) {
			return true
		}
	}
	return false
}

func isLoopStatement(stmt ast.Stmt) bool {
	for {
		labeled, ok := stmt.(*ast.LabeledStmt)
		if !ok {
			break
		}
		stmt = labeled.Stmt
	}
	switch stmt.(type) {
	case *ast.ForStmt, *ast.RangeStmt:
		return true
	}
	return false
}

type swallowedErrorChecker struct {
	ctx        fileContext
	fn         *ast.FuncDecl
	logScope   importScope
	osScope    importScope
	violations []Violation
}

func branchLeavesControl(branch *ast.BranchStmt, ancestors []ast.Node) bool {
	if branch.Tok != token.BREAK && branch.Tok != token.CONTINUE {
		return false
	}
	for i := len(ancestors) - 1; i >= 0; i-- {
		switch typed := ancestors[i].(type) {
		case *ast.FuncLit:
			return false
		case *ast.LabeledStmt:
			if branch.Label != nil && typed.Label.Name == branch.Label.Name {
				return isLoopStatement(typed.Stmt)
			}
		case *ast.ForStmt, *ast.RangeStmt:
			return true
		case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			if branch.Tok == token.BREAK {
				return false
			}
		}
	}
	return false
}

func (c *swallowedErrorChecker) controlLeaves(stmts []ast.Stmt, ancestors []ast.Node, errName string) bool {
	leaves := false
	ast.PreorderStack(&ast.BlockStmt{List: stmts}, ancestors, func(n ast.Node, stack []ast.Node) bool {
		if leaves {
			return false
		}
		switch typed := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			leaves = returnsErrorValue(typed, errName)
		case *ast.BranchStmt:
			leaves = branchLeavesControl(typed, stack)
		case *ast.ExprStmt:
			if call, ok := typed.X.(*ast.CallExpr); ok {
				leaves = isProcessExitCall(call, c.osScope, c.logScope)
			}
		}
		return !leaves
	})
	return leaves
}

func followingStatements(chain []ast.Node) []ast.Stmt {
	for i := len(chain) - 2; i >= 0; i-- {
		var list []ast.Stmt
		switch container := chain[i].(type) {
		case *ast.BlockStmt:
			list = container.List
		case *ast.CaseClause:
			list = container.Body
		case *ast.CommClause:
			list = container.Body
		default:
			continue
		}
		for j, stmt := range list {
			if ast.Node(stmt) == chain[i+1] {
				return list[j+1:]
			}
		}
		return nil
	}
	return nil
}

func (c *swallowedErrorChecker) leavesAfterLogging(ifStmt *ast.IfStmt, chain []ast.Node, errName string) bool {
	if c.controlLeaves(ifStmt.Body.List, chain, errName) {
		return true
	}
	return c.controlLeaves(followingStatements(chain), chain, errName)
}

func (c *swallowedErrorChecker) checkIfStatement(ifStmt *ast.IfStmt, stack []ast.Node) {
	errIdent := errorIdentComparedToNil(ifStmt.Cond)
	if errIdent == nil || !bodyLogsError(ifStmt.Body, c.logScope) {
		return
	}
	chain := append(slices.Clip(stack), ifStmt)
	if c.leavesAfterLogging(ifStmt, chain, errIdent.Name) {
		return
	}
	c.violations = append(c.violations, c.ctx.violation(ifStmt.If, "arch/no-swallowed-error",
		fmt.Sprintf("%s logs the error without returning it", functionDisplayName(c.fn)),
		"Return the error to the caller; only main.go may log and continue"))
}

func (c *swallowedErrorChecker) checkFunction(fn *ast.FuncDecl) {
	c.fn = fn
	ast.PreorderStack(fn.Body, nil, func(n ast.Node, stack []ast.Node) bool {
		if ifStmt, ok := n.(*ast.IfStmt); ok {
			c.checkIfStatement(ifStmt, stack)
		}
		return true
	})
}

func checkNoSwallowedError(ctx fileContext) []Violation {
	if ctx.isTest || !strings.HasPrefix(ctx.relPath, "internal/") {
		return nil
	}
	logScope := importScopeFor(ctx.file, "log")
	if len(logScope.names) == 0 && !logScope.dot {
		return nil
	}
	checker := swallowedErrorChecker{ctx: ctx, logScope: logScope, osScope: importScopeFor(ctx.file, "os")}
	for _, decl := range ctx.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		checker.checkFunction(fn)
	}
	return checker.violations
}
