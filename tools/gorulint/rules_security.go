package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

const (
	leakRule         = "security/no-apikey-json-leak"
	leakStoreTypeFix = "Map store config onto an explicit runtime DTO that omits provider credentials instead of embedding or returning the store type"
	leakFieldFix     = "Remove the API key field from HTTP/runtime DTOs or set json:\"-\"; persist api_key only in internal/store"
	leakMapKeyFix    = "Remove api_key from response payloads and keep credentials confined to internal/store and internal/llm"
	leakTagFix       = "Write the struct tag as key:\"value\" pairs such as `json:\"-\"` so the lint can verify that it does not expose api_key"
)

var secretBearingStoreTypes = map[string]bool{
	"Config":         true,
	"ProviderConfig": true,
}

func normalizeAPIKeyName(name string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(name))
}

func isAPIKeyName(name string) bool {
	return strings.Contains(normalizeAPIKeyName(name), "apikey")
}

func referencesSecretBearingType(expr ast.Expr, store importScope, local map[string]bool) bool {
	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		return store.selects(typed, secretBearingStoreTypes)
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
	case *ast.ChanType:
		return referencesSecretBearingType(typed.Value, store, local)
	case *ast.StructType:
		return referencesSecretBearingFields(typed.Fields, store, local)
	case *ast.FuncType:
		return referencesSecretBearingFields(typed.Results, store, local)
	case *ast.IndexExpr:
		return referencesSecretBearingType(typed.X, store, local) || referencesSecretBearingType(typed.Index, store, local)
	case *ast.IndexListExpr:
		return referencesSecretBearingType(typed.X, store, local) || slices.ContainsFunc(typed.Indices, func(index ast.Expr) bool {
			return referencesSecretBearingType(index, store, local)
		})
	}
	return false
}

func referencesSecretBearingFields(fields *ast.FieldList, store importScope, local map[string]bool) bool {
	return fields != nil && slices.ContainsFunc(fields.List, func(field *ast.Field) bool {
		return referencesSecretBearingType(field.Type, store, local)
	})
}

func secretBearingLocalTypes(packageContexts []fileContext, storePath string) map[string]bool {
	type localType struct {
		spec  *ast.TypeSpec
		store importScope
	}
	var specs []localType
	for _, ctx := range packageContexts {
		store := importScopeFor(ctx.imports, storePath)
		ast.Inspect(ctx.file, func(n ast.Node) bool {
			if typeSpec, ok := n.(*ast.TypeSpec); ok {
				specs = append(specs, localType{spec: typeSpec, store: store})
			}
			return true
		})
	}

	local := make(map[string]bool)
	for resolved := true; resolved; {
		resolved = false
		for _, t := range specs {
			if local[t.spec.Name.Name] || !referencesSecretBearingType(t.spec.Type, t.store, local) {
				continue
			}
			local[t.spec.Name.Name] = true
			resolved = true
		}
	}
	return local
}

func unquote(lit *ast.BasicLit) string {
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		panic(fmt.Sprintf("gorulint: %s is not a Go string literal, but resolveFileContext only hands over parsed files", lit.Value))
	}
	return value
}

func isWellFormedStructTag(tag string) bool {
	for tag != "" {
		tag = strings.TrimLeft(tag, " ")
		colon := 0
		for colon < len(tag) && tag[colon] > ' ' && tag[colon] != ':' && tag[colon] != '"' && tag[colon] != 0x7f {
			colon++
		}
		if colon == 0 || colon+1 >= len(tag) || tag[colon] != ':' || tag[colon+1] != '"' {
			return false
		}
		value := tag[colon+1:]
		end := -1
		for i := 1; i < len(value); i++ {
			if value[i] == '\\' {
				i++
			} else if value[i] == '"' {
				end = i
				break
			}
		}
		if end < 0 {
			return false
		}
		if _, err := strconv.Unquote(value[:end+1]); err != nil {
			return false
		}
		tag = value[end+1:]
	}
	return true
}

func fieldJSONTag(tag *ast.BasicLit) (string, bool) {
	if tag == nil {
		return "", false
	}
	raw := unquote(tag)
	name, found := reflect.StructTag(raw).Lookup("json")
	if !found && !isWellFormedStructTag(raw) {
		return "", true
	}
	return name, false
}

