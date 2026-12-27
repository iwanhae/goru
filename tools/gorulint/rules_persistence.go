package main

import (
	"fmt"
	"go/ast"
	"go/token"
)

var readOnlyOSFunctions = map[string]bool{
	"DirFS":           true,
	"Environ":         true,
	"Executable":      true,
	"Expand":          true,
	"ExpandEnv":       true,
	"Getegid":         true,
	"Getenv":          true,
	"Geteuid":         true,
	"Getgid":          true,
	"Getgroups":       true,
	"Getpagesize":     true,
	"Getpid":          true,
	"Getppid":         true,
	"Getuid":          true,
	"Getwd":           true,
	"Hostname":        true,
	"IsExist":         true,
	"IsNotExist":      true,
	"IsPathSeparator": true,
	"IsPermission":    true,
	"IsTimeout":       true,
	"LookupEnv":       true,
	"Lstat":           true,
	"NewSyscallError": true,
	"Open":            true,
	"OpenInRoot":      true,
	"ReadDir":         true,
	"ReadFile":        true,
	"Readlink":        true,
	"SameFile":        true,
	"Stat":            true,
	"TempDir":         true,
	"UserCacheDir":    true,
	"UserConfigDir":   true,
	"UserHomeDir":     true,
}

var readOnlyOSValues = map[string]bool{
	"Args":                true,
	"DevNull":             true,
	"DirEntry":            true,
	"ErrClosed":           true,
	"ErrDeadlineExceeded": true,
	"ErrExist":            true,
	"ErrInvalid":          true,
	"ErrNoDeadline":       true,
	"ErrNoHandle":         true,
	"ErrNotExist":         true,
	"ErrPermission":       true,
	"ErrProcessDone":      true,
	"File":                true,
	"FileInfo":            true,
	"FileMode":            true,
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
	"O_APPEND":            true,
	"O_CLOEXEC":           true,
	"O_CREATE":            true,
	"O_EXCL":              true,
	"O_RDONLY":            true,
	"O_RDWR":              true,
	"O_SYNC":              true,
	"O_TRUNC":             true,
	"O_WRONLY":            true,
	"PathListSeparator":   true,
	"PathSeparator":       true,
	"Root":                true,
	"SEEK_CUR":            true,
	"SEEK_END":            true,
	"SEEK_SET":            true,
	"Stderr":              true,
	"Stdin":               true,
	"Stdout":              true,
}

var readOnlyOSHandleMethods = map[string]bool{
	"Close":           true,
	"Fd":              true,
	"Lstat":           true,
	"Name":            true,
	"Open":            true,
	"Read":            true,
	"ReadAt":          true,
	"ReadDir":         true,
	"ReadFile":        true,
	"Readlink":        true,
	"Readdir":         true,
	"Readdirnames":    true,
	"Seek":            true,
	"SetDeadline":     true,
	"SetReadDeadline": true,
	"Stat":            true,
	"WriteTo":         true,
}

var osHandleFunctions = map[string]bool{
	"Create":     true,
	"CreateTemp": true,
	"Open":       true,
	"OpenFile":   true,
	"OpenInRoot": true,
}

var osHandleTypes = map[string]bool{
	"File": true,
	"Root": true,
}

const noDirectPersistenceFix = "Keep internal/agent free of filesystem, environment, and process side effects: report data through the agent callback so internal/runtime persists it through internal/store; extend readOnlyOSFunctions or readOnlyOSValues in tools/gorulint/rules_persistence.go only with pure reads"

type osHandleNames struct {
	vars   map[string]string
	fields map[string]string
}

func newOSHandleNames() osHandleNames {
	return osHandleNames{vars: make(map[string]string), fields: make(map[string]string)}
}

func (n osHandleNames) merged(other osHandleNames) osHandleNames {
	combined := newOSHandleNames()
	for name, kind := range n.vars {
		combined.vars[name] = kind
	}
	for name, kind := range other.vars {
		combined.vars[name] = kind
	}
	for name, kind := range n.fields {
		combined.fields[name] = kind
	}
	for name, kind := range other.fields {
		combined.fields[name] = kind
	}
	return combined
}

