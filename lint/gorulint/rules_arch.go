package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type importBinding struct {
	spec      *ast.ImportSpec
	path      string
	localName string
	isBlank   bool
}

var allowedLayerImports = map[string]map[string]bool{
	"core/llm":           {},
	"core/record":        {},
	"core/tool":          {"core/llm": true},
	"core/session":       {"core/llm": true, "core/record": true, "core/tool": true},
	"providers/opencode": {"core/llm": true},
	"tools/fs":           {"core/llm": true, "core/tool": true},
	"tools/shell":        {"core/llm": true, "core/tool": true, "tools/fs": true},
	"store/jsonl":        {"core/record": true},
	"config":             {},
	"prompt":             {},
	"tasks":              {"config": true},
	"workspace":          {"config": true, "prompt": true, "tasks": true},
	"server":             {"workspace": true},
}

var coreHTTPLayers = map[string]bool{
	"core/record":  true,
	"core/tool":    true,
	"core/session": true,
	"tools/fs":     true,
	"tools/shell":  true,
	"store/jsonl":  true,
	"config":       true,
	"prompt":       true,
	"tasks":        true,
	"workspace":    true,
}

var allowedLLMHTTPSymbols = map[string]bool{
	"CanonicalHeaderKey":         true,
	"Client":                     true,
	"Cookie":                     true,
	"CookieJar":                  true,
	"DefaultClient":              true,
	"DefaultMaxIdleConnsPerHost": true,
	"DefaultTransport":           true,
	"DetectContentType":          true,
	"ErrBodyReadAfterClose":      true,
	"ErrLineTooLong":             true,
	"ErrNoCookie":                true,
	"ErrNoLocation":              true,
	"ErrNotSupported":            true,
	"ErrSchemeMismatch":          true,
	"ErrUseLastResponse":         true,
	"Get":                        true,
	"Head":                       true,
	"Header":                     true,
	"HTTP2Config":                true,
	"NewFileTransport":           true,
	"NewRequest":                 true,
	"NewRequestWithContext":      true,
	"NoBody":                     true,
	"ParseCookie":                true,
	"ParseHTTPVersion":           true,
	"ParseSetCookie":             true,
	"ParseTime":                  true,
	"Post":                       true,
	"PostForm":                   true,
	"ProtocolError":              true,
	"Protocols":                  true,
	"ProxyFromEnvironment":       true,
	"ProxyURL":                   true,
	"ReadResponse":               true,
	"Request":                    true,
	"Response":                   true,
	"RoundTripper":               true,
	"SameSite":                   true,
	"StatusText":                 true,
	"TimeFormat":                 true,
	"TrailerPrefix":              true,
	"Transport":                  true,
}

var allowedLLMHTTPSymbolPrefixes = []string{"Method", "Status"}

var processExitImports = []string{"os", "syscall"}

var processExitNames = map[string]bool{"Exit": true}

var fatalMethods = map[string]bool{"Fatal": true, "Fatalf": true, "Fatalln": true}

var testHandleTypes = map[string]bool{"B": true, "F": true, "T": true, "TB": true}

var testHandleFields = map[string]bool{"b": true, "t": true, "tb": true}

func collectImports(file *ast.File) []importBinding {
	bindings := make([]importBinding, 0, len(file.Imports))
	for _, spec := range file.Imports {
		impPath := unquote(spec.Path)
		binding := importBinding{
			spec: spec,
			path: impPath,
		}
		if spec.Name != nil {
			if spec.Name.Name == "_" {
				binding.isBlank = true
			}
			binding.localName = spec.Name.Name
		} else {
			binding.localName = path.Base(impPath)
		}
		bindings = append(bindings, binding)
	}
	return bindings
}

type importScope struct {
	names map[string]bool
	dot   bool
}

func importScopeFor(imports []importBinding, impPath string) importScope {
	scope := importScope{names: make(map[string]bool)}
	for _, imp := range imports {
		if imp.path != impPath || imp.isBlank {
			continue
		}
		if imp.localName == "." {
			scope.dot = true
			continue
		}
		scope.names[imp.localName] = true
	}
	return scope
}

func (s importScope) qualifies(x ast.Expr) bool {
	pkg, ok := x.(*ast.Ident)
	return ok && s.names[pkg.Name]
}

func (s importScope) selects(sel *ast.SelectorExpr, members map[string]bool) bool {
	return s.qualifies(sel.X) && members[sel.Sel.Name]
}

