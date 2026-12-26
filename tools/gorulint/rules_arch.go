package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type importBinding struct {
	spec      *ast.ImportSpec
	path      string
	localName string
	isDot     bool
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

var bannedLLMHTTPSymbols = map[string]bool{
	"Error":             true,
	"FileServer":        true,
	"Handle":            true,
	"Handler":           true,
	"HandlerFunc":       true,
	"ListenAndServe":    true,
	"ListenAndServeTLS": true,
	"MaxBytesHandler":   true,
	"NewServeMux":       true,
	"NotFound":          true,
	"NotFoundHandler":   true,
	"Dir":               true,
	"Redirect":          true,
	"ResponseWriter":    true,
	"Serve":             true,
	"Server":            true,
	"ServeContent":      true,
	"ServeFile":         true,
	"ServeMux":          true,
	"ServeTLS":          true,
	"SetCookie":         true,
	"StripPrefix":       true,
	"TimeoutHandler":    true,
}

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
			switch spec.Name.Name {
			case ".":
				binding.isDot = true
				binding.localName = "."
			case "_":
				binding.isBlank = true
				binding.localName = "_"
			default:
				binding.localName = spec.Name.Name
			}
		} else {
			binding.localName = path.Base(impPath)
		}
		bindings = append(bindings, binding)
	}
	return bindings
}

func walkWithParent(root ast.Node, fn func(parent, cur ast.Node) bool) {
	var stack []ast.Node
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return false
		}
		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		cont := fn(parent, n)
		if cont {
			stack = append(stack, n)
		}
		return cont
	})
}

func isDotIdentReference(parent ast.Node, ident *ast.Ident) bool {
	switch p := parent.(type) {
	case *ast.SelectorExpr:
		return p.Sel != ident
	case *ast.KeyValueExpr:
		return p.Key != ident
	case *ast.Field:
		return !slices.Contains(p.Names, ident)
	case *ast.FuncDecl:
		return p.Name != ident
	case *ast.TypeSpec:
		return p.Name != ident
	case *ast.ValueSpec:
		return !slices.Contains(p.Names, ident)
	case *ast.ImportSpec:
		return p.Name != ident
	case *ast.LabeledStmt:
		return p.Label != ident
	case *ast.BranchStmt:
		return p.Label != ident
	case *ast.File:
		return p.Name != ident
	case *ast.AssignStmt:
		if p.Tok == token.DEFINE {
			for _, lhs := range p.Lhs {
				if lhsIdent, ok := lhs.(*ast.Ident); ok && lhsIdent == ident {
					return false
				}
			}
		}
		return true
	default:
		return true
	}
}

func resolveLayer(absFile, baseRoot string, anchoredByGoMod bool) string {
	if baseRoot != "" {
		if rel, err := filepath.Rel(baseRoot, absFile); err == nil && isWithinBase(rel) {
			relSlash := filepath.ToSlash(rel)
			if strings.HasPrefix(relSlash, "internal/") {
				parts := strings.Split(strings.TrimPrefix(relSlash, "internal/"), "/")
				if len(parts) >= 2 && parts[0] != "" {
					return parts[0]
				}
			}
			if anchoredByGoMod {
				return ""
			}
		}
	}

	slashed := "/" + filepath.ToSlash(filepath.Clean(absFile))
	if idx := strings.LastIndex(slashed, "/internal/"); idx >= 0 {
		parts := strings.Split(slashed[idx+len("/internal/"):], "/")
		if len(parts) >= 2 && parts[0] != "" {
			return parts[0]
		}
	}
	return ""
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
			"Move business logic or dependency wiring into internal/runtime and expose it via server.Service"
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
			"Follow the unidirectional 3-layer DAG: server -> runtime -> {agent,store,llm,tool} -> llm"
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

func checkNoHTTPServerInLLM(ctx fileContext) []Violation {
	var violations []Violation
	httpAliases := make(map[string]bool)
	httpDot := false

	for _, imp := range collectImports(ctx.file) {
		switch imp.path {
		case "net/http/httptest":
			pos := ctx.fset.Position(imp.spec.Path.Pos())
			violations = append(violations, Violation{
				File:    ctx.displayPath,
				Line:    pos.Line,
				Col:     pos.Column,
				Rule:    "arch/no-http-in-core",
				Message: fmt.Sprintf("production file in internal/llm must not import %q", imp.path),
				Fix:     "Keep httptest usage strictly inside *_test.go files",
			})
		case "net/http":
			if imp.isDot {
				httpDot = true
			} else if !imp.isBlank {
				httpAliases[imp.localName] = true
			}
		}
	}

	if len(httpAliases) == 0 && !httpDot {
		return violations
	}

	walkWithParent(ctx.file, func(parent, cur ast.Node) bool {
		switch n := cur.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && httpAliases[x.Name] && bannedLLMHTTPSymbols[n.Sel.Name] {
				pos := ctx.fset.Position(n.Pos())
				violations = append(violations, Violation{
					File:    ctx.displayPath,
					Line:    pos.Line,
					Col:     pos.Column,
					Rule:    "arch/no-http-in-core",
					Message: fmt.Sprintf("internal/llm must only use net/http as an HTTP client (forbidden server symbol %s.%s)", x.Name, n.Sel.Name),
					Fix:     "Move HTTP server handlers and routing to internal/server",
				})
			}
		case *ast.Ident:
			if httpDot && bannedLLMHTTPSymbols[n.Name] && isDotIdentReference(parent, n) {
				pos := ctx.fset.Position(n.Pos())
				violations = append(violations, Violation{
					File:    ctx.displayPath,
					Line:    pos.Line,
					Col:     pos.Column,
					Rule:    "arch/no-http-in-core",
					Message: fmt.Sprintf("internal/llm must only use net/http as an HTTP client (forbidden server symbol %s)", n.Name),
					Fix:     "Move HTTP server handlers and routing to internal/server",
				})
			}
		}
		return true
	})

	return violations
}