func isSafeAPIKeyEnvelope(ctx fileContext, expr ast.Expr) bool {
	star := false
	if pointer, ok := expr.(*ast.StarExpr); ok {
		star = true
		expr = pointer.X
	}
	switch ctx.layer {
	case "runtime":
		ident, ok := expr.(*ast.Ident)
		if !ok {
			return false
		}
		if star {
			return ident.Name == "SecretWrite"
		}
		return ident.Name == "ApiKeyView"
	case "server":
		scope := importScopeFor(ctx.imports, ctx.modulePath+"/internal/runtime")
		switch typed := expr.(type) {
		case *ast.SelectorExpr:
			if !scope.qualifies(typed.X) {
				return false
			}
			if star {
				return typed.Sel.Name == "SecretWrite"
			}
			return typed.Sel.Name == "ApiKeyView"
		case *ast.Ident:
			if !scope.dot {
				return false
			}
			if star {
				return typed.Name == "SecretWrite"
			}
			return typed.Name == "ApiKeyView"
		}
		return false
	default:
		return false
	}
}

func checkAPIKeyField(ctx fileContext, field *ast.Field) []Violation {
	jsonTag, malformed := fieldJSONTag(field.Tag)
	if malformed {
		return []Violation{ctx.violation(field.Tag.Pos(), leakRule,
			fmt.Sprintf("struct tag %s in internal/%s is malformed, so its json name cannot be verified", field.Tag.Value, ctx.layer),
			leakTagFix)}
	}
	if jsonTag == "-" {
		return nil
	}
	if name := strings.Split(jsonTag, ",")[0]; jsonTag != "" && isAPIKeyName(name) {
		if name == "api_key" && isSafeAPIKeyEnvelope(ctx, field.Type) {
			return nil
		}
		return []Violation{ctx.violation(field.Tag.Pos(), leakRule,
			fmt.Sprintf("struct JSON tag %q in internal/%s exposes api_key", jsonTag, ctx.layer),
			leakFieldFix)}
	}
	var violations []Violation
	for _, name := range field.Names {
		if isAPIKeyName(name.Name) {
			violations = append(violations, ctx.violation(name.Pos(), leakRule,
				fmt.Sprintf("field %q in internal/%s serialises an API key under its own or a renamed JSON name", name.Name, ctx.layer),
				leakFieldFix))
		}
	}
	return violations
}

func checkStructFields(ctx fileContext, structType *ast.StructType, store importScope, local map[string]bool) []Violation {
	var violations []Violation
	for _, field := range structType.Fields.List {
		if referencesSecretBearingType(field.Type, store, local) {
			violations = append(violations, ctx.violation(field.Pos(), leakRule,
				fmt.Sprintf("field in internal/%s carries a store config type whose JSON includes api_key", ctx.layer),
				leakStoreTypeFix))
			continue
		}
		violations = append(violations, checkAPIKeyField(ctx, field)...)
	}
	return violations
}

func checkMapLiteralKeys(ctx fileContext, literal *ast.CompositeLit) []Violation {
	var violations []Violation
	for _, elt := range literal.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		keyLit, ok := kv.Key.(*ast.BasicLit)
		if !ok || keyLit.Kind != token.STRING {
			continue
		}
		keyVal := unquote(keyLit)
		if isAPIKeyName(keyVal) {
			violations = append(violations, ctx.violation(keyLit.Pos(), leakRule,
				fmt.Sprintf("map literal key %q in internal/%s risks leaking api_key in API responses", keyVal, ctx.layer),
				leakMapKeyFix))
		}
	}
	return violations
}

func checkNoAPIKeyJSONLeak(ctx fileContext) []Violation {
	if ctx.layer != "server" && ctx.layer != "runtime" {
		return nil
	}
	storePath := ctx.modulePath + "/internal/store"
	store := importScopeFor(ctx.imports, storePath)
	local := secretBearingLocalTypes(ctx.packageContexts, storePath)

	var violations []Violation
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		switch typed := n.(type) {
		case *ast.StructType:
			if typed.Fields != nil {
				violations = append(violations, checkStructFields(ctx, typed, store, local)...)
			}
		case *ast.CompositeLit:
			violations = append(violations, checkMapLiteralKeys(ctx, typed)...)
		}
		return true
	})
	return violations
}