func (n osHandleNames) handleType(expr ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.Ident:
		return n.vars[typed.Name]
	case *ast.SelectorExpr:
		return n.fields[typed.Sel.Name]
	case *ast.StarExpr:
		return n.handleType(typed.X)
	}
	return ""
}

func unwrapOSExpr(expr ast.Expr) ast.Expr {
	for {
		switch typed := expr.(type) {
		case *ast.StarExpr:
			expr = typed.X
		case *ast.ParenExpr:
			expr = typed.X
		default:
			return expr
		}
	}
}

func osMemberCall(call *ast.CallExpr, osScope importScope) (string, bool) {
	fun, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	pkg, ok := fun.X.(*ast.Ident)
	return fun.Sel.Name, ok && osScope.names[pkg.Name]
}

func osHandleType(expr ast.Expr, osScope importScope) string {
	typed, ok := unwrapOSExpr(expr).(*ast.SelectorExpr)
	if !ok || !osHandleTypes[typed.Sel.Name] {
		return ""
	}
	pkg, ok := typed.X.(*ast.Ident)
	if ok && osScope.names[pkg.Name] {
		return typed.Sel.Name
	}
	return ""
}

type osHandleProducer struct {
	kind     string
	resultAt int
}

func osHandleCallType(expr ast.Expr, osScope importScope, producers map[string]osHandleProducer) (string, int) {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return "", 0
	}
	if member, ok := osMemberCall(call, osScope); ok {
		switch {
		case member == "OpenRoot":
			return "Root", 0
		case osHandleFunctions[member]:
			return "File", 0
		}
		return "", 0
	}
	ident, ok := call.Fun.(*ast.Ident)
	if !ok {
		return "", 0
	}
	producer, ok := producers[ident.Name]
	if !ok {
		return "", 0
	}
	return producer.kind, producer.resultAt
}

func handleProducingFunctions(file *ast.File, osScope importScope) map[string]osHandleProducer {
	producers := make(map[string]osHandleProducer)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Type.Results == nil {
			continue
		}
		producer, resultAt, handles := osHandleProducer{}, 0, 0
		for _, field := range fn.Type.Results.List {
			names := max(len(field.Names), 1)
			if kind := osHandleType(field.Type, osScope); kind != "" && names == 1 {
				producer = osHandleProducer{kind: kind, resultAt: resultAt}
				handles++
			}
			resultAt += names
		}
		if handles == 1 {
			producers[fn.Name.Name] = producer
		}
	}
	return producers
}

func osHandleAssignment(target ast.Expr, kind string, names map[string]string) {
	ident, ok := target.(*ast.Ident)
	if !ok || kind == "" || ident.Name == "_" {
		return
	}
	names[ident.Name] = kind
}

func collectOSHandleNames(root ast.Node, osScope importScope, producers map[string]osHandleProducer, names osHandleNames) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.StructType:
			for _, field := range node.Fields.List {
				kind := osHandleType(field.Type, osScope)
				if kind == "" {
					continue
				}
				if len(field.Names) == 0 {
					names.fields[kind] = kind
					continue
				}
				for _, name := range field.Names {
					names.fields[name.Name] = kind
				}
			}
		case *ast.FuncType:
			for _, list := range []*ast.FieldList{node.Params, node.Results} {
				if list == nil {
					continue
				}
				for _, field := range list.List {
					if kind := osHandleType(field.Type, osScope); kind != "" {
						for _, name := range field.Names {
							names.vars[name.Name] = kind
						}
					}
				}
			}
		case *ast.ValueSpec:
			if kind := osHandleType(node.Type, osScope); kind != "" {
				for _, name := range node.Names {
					names.vars[name.Name] = kind
				}
				return true
			}
			for i, value := range node.Values {
				kind, resultAt := osHandleCallType(value, osScope, producers)
				if len(node.Names) == len(node.Values) {
					resultAt = i
				}
				if resultAt < len(node.Names) {
					osHandleAssignment(node.Names[resultAt], kind, names.vars)
				}
			}
		case *ast.AssignStmt:
			for i, rhs := range node.Rhs {
				kind, resultAt := osHandleCallType(rhs, osScope, producers)
				if len(node.Lhs) == len(node.Rhs) {
					resultAt = i
				}
				if resultAt < len(node.Lhs) {
					osHandleAssignment(node.Lhs[resultAt], kind, names.vars)
				}
			}
		}
		return true
	})
}

