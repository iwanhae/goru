package main

import (
	"fmt"
	"go/ast"
)

const (
	toolDecodeArgsRule = "arch/tool-decode-args"
	toolDecodeArgsFix  = "Decode arguments with decodeArgs(raw, &args) in internal/tool/tool.go so unknown fields are rejected and JSON errors use the policy messages"
)

var toolRawJSONDecodeMembers = map[string]bool{
	"Unmarshal":  true,
	"NewDecoder": true,
}

func checkToolDecodeArgs(ctx fileContext) []Violation {
	if ctx.layer != "tool" || ctx.isTest || ctx.relPath == "internal/tool/tool.go" {
		return nil
	}
	var violations []Violation
	for _, imp := range ctx.imports {
		if imp.path == "encoding/json" && imp.localName == "." {
			violations = append(violations, ctx.violation(imp.spec.Pos(), toolDecodeArgsRule,
				`internal/tool must not dot-import "encoding/json" because bare Unmarshal and NewDecoder bypass decodeArgs`,
				"Import encoding/json under its package name so the rule can check every decode call"))
		}
	}
	jsonScope := importScopeFor(ctx.imports, "encoding/json")
	ast.Inspect(ctx.file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || !jsonScope.selects(sel, toolRawJSONDecodeMembers) {
			return true
		}
		violations = append(violations, ctx.violation(sel.Pos(), toolDecodeArgsRule,
			fmt.Sprintf("internal/tool uses encoding/json.%s, which bypasses the strict argument decoder", sel.Sel.Name),
			toolDecodeArgsFix))
		return true
	})
	return violations
}
