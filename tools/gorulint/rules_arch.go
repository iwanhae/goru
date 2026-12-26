package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
)

type importBinding struct {
	spec      *ast.ImportSpec
	path      string
	localName string
	isBlank   bool
}

var allowedLayerImports = map[string]map[string]bool{
	"server":  {"runtime": true},
	"runtime": {"agent": true, "store": true, "llm": true, "tool": true},
	"agent":   {"llm": true, "tool": true},
	"store":   {"llm": true},
	"tool":    {"llm": true},
	"llm":     {},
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

var secretBearingStoreTypes = map[string]bool{
	"Config":         true,
	"ProviderConfig": true,
}

var bannedLogFatal = map[string]bool{
	"Fatal":   true,
	"Fatalf":  true,
	"Fatalln": true,
}

func collectImports(file *ast.File) []importBinding {
	bindings := make([]importBinding, 0, len(file.Imports))
	for _, spec := range file.Imports {
		impPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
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

func importScopeFor(file *ast.File, impPath string) importScope {
	scope := importScope{names: make(map[string]bool)}
	for _, imp := range collectImports(file) {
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

func checkLayerImports(ctx fileContext) []Violation {
	allowed, known := allowedLayerImports[ctx.layer]
	if !known {
		if ctx.layer == "" {
			return nil
		}
		pos := ctx.fset.Position(ctx.file.Pos())
		return []Violation{{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/layer-imports",
			Message: fmt.Sprintf("internal/%s is not a registered layer of the dependency DAG", ctx.layer),
			Fix:     "Register the package in allowedLayerImports of tools/gorulint/rules_arch.go together with the layers it may import, or move the code into an existing layer (server -> runtime -> {agent, store, llm, tool} -> llm)",
		}}
	}

	internalPrefix := ctx.modulePath + "/internal/"
	var violations []Violation

	for _, imp := range collectImports(ctx.file) {
		if !strings.HasPrefix(imp.path, internalPrefix) {
			continue
		}
		rest := strings.TrimPrefix(imp.path, internalPrefix)
		dstLayer := strings.SplitN(rest, "/", 2)[0]
		if dstLayer == "" || dstLayer == ctx.layer {
			continue
		}
		if allowed[dstLayer] {
			continue
		}

		pos := ctx.fset.Position(imp.spec.Path.Pos())
		msg, fix := layerViolationText(ctx.layer, imp.path, dstLayer)
		violations = append(violations, Violation{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/layer-imports",
			Message: msg,
			Fix:     fix,
		})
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
			"Keep HTTP transport concerns in internal/server and depend only on internal/{agent,store,llm,tool}"
	case "agent":
		return fmt.Sprintf("internal/agent cannot import %q (layer %q)", impPath, dstLayer),
			"Agent may only import internal/{llm,tool}; pass persistence or orchestration callbacks from internal/runtime"
	case "store":
		return fmt.Sprintf("internal/store cannot import %q (layer %q)", impPath, dstLayer),
			"Store may only import internal/llm; move agent, tool, or orchestration logic to internal/agent or internal/runtime"
	case "tool":
		return fmt.Sprintf("internal/tool cannot import %q (layer %q)", impPath, dstLayer),
			fmt.Sprintf("Tool may only import internal/llm; inject runtime configuration or callbacks instead of importing internal/%s", dstLayer)
	case "llm":
		return fmt.Sprintf("internal/llm must not import any internal package (%q)", impPath),
			"Keep internal/llm self-contained using only the Go standard library"
	default:
		return fmt.Sprintf("internal/%s cannot import %q (layer %q)", srcLayer, impPath, dstLayer),
			"Follow the unidirectional DAG: server -> runtime -> {agent,store,llm,tool} -> llm"
	}
}

func checkNoHTTPInCore(ctx fileContext) []Violation {
	if coreHTTPLayers[ctx.layer] {
		return checkNoHTTPInCoreLayer(ctx)
	}
	if ctx.layer == "llm" && !ctx.isTest {
		return checkNoHTTPServerInLLM(ctx)
	}
	return nil
}

func checkNoHTTPInCoreLayer(ctx fileContext) []Violation {
	var violations []Violation
	for _, imp := range collectImports(ctx.file) {
		allowedInTest := ctx.isTest && imp.path == "net/http/httptest"
		if strings.HasPrefix(imp.path, "net/http") && !allowedInTest {
			pos := ctx.fset.Position(imp.spec.Path.Pos())
			violations = append(violations, Violation{
				File:    ctx.displayPath,
				Line:    pos.Line,
				Col:     pos.Column,
				Rule:    "arch/no-http-in-core",
				Message: fmt.Sprintf("core package internal/%s must not import %q", ctx.layer, imp.path),
				Fix:     fmt.Sprintf("Keep HTTP transport handling in internal/server and pass domain types or interfaces into internal/%s", ctx.layer),
			})
		}
	}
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

func checkNoHTTPServerInLLM(ctx fileContext) []Violation {
	var violations []Violation
	for _, imp := range collectImports(ctx.file) {
		dotImportedHTTP := imp.path == "net/http" && imp.localName == "."
		if imp.path != "net/http/httptest" && !dotImportedHTTP {
			continue
		}
		message := fmt.Sprintf("production file in internal/llm must not import %q", imp.path)
		fix := "Keep httptest usage strictly inside *_test.go files"
		if dotImportedHTTP {
			message = `internal/llm must not dot-import "net/http" because bare server symbols bypass the client-only check`
			fix = "Move HTTP server handlers and routing to internal/server; import net/http under its package name so every server symbol stays visible to the client-only check"
		}
		pos := ctx.fset.Position(imp.spec.Path.Pos())
		violations = append(violations, Violation{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/no-http-in-core",
			Message: message,
			Fix:     fix,
		})
	}
	httpScope := importScopeFor(ctx.file, "net/http")
	if len(httpScope.names) == 0 {
		return violations
	}

	ast.Inspect(ctx.file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok || !httpScope.names[x.Name] || isAllowedLLMHTTPSymbol(sel.Sel.Name) {
			return true
		}
		pos := ctx.fset.Position(sel.Pos())
		violations = append(violations, Violation{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/no-http-in-core",
			Message: fmt.Sprintf("internal/llm may only use net/http as an HTTP client (forbidden symbol %s.%s)", x.Name, sel.Sel.Name),
			Fix:     "Move HTTP server handlers and routing to internal/server",
		})
		return true
	})
	return violations
}

func checkNoFatalOutsideMain(ctx fileContext) []Violation {
	if filepath.Base(ctx.absPath) == "main.go" && ctx.file.Name != nil && ctx.file.Name.Name == "main" {
		return nil
	}

	aliases := make(map[string]string)
	for _, imp := range collectImports(ctx.file) {
		if (imp.path == "log" || imp.path == "os") && !imp.isBlank {
			aliases[imp.localName] = imp.path
		}
	}
	if len(aliases) == 0 {
		return nil
	}

	var testMainStart, testMainEnd token.Pos
	for _, decl := range ctx.file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && ctx.isTest && fn.Recv == nil && fn.Name != nil && fn.Name.Name == "TestMain" {
			testMainStart, testMainEnd = fn.Pos(), fn.End()
			break
		}
	}

	var violations []Violation
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		pkg, imported := aliases[x.Name]
		fatal := imported && ((pkg == "log" && bannedLogFatal[sel.Sel.Name]) || (pkg == "os" && sel.Sel.Name == "Exit"))
		if !fatal {
			return true
		}
		if testMainStart.IsValid() && sel.Pos() >= testMainStart && sel.End() <= testMainEnd {
			return true
		}
		pos := ctx.fset.Position(sel.Pos())
		violations = append(violations, Violation{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/no-fatal-outside-main",
			Message: fmt.Sprintf("forbidden use of %s.%s outside a package main main.go entrypoint", x.Name, sel.Sel.Name),
			Fix:     "Return an error to the caller instead of terminating the process directly; handle fatal errors in main.go",
		})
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
		pos := ctx.fset.Position(fn.Pos())
		violations = append(violations, Violation{
			File:    ctx.displayPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Rule:    "arch/no-init-func",
			Message: "package-level func init() is forbidden",
			Fix:     "Perform explicit initialization in constructors (e.g., New(...)) and wire dependencies in main.go",
		})
	}
	return violations
}

func normalizeAPIKeyName(name string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(name))
}

func isAPIKeyName(name string) bool {
	return normalizeAPIKeyName(name) == "apikey"
}

func referencesSecretBearingStoreType(expr ast.Expr, store importScope) bool {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		pkg, ok := t.X.(*ast.Ident)
		return ok && store.names[pkg.Name] && secretBearingStoreTypes[t.Sel.Name]
	case *ast.Ident:
		return store.dot && secretBearingStoreTypes[t.Name]
	case *ast.StarExpr:
		return referencesSecretBearingStoreType(t.X, store)
	case *ast.ArrayType:
		return referencesSecretBearingStoreType(t.Elt, store)
	case *ast.MapType:
		return referencesSecretBearingStoreType(t.Key, store) || referencesSecretBearingStoreType(t.Value, store)
	default:
		return false
	}
}

func checkNoAPIKeyJSONLeak(ctx fileContext) []Violation {
	if ctx.layer != "server" && ctx.layer != "runtime" {
		return nil
	}
	store := importScopeFor(ctx.file, ctx.modulePath+"/internal/store")

	var violations []Violation
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.StructType:
			if node.Fields == nil {
				return true
			}
			for _, field := range node.Fields.List {
				if referencesSecretBearingStoreType(field.Type, store) {
					pos := ctx.fset.Position(field.Pos())
					violations = append(violations, Violation{
						File:    ctx.displayPath,
						Line:    pos.Line,
						Col:     pos.Column,
						Rule:    "security/no-apikey-json-leak",
						Message: fmt.Sprintf("field in internal/%s carries a store config type whose JSON includes api_key", ctx.layer),
						Fix:     "Map store config onto an explicit runtime DTO that omits provider credentials instead of embedding or returning the store type",
					})
					continue
				}
				excluded := false
				if field.Tag != nil {
					rawTag, err := strconv.Unquote(field.Tag.Value)
					if err != nil {
						continue
					}
					jsonTag, ok := reflect.StructTag(rawTag).Lookup("json")
					if ok && jsonTag == "-" {
						excluded = true
					}
					if ok && !excluded && isAPIKeyName(strings.Split(jsonTag, ",")[0]) {
						pos := ctx.fset.Position(field.Tag.Pos())
						violations = append(violations, Violation{
							File:    ctx.displayPath,
							Line:    pos.Line,
							Col:     pos.Column,
							Rule:    "security/no-apikey-json-leak",
							Message: fmt.Sprintf("struct JSON tag %q in internal/%s exposes api_key", jsonTag, ctx.layer),
							Fix:     "Remove the API key field from HTTP/runtime DTOs or set json:\"-\"; persist api_key only in internal/store",
						})
						continue
					}
				}
				if excluded {
					continue
				}
				for _, name := range field.Names {
					if !isAPIKeyName(name.Name) {
						continue
					}
					pos := ctx.fset.Position(name.Pos())
					violations = append(violations, Violation{
						File:    ctx.displayPath,
						Line:    pos.Line,
						Col:     pos.Column,
						Rule:    "security/no-apikey-json-leak",
						Message: fmt.Sprintf("field %q in internal/%s serialises an API key under its own or a renamed JSON name", name.Name, ctx.layer),
						Fix:     "Remove the API key field from HTTP/runtime DTOs or set json:\"-\"; persist api_key only in internal/store",
					})
				}
			}
		case *ast.CompositeLit:
			for _, elt := range node.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				keyLit, ok := kv.Key.(*ast.BasicLit)
				if !ok || keyLit.Kind != token.STRING {
					continue
				}
				keyVal, err := strconv.Unquote(keyLit.Value)
				if err != nil {
					continue
				}
				if isAPIKeyName(keyVal) {
					pos := ctx.fset.Position(keyLit.Pos())
					violations = append(violations, Violation{
						File:    ctx.displayPath,
						Line:    pos.Line,
						Col:     pos.Column,
						Rule:    "security/no-apikey-json-leak",
						Message: fmt.Sprintf("map literal key %q in internal/%s risks leaking api_key in API responses", keyVal, ctx.layer),
						Fix:     "Remove api_key from response payloads and keep credentials confined to internal/store and internal/llm",
					})
				}
			}
		}
		return true
	})

	return violations
}
