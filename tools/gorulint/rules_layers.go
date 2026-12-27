package main

import (
	"fmt"
	"strings"
)

func checkNoInternalImportOutsideLayers(ctx fileContext) []Violation {
	if ctx.relPath == "main.go" || strings.HasPrefix(ctx.relPath, "internal/") {
		return nil
	}

	internalPkg := ctx.modulePath + "/internal"
	var violations []Violation
	for _, imp := range collectImports(ctx.file) {
		if imp.path != internalPkg && !strings.HasPrefix(imp.path, internalPkg+"/") {
			continue
		}
		violations = append(violations, ctx.violation(imp.spec.Path.Pos(), "arch/no-internal-import-outside-layers",
			fmt.Sprintf("%s imports %s from outside the layer DAG", ctx.displayPath, imp.path),
			"Only main.go and the registered internal layers may import internal packages; move the code under internal/ and register it in allowedLayerImports of tools/gorulint/rules_arch.go"))
	}
	return violations
}