func calledExpressions(file *ast.File) map[ast.Expr]bool {
	calls := make(map[ast.Expr]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			calls[call.Fun] = true
		}
		return true
	})
	return calls
}

func isOSReadOnlyFlag(expr ast.Expr, osScope importScope) bool {
	typed, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := typed.X.(*ast.Ident)
	return ok && osScope.names[pkg.Name] && typed.Sel.Name == "O_RDONLY"
}

func isReadOnlyOSCall(member string, call *ast.CallExpr, osScope importScope) bool {
	if member == "OpenFile" {
		return len(call.Args) >= 2 && isOSReadOnlyFlag(call.Args[1], osScope)
	}
	return readOnlyOSFunctions[member] || readOnlyOSValues[member]
}

func checkOSUsage(ctx fileContext, root ast.Node, osScope importScope, handles osHandleNames, calls map[ast.Expr]bool) []Violation {
	var violations []Violation
	report := func(pos token.Pos, symbol string) {
		p := ctx.fset.Position(pos)
		violations = append(violations, Violation{
			File:    ctx.displayPath,
			Line:    p.Line,
			Col:     p.Column,
			Rule:    "arch/no-direct-persistence",
			Message: fmt.Sprintf("internal/agent uses %s, which is not in the read-only os allow list", symbol),
			Fix:     noDirectPersistenceFix,
		})
	}
	ast.Inspect(root, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if member, ok := osMemberCall(node, osScope); ok && !isReadOnlyOSCall(member, node, osScope) {
				report(node.Pos(), "os."+member)
			}
		case *ast.SelectorExpr:
			if pkg, ok := node.X.(*ast.Ident); ok && osScope.names[pkg.Name] {
				if !calls[node] && !readOnlyOSValues[node.Sel.Name] {
					report(node.Pos(), "os."+node.Sel.Name)
				}
				return true
			}
			if kind := handles.handleType(node.X); kind != "" && !readOnlyOSHandleMethods[node.Sel.Name] {
				report(node.Pos(), "(*os."+kind+")."+node.Sel.Name)
			}
		}
		return true
	})
	return violations
}

func dotImportedOS(ctx fileContext) *ast.ImportSpec {
	for _, imp := range collectImports(ctx.file) {
		if imp.path == "os" && imp.localName == "." {
			return imp.spec
		}
	}
	return nil
}

func checkNoDirectPersistence(ctx fileContext) []Violation {
	if ctx.layer != "agent" || ctx.isTest {
		return nil
	}
	osScope := importScopeFor(ctx.file, "os")
	if len(osScope.names) == 0 && !osScope.dot {
		return nil
	}
	if dot := dotImportedOS(ctx); dot != nil {
		pos := ctx.fset.Position(dot.Pos())
		return []Violation{{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/no-direct-persistence",
			Message: `internal/agent must not dot-import "os" because bare names bypass the read-only allow list`,
			Fix:     `Import os under its package name so every os member stays visible to the read-only allow list`,
		}}
	}

	producers := handleProducingFunctions(ctx.file, osScope)
	shared := newOSHandleNames()
	functionScopes := make(map[*ast.FuncDecl]osHandleNames)
	var others []ast.Node
	for _, decl := range ctx.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			collectOSHandleNames(decl, osScope, producers, shared)
			others = append(others, decl)
			continue
		}
		local := newOSHandleNames()
		if fn.Body != nil {
			collectOSHandleNames(fn, osScope, producers, local)
		}
		functionScopes[fn] = shared.merged(local)
	}

	calls := calledExpressions(ctx.file)
	var violations []Violation
	for _, decl := range others {
		violations = append(violations, checkOSUsage(ctx, decl, osScope, shared, calls)...)
	}
	for fn, handles := range functionScopes {
		if fn.Body != nil {
			violations = append(violations, checkOSUsage(ctx, fn.Body, osScope, handles, calls)...)
		}
	}
	return violations
}
