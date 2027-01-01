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
	"server":   {"runtime": true},
	"runtime":  {"agent": true, "store": true, "llm": true, "tool": true, "runner": true, "version": true, "textutil": true, "record": true},
	"agent":    {"llm": true, "tool": true, "runner": true, "textutil": true, "record": true},
	"store":    {"llm": true, "runner": true, "record": true},
	"tool":     {"llm": true, "runner": true, "textutil": true, "record": true},
	"llm":      {},
	"record":   {},
	"runner":   {},
	"version":  {},
	"textutil": {},
}

var coreHTTPLayers = map[string]bool{
	"agent":   true,
	"store":   true,
	"tool":    true,
	"runtime": true,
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
	if !strings.HasPrefix(relSlash, "internal/") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(relSlash, "internal/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		return ""
	}
	return parts[0]
}

func strayInternalFile(ctx fileContext) bool {
	return ctx.layer == "" && strings.HasPrefix(ctx.relPath, "internal/")
}

func checkLayerImports(ctx fileContext) []Violation {
	var violations []Violation
	const rule = "arch/layer-imports"
	internalTreeRoot := ctx.modulePath + "/internal"
	for _, imp := range ctx.imports {
		if imp.path != internalTreeRoot {
			continue
		}
		violations = append(violations, ctx.violation(imp.spec.Path.Pos(), rule,
			fmt.Sprintf("%s must not import %q: the root of the internal tree is not a layer", ctx.relPath, imp.path),
			fmt.Sprintf("Import a registered layer package such as %s/internal/runtime instead", ctx.modulePath)))
	}

	if strayInternalFile(ctx) {
		return append(violations, ctx.violation(ctx.file.Pos(), rule,
			fmt.Sprintf("%s sits directly under internal/ instead of inside a registered layer package", ctx.relPath),
			"Move the file into internal/<package>/ and register <package> in allowedLayerImports of tools/gorulint/rules_arch.go together with the layers it may import"))
	}

	allowed, known := allowedLayerImports[ctx.layer]
	if !known {
		if ctx.layer == "" {
			return violations
		}
		return append(violations, ctx.violation(ctx.file.Pos(), rule,
			fmt.Sprintf("internal/%s is not a registered layer of the dependency DAG", ctx.layer),
			"Register the package in allowedLayerImports of tools/gorulint/rules_arch.go together with the layers it may import, or move the code into an existing layer (server -> runtime -> {agent,store,llm,tool,runner,version,textutil,record} -> llm)"))
	}

	internalPrefix := ctx.modulePath + "/internal/"
	for _, imp := range ctx.imports {
		if !strings.HasPrefix(imp.path, internalPrefix) {
			continue
		}
		dstLayer := strings.SplitN(strings.TrimPrefix(imp.path, internalPrefix), "/", 2)[0]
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
		return fmt.Sprintf("internal/server must only import internal/runtime (forbidden import %q)", impPath),
			"Move business logic into internal/runtime and expose it via server.Service; keep wiring in main.go"
	case "runtime":
		return fmt.Sprintf("internal/runtime cannot import %q (layer %q)", impPath, dstLayer),
			"Keep HTTP transport concerns in internal/server and depend only on internal/{agent,store,llm,tool,runner,version,textutil,record}"
	case "agent":
		return fmt.Sprintf("internal/agent cannot import %q (layer %q)", impPath, dstLayer),
			"Agent may only import internal/{llm,tool,runner,textutil,record}; pass persistence or orchestration callbacks from internal/runtime"
	case "store":
		return fmt.Sprintf("internal/store cannot import %q (layer %q)", impPath, dstLayer),
			"Store may only import internal/{llm,runner,record}; move agent, tool, or orchestration logic to internal/agent or internal/runtime"
	case "tool":
		return fmt.Sprintf("internal/tool cannot import %q (layer %q)", impPath, dstLayer),
			fmt.Sprintf("Tool may only import internal/{llm,runner,textutil,record}; inject runtime configuration or callbacks instead of importing internal/%s", dstLayer)
	case "llm":
		return fmt.Sprintf("internal/llm must not import any internal package (%q)", impPath),
			"Keep internal/llm self-contained using only the Go standard library"
	default:
		return fmt.Sprintf("internal/%s cannot import %q (layer %q)", srcLayer, impPath, dstLayer),
			"Follow the unidirectional DAG: server -> runtime -> {agent,store,llm,tool,runner,version,textutil,record} -> llm"
	}
}

func checkNoInternalImportOutsideLayers(ctx fileContext) []Violation {
	if ctx.relPath == "main.go" || strings.HasPrefix(ctx.relPath, "internal/") {
		return nil
	}

	internalPkg := ctx.modulePath + "/internal"
	var violations []Violation
	for _, imp := range ctx.imports {
		if imp.path != internalPkg && !strings.HasPrefix(imp.path, internalPkg+"/") {
			continue
		}
		violations = append(violations, ctx.violation(imp.spec.Path.Pos(), "arch/no-internal-import-outside-layers",
			fmt.Sprintf("%s imports %s from outside the layer DAG", ctx.displayPath, imp.path),
			"Only main.go and the registered internal layers may import internal packages; move the code under internal/ and register it in allowedLayerImports of tools/gorulint/rules_arch.go"))
	}
	return violations
}

func checkNoHTTPInCore(ctx fileContext) []Violation {
	const rule = "arch/no-http-in-core"
	var violations []Violation
	if coreHTTPLayers[ctx.layer] {
		for _, imp := range ctx.imports {
			allowedInTest := ctx.isTest && imp.path == "net/http/httptest"
			if strings.HasPrefix(imp.path, "net/http") && !allowedInTest {
				violations = append(violations, ctx.violation(imp.spec.Path.Pos(), rule,
					fmt.Sprintf("core package internal/%s must not import %q", ctx.layer, imp.path),
					fmt.Sprintf("Keep HTTP transport handling in internal/server and pass domain types or interfaces into internal/%s", ctx.layer)))
			}
		}
		return violations
	}
	if ctx.layer != "llm" || ctx.isTest {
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