func resolveLayer(absFile, baseRoot string) string {
	rel, err := filepath.Rel(baseRoot, absFile)
	if err != nil || !isWithinBase(rel) {
		return ""
	}
	relSlash := filepath.ToSlash(rel)
	dir := path.Dir(relSlash)
	if dir == "." || dir == "" {
		return ""
	}
	if _, ok := allowedLayerImports[dir]; ok {
		return dir
	}
	parts := strings.Split(dir, "/")
	if len(parts) >= 2 {
		two := parts[0] + "/" + parts[1]
		if _, ok := allowedLayerImports[two]; ok {
			return two
		}
	}
	if _, ok := allowedLayerImports[parts[0]]; ok {
		return parts[0]
	}
	return ""
}

func checkLayerImports(ctx fileContext) []Violation {
	var violations []Violation
	const rule = "arch/layer-imports"
	allowed, known := allowedLayerImports[ctx.layer]
	if !known {
		return violations
	}
	modPrefix := ctx.modulePath + "/"
	for _, imp := range ctx.imports {
		if !strings.HasPrefix(imp.path, modPrefix) {
			continue
		}
		dstLayer := strings.TrimPrefix(imp.path, modPrefix)
		if dstLayer == "" || dstLayer == ctx.layer || allowed[dstLayer] {
			continue
		}
		msg, fix := layerViolationText(ctx.layer, imp.path, dstLayer)
		violations = append(violations, ctx.violation(imp.spec.Path.Pos(), rule, msg, fix))
	}
	return violations
}

func layerViolationText(srcLayer, impPath, dstLayer string) (string, string) {
	switch srcLayer {
	case "server":
		return fmt.Sprintf("server must only import workspace (forbidden import %q)", impPath),
			"Move business logic into workspace and expose it via server.Service; keep wiring in main.go"
	case "core/llm":
		return fmt.Sprintf("core/llm must not import any internal package (%q)", impPath),
			"Keep core/llm self-contained using only the Go standard library"
	default:
		return fmt.Sprintf("%s cannot import %q (layer %q)", srcLayer, impPath, dstLayer),
			"Follow the unidirectional DAG registered in allowedLayerImports of lint/gorulint/rules_arch.go"
	}
}

func checkNoInternalImportOutsideLayers(ctx fileContext) []Violation {
	return nil
}

func checkNoHTTPInCore(ctx fileContext) []Violation {
	const rule = "arch/no-http-in-core"
	var violations []Violation
	if coreHTTPLayers[ctx.layer] {
		for _, imp := range ctx.imports {
			allowedInTest := ctx.isTest && imp.path == "net/http/httptest"
			if strings.HasPrefix(imp.path, "net/http") && !allowedInTest {
				violations = append(violations, ctx.violation(imp.spec.Path.Pos(), rule,
					fmt.Sprintf("core package %s must not import %q", ctx.layer, imp.path),
					fmt.Sprintf("Keep HTTP transport handling in server and pass domain types or interfaces into %s", ctx.layer)))
			}
		}
		return violations
	}
	if (ctx.layer != "core/llm" && ctx.layer != "providers/opencode") || ctx.isTest {
		return nil
	}

	for _, imp := range ctx.imports {
		dotImportedHTTP := imp.path == "net/http" && imp.localName == "."
		if !strings.HasPrefix(imp.path, "net/http/") && !dotImportedHTTP {
			continue
		}
		message := fmt.Sprintf("production file in internal/llm must not import %q: net/http is client-only here", imp.path)
		fix := "Move server-side net/http subpackages such as net/http/httputil and net/http/pprof to internal/server"
		switch {
		case imp.path == "net/http/httptest":
			fix = "Keep httptest usage strictly inside *_test.go files"
		case dotImportedHTTP:
			message = `internal/llm must not dot-import "net/http" because bare server symbols bypass the client-only check`
			fix = "Move HTTP server handlers and routing to internal/server; import net/http under its package name so every server symbol stays visible to the client-only check"
		}
		violations = append(violations, ctx.violation(imp.spec.Path.Pos(), rule, message, fix))
	}

	httpScope := importScopeFor(ctx.imports, "net/http")
	if len(httpScope.names) == 0 {
		return violations
	}
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || !httpScope.qualifies(sel.X) || isAllowedLLMHTTPSymbol(sel.Sel.Name) {
			return true
		}
		violations = append(violations, ctx.violation(sel.Pos(), rule,
			fmt.Sprintf("internal/llm may only use net/http as an HTTP client (forbidden symbol %s.%s)", types.ExprString(sel.X), sel.Sel.Name),
			"If it is a client-only symbol, add it to allowedLLMHTTPSymbols in tools/gorulint/rules_arch.go; otherwise move the server-side code to internal/server"))
		return true
	})
	return violations
}

