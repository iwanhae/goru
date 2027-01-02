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

const (
	noSwallowedErrorRule = "arch/no-swallowed-error"
	noSwallowedErrorFix  = "Return the error to the caller; skip-and-continue in list/load loops and a bare return are accepted and reviewed by hand; only an error that is returned, or a panic/exit, counts as handled"
)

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
		return scope.selects(fun, functions)
	case *ast.Ident:
		return scope.dot && functions[fun.Name]
	}
	return false
}

func isErrorLogCall(call *ast.CallExpr, logScope importScope) bool {
	return isImportedFunctionCall(call, logScope, errorLogFunctions)
}

func isProcessExitCall(call *ast.CallExpr, osScope, logScope importScope) bool {
	if isImportedFunctionCall(call, osScope, processExitNames) {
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

func returnsOnlyNil(ret *ast.ReturnStmt) bool {
	if len(ret.Results) == 0 {
		return false
	}
	for _, result := range ret.Results {
		if !isNilIdent(result) {
			return false
		}
	}
	return true
}

func unwrapLabel(stmt ast.Stmt) ast.Stmt {
	for {
		labeled, ok := stmt.(*ast.LabeledStmt)
		if !ok {
			return stmt
		}
		stmt = labeled.Stmt
	}
}

func isLoopStatement(stmt ast.Stmt) bool {
	switch unwrapLabel(stmt).(type) {
	case *ast.ForStmt, *ast.RangeStmt:
		return true
	}
	return false
}

type exitKind int

const (
	fallsThrough exitKind = iota
	leaves
	terminates
)

type branchTarget int

const (
	unbound branchTarget = iota
	loopTarget
	otherTarget
)

func resolveBranch(branch *ast.BranchStmt, ancestors []ast.Node) branchTarget {
	if branch.Tok != token.BREAK && branch.Tok != token.CONTINUE {
		return unbound
	}
	for i := len(ancestors) - 1; i >= 0; i-- {
		switch typed := ancestors[i].(type) {
		case *ast.FuncLit:
			return unbound
		case *ast.LabeledStmt:
			if branch.Label != nil && typed.Label.Name == branch.Label.Name {
				if isLoopStatement(typed.Stmt) {
					return loopTarget
				}
				return otherTarget
			}
		case *ast.ForStmt, *ast.RangeStmt:
			return loopTarget
		case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			if branch.Tok == token.BREAK {
				return otherTarget
			}
		}
	}
	return unbound
}

type swallowedErrorChecker struct {
	ctx        fileContext
	fn         *ast.FuncDecl
	logScope   importScope
	osScope    importScope
	violations []Violation
}

func containerIndex(chain []ast.Node, from int) int {
	for i := from; i >= 0; i-- {
		switch chain[i].(type) {
		case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause:
			return i
		}
	}
	return -1
}

func containedStatements(node ast.Node) []ast.Stmt {
	switch container := node.(type) {
	case *ast.BlockStmt:
		return container.List
	case *ast.CaseClause:
		return container.Body
	case *ast.CommClause:
		return container.Body
	}
	return nil
}

func statementsAfter(container, member ast.Node) []ast.Stmt {
	list := containedStatements(container)
	for i, stmt := range list {
		if stmt == member {
			return list[i+1:]
		}
	}
	return nil
}

func followingStatements(chain []ast.Node) []ast.Stmt {
	i := containerIndex(chain, len(chain)-2)
	if i < 0 {
		return nil
	}
	return statementsAfter(chain[i], chain[i+1])
}

func (c *swallowedErrorChecker) exitsControl(stmts []ast.Stmt, inner, outer []ast.Node) exitKind {
	for _, stmt := range stmts {
		switch typed := unwrapLabel(stmt).(type) {
		case *ast.ReturnStmt:
			if returnsOnlyNil(typed) {
				return terminates
			}
			return leaves
		case *ast.BranchStmt:
			if resolveBranch(typed, inner) == unbound && resolveBranch(typed, outer) == loopTarget {
				return leaves
			}
		case *ast.ExprStmt:
			if call, ok := typed.X.(*ast.CallExpr); ok && isProcessExitCall(call, c.osScope, c.logScope) {
				return leaves
			}
		}
	}
	return fallsThrough
}

func (c *swallowedErrorChecker) leavesAfterLog(chain, path []ast.Node) bool {
	outer := chain[:len(chain)-1]
	for i := containerIndex(path, len(path)-1); i >= 0; i = containerIndex(path, i-1) {
		kind := c.exitsControl(statementsAfter(path[i], path[i+1]), path[:i+1], outer)
		if kind != fallsThrough {
			return kind == leaves
		}
	}
	return c.exitsControl(followingStatements(chain), nil, outer) == leaves
}

func (c *swallowedErrorChecker) checkIfStatement(ifStmt *ast.IfStmt, stack []ast.Node) {
	if errorIdentComparedToNil(ifStmt.Cond) == nil {
		return
	}
	chain := append(slices.Clip(stack), ifStmt)
	swallowed := false
	ast.PreorderStack(ifStmt.Body, []ast.Node{ifStmt.Body}, func(n ast.Node, path []ast.Node) bool {
		switch typed := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if isErrorLogCall(typed, c.logScope) {
				swallowed = !c.leavesAfterLog(chain, path)
			}
		}
		return !swallowed
	})
	if swallowed {
		c.violations = append(c.violations, c.ctx.violation(ifStmt.If, noSwallowedErrorRule,
			fmt.Sprintf("%s logs the error without returning it", functionDisplayName(c.fn)),
			noSwallowedErrorFix))
	}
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
	logScope := importScopeFor(ctx.imports, "log")
	if len(logScope.names) == 0 && !logScope.dot {
		return nil
	}
	checker := swallowedErrorChecker{ctx: ctx, logScope: logScope, osScope: importScopeFor(ctx.imports, "os")}
	for _, decl := range ctx.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		checker.checkFunction(fn)
	}
	return checker.violations
}
