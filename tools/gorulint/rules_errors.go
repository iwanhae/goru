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

func labelledLoops(body *ast.BlockStmt) map[string]bool {
	labels := make(map[string]bool)
	ast.Inspect(body, func(n ast.Node) bool {
		switch typed := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.LabeledStmt:
			labels[typed.Label.Name] = isLoopStatement(typed.Stmt)
		}
		return true
	})
	return labels
}

func branchBoundToLoop(branch *ast.BranchStmt, stack []ast.Stmt, labels map[string]bool) bool {
	if branch.Label != nil {
		return labels[branch.Label.Name]
	}
	for i := len(stack) - 1; i >= 0; i-- {
		switch stack[i].(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			return true
		case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			return false
		}
	}
	return false
}

type statementVisitor func(stmt ast.Stmt, stack []ast.Stmt, labels map[string]bool)

type statementWalker struct {
	visit         statementVisitor
	enterFuncLits bool
}

func (w statementWalker) walkFunctionBody(body *ast.BlockStmt) {
	w.walkList(body.List, []ast.Stmt{body}, labelledLoops(body))
}

func (w statementWalker) walkList(list []ast.Stmt, stack []ast.Stmt, labels map[string]bool) {
	for _, stmt := range list {
		w.visit(stmt, stack, labels)
		if w.enterFuncLits {
			w.walkFuncLits(stmt)
		}
		w.walkChildren(stmt, stack, labels)
	}
}

func (w statementWalker) walkFuncLits(node ast.Node) {
	ast.Inspect(node, func(n ast.Node) bool {
		switch typed := n.(type) {
		case *ast.FuncLit:
			w.walkFunctionBody(typed.Body)
			return false
		case ast.Stmt:
			return n == node
		}
		return true
	})
}

func statementBody(stmt ast.Stmt) *ast.BlockStmt {
	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		return typed
	case *ast.ForStmt:
		return typed.Body
	case *ast.RangeStmt:
		return typed.Body
	case *ast.SwitchStmt:
		return typed.Body
	case *ast.TypeSwitchStmt:
		return typed.Body
	case *ast.SelectStmt:
		return typed.Body
	}
	return nil
}

func (w statementWalker) walkChildren(stmt ast.Stmt, stack []ast.Stmt, labels map[string]bool) {
	inner := append(slices.Clone(stack), stmt)
	switch node := stmt.(type) {
	case *ast.LabeledStmt:
		w.walkList([]ast.Stmt{node.Stmt}, inner, labels)
	case *ast.IfStmt:
		w.walkList(node.Body.List, append(inner, node.Body), labels)
		if node.Else != nil {
			w.walkList([]ast.Stmt{node.Else}, inner, labels)
		}
	case *ast.CaseClause:
		w.walkList(node.Body, inner, labels)
	case *ast.CommClause:
		if node.Comm != nil {
			w.walkList([]ast.Stmt{node.Comm}, inner, labels)
		}
		w.walkList(node.Body, inner, labels)
	default:
		if body := statementBody(stmt); body != nil {
			w.walkList(body.List, append(inner, body), labels)
		}
	}
}

func statementsFollowing(stmt ast.Stmt, stack []ast.Stmt) ([]ast.Stmt, bool) {
	if len(stack) == 0 {
		return nil, false
	}
	anchor, container := stmt, stack[len(stack)-1]
	if labeled, ok := container.(*ast.LabeledStmt); ok {
		if len(stack) < 2 {
			return nil, false
		}
		anchor, container = labeled, stack[len(stack)-2]
	}
	var list []ast.Stmt
	switch typed := container.(type) {
	case *ast.BlockStmt:
		list = typed.List
	case *ast.CaseClause:
		list = typed.Body
	case *ast.CommClause:
		list = typed.Body
	default:
		return nil, false
	}
	for i, candidate := range list {
		if candidate == anchor {
			return list[i+1:], true
		}
	}
	return nil, false
}

type errorExitVisitor struct {
	osScope importScope
	errName string
	leaves  bool
}

func (v *errorExitVisitor) visit(stmt ast.Stmt, stack []ast.Stmt, labels map[string]bool) {
	if v.leaves {
		return
	}
	switch node := stmt.(type) {
	case *ast.ReturnStmt:
		v.leaves = returnsErrorValue(node, v.errName)
	case *ast.BranchStmt:
		if node.Tok == token.CONTINUE {
			v.leaves = true
		}
		if node.Tok == token.BREAK {
			v.leaves = branchBoundToLoop(node, stack, labels)
		}
	case *ast.ExprStmt:
		if call, ok := node.X.(*ast.CallExpr); ok && isProcessExitCall(call, v.osScope) {
			v.leaves = true
		}
	}
}

type swallowedErrorChecker struct {
	ctx        fileContext
	fn         *ast.FuncDecl
	logScope   importScope
	osScope    importScope
	violations []Violation
}

func (c *swallowedErrorChecker) leavesAfterLogging(ifStmt *ast.IfStmt, stack []ast.Stmt, errName string, labels map[string]bool) bool {
	exit := &errorExitVisitor{osScope: c.osScope, errName: errName}
	walker := statementWalker{visit: exit.visit}
	walker.walkList(ifStmt.Body.List, stack, labels)
	if exit.leaves {
		return true
	}
	following, ok := statementsFollowing(ifStmt, stack)
	if !ok {
		return false
	}
	walker.walkList(following, stack, labels)
	return exit.leaves
}

func (c *swallowedErrorChecker) visit(stmt ast.Stmt, stack []ast.Stmt, labels map[string]bool) {
	ifStmt, ok := stmt.(*ast.IfStmt)
	if !ok {
		return
	}
	errIdent := errorIdentComparedToNil(ifStmt.Cond)
	if errIdent == nil || !bodyLogsError(ifStmt.Body, c.logScope) {
		return
	}
	if c.leavesAfterLogging(ifStmt, stack, errIdent.Name, labels) {
		return
	}
	pos := c.ctx.fset.Position(ifStmt.If)
	c.violations = append(c.violations, Violation{
		File:    c.ctx.displayPath,
		Line:    pos.Line,
		Col:     pos.Column,
		Rule:    "arch/no-swallowed-error",
		Message: fmt.Sprintf("%s logs the error without returning it", functionDisplayName(c.fn)),
		Fix:     "Return the error to the caller; only main.go may log and continue",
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
	checker := &swallowedErrorChecker{ctx: ctx, logScope: logScope, osScope: importScopeFor(ctx.file, "os")}
	walker := statementWalker{visit: checker.visit, enterFuncLits: true}
	for _, decl := range ctx.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		checker.fn = fn
		walker.walkFunctionBody(fn.Body)
	}
	return checker.violations
}