func isAllowedLLMHTTPSymbol(name string) bool {
	if allowedLLMHTTPSymbols[name] {
		return true
	}
	for _, prefix := range allowedLLMHTTPSymbolPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func testMainRange(ctx fileContext) (token.Pos, token.Pos) {
	if !ctx.isTest {
		return token.NoPos, token.NoPos
	}
	for _, decl := range ctx.file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name != nil && fn.Name.Name == "TestMain" {
			return fn.Pos(), fn.End()
		}
	}
	return token.NoPos, token.NoPos
}

func isTestHandleType(expr ast.Expr, testingScope importScope) bool {
	if ptr, ok := expr.(*ast.StarExpr); ok {
		expr = ptr.X
	}
	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		return testingScope.selects(typed, testHandleTypes)
	case *ast.Ident:
		return testingScope.dot && testHandleTypes[typed.Name]
	}
	return false
}

func isTestHandle(receiver ast.Expr, ancestors []ast.Node, testingScope importScope) bool {
	var root *ast.Ident
	anyType := false
	switch typed := receiver.(type) {
	case *ast.Ident:
		root = typed
	case *ast.SelectorExpr:
		ident, ok := typed.X.(*ast.Ident)
		if !ok || !testHandleFields[typed.Sel.Name] {
			return false
		}
		root, anyType = ident, true
	default:
		return false
	}
	for _, node := range ancestors {
		var inputs []*ast.Field
		switch fn := node.(type) {
		case *ast.FuncDecl:
			if fn.Recv != nil {
				inputs = append(inputs, fn.Recv.List...)
			}
			inputs = append(inputs, fn.Type.Params.List...)
		case *ast.FuncLit:
			inputs = fn.Type.Params.List
		}
		for _, field := range inputs {
			if slices.ContainsFunc(field.Names, func(name *ast.Ident) bool { return name.Name == root.Name }) {
				return anyType || isTestHandleType(field.Type, testingScope)
			}
		}
	}
	return false
}

func checkNoFatalOutsideMain(ctx fileContext) []Violation {
	if filepath.Base(ctx.absPath) == "main.go" && ctx.file.Name != nil && ctx.file.Name.Name == "main" {
		return nil
	}
	exitScopes := make(map[string]importScope, len(processExitImports))
	for _, pkg := range processExitImports {
		exitScopes[pkg] = importScopeFor(ctx.imports, pkg)
	}
	logScope := importScopeFor(ctx.imports, "log")
	testingScope := importScopeFor(ctx.imports, "testing")
	testMainStart, testMainEnd := testMainRange(ctx)

	var violations []Violation
	report := func(pos token.Pos, symbol string) {
		if testMainStart.IsValid() && pos >= testMainStart && pos <= testMainEnd {
			return
		}
		violations = append(violations, ctx.violation(pos, "arch/no-fatal-outside-main",
			fmt.Sprintf("forbidden use of %s outside a package main main.go entrypoint", symbol),
			"Return an error to the caller instead of terminating the process directly; handle fatal errors in main.go"))
	}
	ast.PreorderStack(ctx.file, nil, func(n ast.Node, stack []ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			for path, scope := range exitScopes {
				if scope.selects(node, processExitNames) {
					report(node.Pos(), path+".Exit")
				}
			}
			if fatalMethods[node.Sel.Name] && (!ctx.testOnly || !isTestHandle(node.X, stack, testingScope)) {
				report(node.Pos(), types.ExprString(node))
			}
		case *ast.CallExpr:
			ident, ok := node.Fun.(*ast.Ident)
			if !ok {
				return true
			}
			if logScope.dot && fatalMethods[ident.Name] {
				report(node.Pos(), "log."+ident.Name)
			}
			for path, scope := range exitScopes {
				if scope.dot && ident.Name == "Exit" {
					report(node.Pos(), path+".Exit")
				}
			}
		}
		return true
	})
	return violations
}

func checkNoInitFunc(ctx fileContext) []Violation {
	var violations []Violation
	for _, decl := range ctx.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name == nil || fn.Name.Name != "init" {
			continue
		}
		violations = append(violations, ctx.violation(fn.Pos(), "arch/no-init-func",
			"package-level func init() is forbidden",
			"Perform explicit initialization in constructors (e.g., New(...)) and wire dependencies in main.go"))
	}
	return violations
}
