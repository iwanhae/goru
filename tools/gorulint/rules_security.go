package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"strconv"
	"strings"
)

var secretBearingStoreTypes = map[string]bool{
	"Config":         true,
	"ProviderConfig": true,
}

func normalizeAPIKeyName(name string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(name))
}

func isAPIKeyName(name string) bool {
	return normalizeAPIKeyName(name) == "apikey"
}

func referencesSecretBearingType(expr ast.Expr, store importScope, local map[string]bool) bool {
	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		pkg, ok := typed.X.(*ast.Ident)
		return ok && store.names[pkg.Name] && secretBearingStoreTypes[typed.Sel.Name]
	case *ast.Ident:
		return (store.dot && secretBearingStoreTypes[typed.Name]) || local[typed.Name]
	case *ast.StarExpr:
		return referencesSecretBearingType(typed.X, store, local)
	case *ast.ParenExpr:
		return referencesSecretBearingType(typed.X, store, local)
	case *ast.ArrayType:
		return referencesSecretBearingType(typed.Elt, store, local)
	case *ast.Ellipsis:
		return referencesSecretBearingType(typed.Elt, store, local)
	case *ast.MapType:
		return referencesSecretBearingType(typed.Key, store, local) || referencesSecretBearingType(typed.Value, store, local)
	case *ast.StructType:
		if typed.Fields == nil {
			return false
		}
		for _, field := range typed.Fields.List {
			if referencesSecretBearingType(field.Type, store, local) {
				return true
			}
		}
	}
	return false
}

func secretBearingLocalTypes(file *ast.File, store importScope) map[string]bool {
	var specs []*ast.TypeSpec
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			if typeSpec, ok := spec.(*ast.TypeSpec); ok {
				specs = append(specs, typeSpec)
			}
		}
	}

	local := make(map[string]bool)
	for resolved := true; resolved; {
		resolved = false
		for _, spec := range specs {
			if local[spec.Name.Name] || !referencesSecretBearingType(spec.Type, store, local) {
				continue
			}
			local[spec.Name.Name] = true
			resolved = true
		}
	}
	return local
}

func checkNoAPIKeyJSONLeak(ctx fileContext) []Violation {
	if ctx.layer != "server" && ctx.layer != "runtime" {
		return nil
	}
	store := importScopeFor(ctx.file, ctx.modulePath+"/internal/store")
	local := secretBearingLocalTypes(ctx.file, store)

	var violations []Violation
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.StructType:
			if node.Fields == nil {
				return true
			}
			for _, field := range node.Fields.List {
				if referencesSecretBearingType(field.Type, store, local) {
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