func checkNoFatalOutsideMain(ctx fileContext) []Violation {
	if filepath.Base(ctx.absPath) == "main.go" && ctx.file.Name != nil && ctx.file.Name.Name == "main" {
		return nil
	}

	logAliases := make(map[string]bool)
	osAliases := make(map[string]bool)
	logDot := false
	osDot := false

	for _, imp := range collectImports(ctx.file) {
		switch imp.path {
		case "log":
			if imp.isDot {
				logDot = true
			} else if !imp.isBlank {
				logAliases[imp.localName] = true
			}
		case "os":
			if imp.isDot {
				osDot = true
			} else if !imp.isBlank {
				osAliases[imp.localName] = true
			}
		}
	}

	if len(logAliases) == 0 && len(osAliases) == 0 && !logDot && !osDot {
		return nil
	}

	var violations []Violation
	walkWithParent(ctx.file, func(parent, cur ast.Node) bool {
		switch n := cur.(type) {
		case *ast.SelectorExpr:
			x, ok := n.X.(*ast.Ident)
			if !ok {
				return true
			}
			if (logAliases[x.Name] && bannedLogFatal[n.Sel.Name]) || (osAliases[x.Name] && n.Sel.Name == "Exit") {
				pos := ctx.fset.Position(n.Pos())
				violations = append(violations, Violation{
					File:    ctx.displayPath,
					Line:    pos.Line,
					Col:     pos.Column,
					Rule:    "arch/no-fatal-outside-main",
					Message: fmt.Sprintf("forbidden use of %s.%s outside a package main main.go entrypoint", x.Name, n.Sel.Name),
					Fix:     "Return an error to the caller instead of terminating the process directly; handle fatal errors in main.go",
				})
			}
		case *ast.Ident:
			if ((logDot && bannedLogFatal[n.Name]) || (osDot && n.Name == "Exit")) && isDotIdentReference(parent, n) {
				pos := ctx.fset.Position(n.Pos())
				violations = append(violations, Violation{
					File:    ctx.displayPath,
					Line:    pos.Line,
					Col:     pos.Column,
					Rule:    "arch/no-fatal-outside-main",
					Message: fmt.Sprintf("forbidden use of %s outside a package main main.go entrypoint", n.Name),
					Fix:     "Return an error to the caller instead of terminating the process directly; handle fatal errors in main.go",
				})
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

func referencesSecretBearingStoreType(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		pkg, ok := t.X.(*ast.Ident)
		return ok && pkg.Name == "store" && secretBearingStoreTypes[t.Sel.Name]
	case *ast.StarExpr:
		return referencesSecretBearingStoreType(t.X)
	case *ast.ArrayType:
		return referencesSecretBearingStoreType(t.Elt)
	case *ast.MapType:
		return referencesSecretBearingStoreType(t.Key) || referencesSecretBearingStoreType(t.Value)
	default:
		return false
	}
}

func checkNoAPIKeyJSONLeak(ctx fileContext) []Violation {
	if ctx.layer != "server" && ctx.layer != "runtime" {
		return nil
	}

	var violations []Violation
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.StructType:
			if node.Fields == nil {
				return true
			}
			for _, field := range node.Fields.List {
				if referencesSecretBearingStoreType(field.Type) {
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
