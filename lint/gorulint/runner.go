package main

import (
	"cmp"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type Violation struct {
	File    string
	Line    int
	Col     int
	Rule    string
	Message string
	Fix     string
}

func (v Violation) String() string {
	return fmt.Sprintf(
		"%s:%d:%d: [%s] %s. %s",
		v.File,
		v.Line,
		v.Col,
		v.Rule,
		strings.TrimSuffix(v.Message, "."),
		v.Fix,
	)
}

func violationAt(displayPath string, line, col int, rule, message, fix string) Violation {
	return Violation{File: displayPath, Line: line, Col: col, Rule: rule, Message: message, Fix: fix}
}

type fileContext struct {
	absPath         string
	relPath         string
	displayPath     string
	layer           string
	modulePath      string
	modRoot         string
	isTest          bool
	testOnly        bool
	src             []byte
	fset            *token.FileSet
	file            *ast.File
	imports         []importBinding
	packageContexts []fileContext
}

func (ctx fileContext) violationAt(line, col int, rule, message, fix string) Violation {
	return violationAt(ctx.displayPath, line, col, rule, message, fix)
}

func (ctx fileContext) violation(pos token.Pos, rule, message, fix string) Violation {
	p := ctx.fset.Position(pos)
	return ctx.violationAt(p.Line, p.Column, rule, message, fix)
}

var skippedEverywhere = map[string]bool{".git": true}

var skippedUnderWeb = map[string]bool{"vendor": true, "node_modules": true}

const webTreeDir = "web"

func run(args []string, stdout, stderr io.Writer) int {
	flagSet := flag.NewFlagSet("gorulint", flag.ContinueOnError)
	flagSet.SetOutput(stderr)
	if err := flagSet.Parse(args); err != nil {
		return 2
	}

	targets := flagSet.Args()
	if len(targets) == 0 {
		targets = []string{"."}
	}

	violations, err := lintTargets(targets)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gorulint: %v\n", err)
		return 2
	}

	if len(violations) == 0 {
		return 0
	}

	for _, v := range violations {
		_, _ = fmt.Fprintln(stdout, v.String())
	}
	return 1
}

func lintTargets(targets []string) ([]Violation, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("resolve working directory: %w", err)
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, fmt.Errorf("resolve the symlinks of the working directory %q: %w", cwd, err)
	}

	modCache := make(map[string]modRootInfo)
	goFiles, modFiles, err := collectTargets(targets, cwd, modCache)
	if err != nil {
		return nil, err
	}

	docRoots := make(map[string]bool)
	var violations []Violation

	for _, modFile := range modFiles {
		src, readErr := os.ReadFile(modFile)
		if readErr != nil {
			return nil, fmt.Errorf("read %s: %w", modFile, readErr)
		}
		modPath, parseErr := parseModuleDirective(src)
		if parseErr != nil {
			return nil, fmt.Errorf("%s: %w", formatDisplayPath(cwd, modFile), parseErr)
		}
		if !strings.Contains(modPath, "/apps/") {
			violations = append(violations, checkZeroExternalDeps(formatDisplayPath(cwd, modFile), src)...)
			docRoots[filepath.Dir(modFile)] = true
		}
	}

	contexts := make([]fileContext, 0, len(goFiles))
	packages := make(map[string][]fileContext)
	for _, absPath := range goFiles {
		ctx, fileErr := resolveFileContext(absPath, cwd, modCache)
		if fileErr != nil {
			return nil, fileErr
		}
		if !strings.Contains(ctx.modulePath, "/apps/") {
			docRoots[ctx.modRoot] = true
		}
		packages[packageKey(ctx)] = append(packages[packageKey(ctx)], ctx)
		contexts = append(contexts, ctx)
	}
	for i := range contexts {
		contexts[i].packageContexts = packages[packageKey(contexts[i])]
		violations = append(violations, lintFile(contexts[i])...)
	}

	for _, root := range slices.Sorted(maps.Keys(docRoots)) {
		docViolations, docErr := checkArchitectureDoc(cwd, root)
		if docErr != nil {
			return nil, docErr
		}
		violations = append(violations, docViolations...)
	}

	if err := incompleteViolationError(violations); err != nil {
		return nil, err
	}

	slices.SortFunc(violations, compareViolation)
	violations = slices.Compact(violations)
	return violations, nil
}

func packageKey(ctx fileContext) string {
	return filepath.Dir(ctx.absPath) + "\x00" + ctx.file.Name.Name
}

func incompleteViolationError(violations []Violation) error {
	for _, v := range violations {
		var empty []string
		if v.Message == "" {
			empty = append(empty, "Violation.Message")
		}
		if v.Fix == "" {
			empty = append(empty, "Violation.Fix")
		}
		if len(empty) > 0 {
			return fmt.Errorf("rule %s reported %s:%d with an empty %s; every violation must set both Violation.Message and Violation.Fix", v.Rule, v.File, v.Line, strings.Join(empty, " and "))
		}
	}
	return nil
}

func isGoFileName(name string) bool {
	return strings.HasSuffix(name, ".go")
}

func collectTargets(targets []string, cwd string, modCache map[string]modRootInfo) (goFiles, modFiles []string, err error) {
	seen := make(map[string]bool)
	add := func(path string, strict bool) error {
		if seen[path] {
			return nil
		}
		name := filepath.Base(path)
		switch {
		case name == "go.mod":
			modFiles = append(modFiles, path)
		case isGoFileName(name):
			goFiles = append(goFiles, path)
		case strict:
			return fmt.Errorf("unsupported target file %q: expected .go file or go.mod", formatDisplayPath(cwd, path))
		default:
			return nil
		}
		seen[path] = true
		return nil
	}

	for _, arg := range targets {
		norm, err := normalizeTarget(arg)
		if err != nil {
			return nil, nil, err
		}

		absTarget, err := filepath.Abs(norm)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve %q: %w", arg, err)
		}
		absTarget, err = filepath.EvalSymlinks(filepath.Clean(absTarget))
		if err != nil {
			return nil, nil, fmt.Errorf("resolve the symlinks of %q: %w", arg, err)
		}

		info, err := os.Stat(absTarget)
		if err != nil {
			return nil, nil, fmt.Errorf("stat %q: %w", arg, err)
		}

		if !info.IsDir() {
			if err := add(absTarget, true); err != nil {
				return nil, nil, err
			}
			continue
		}

		found := 0
		walkErr := filepath.WalkDir(absTarget, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				if isGoFileName(d.Name()) || d.Name() == "go.mod" {
					found++
				}
				return add(filepath.Clean(path), false)
			}
			if path == absTarget {
				return nil
			}
			if skippedEverywhere[d.Name()] {
				return filepath.SkipDir
			}
			if !skippedUnderWeb[d.Name()] {
				return nil
			}
			underWeb, skipErr := underWebTree(path, modCache)
			if skipErr != nil {
				return skipErr
			}
			if underWeb {
				return filepath.SkipDir
			}
			return nil
		})
		if walkErr != nil {
			return nil, nil, fmt.Errorf("walk %q: %w", arg, walkErr)
		}
		if found == 0 {
			return nil, nil, fmt.Errorf("directory target %q holds neither a Go file nor a go.mod, so there is nothing to lint; pass the module root, a directory with .go files, a go.mod, or a .go file", formatDisplayPath(cwd, absTarget))
		}
	}

	slices.Sort(goFiles)
	slices.Sort(modFiles)

	return goFiles, modFiles, nil
}

func underWebTree(dir string, cache map[string]modRootInfo) (bool, error) {
	info, err := lookupModuleRoot(cache, dir)
	if err != nil || !info.found {
		return false, err
	}
	rel, err := filepath.Rel(info.root, dir)
	if err != nil {
		return false, fmt.Errorf("relativize %s against module root %s: %w", dir, info.root, err)
	}
	return strings.HasPrefix(filepath.ToSlash(rel), webTreeDir+"/"), nil
}

func normalizeTarget(arg string) (string, error) {
	if strings.TrimSpace(arg) == "" {
		return "", fmt.Errorf("empty target argument")
	}
	slashed := filepath.ToSlash(arg)
	switch {
	case slashed == "...":
		return ".", nil
	case strings.HasSuffix(slashed, "/..."):
		trimmed := strings.TrimSuffix(slashed, "/...")
		if trimmed == "" {
			return "/", nil
		}
		return filepath.FromSlash(trimmed), nil
	default:
		return filepath.Clean(arg), nil
	}
}

func resolveFileContext(absPath, cwd string, modCache map[string]modRootInfo) (fileContext, error) {
	modInfo, err := lookupModuleRoot(modCache, filepath.Dir(absPath))
	if err != nil {
		return fileContext{}, err
	}
	if !modInfo.found || modInfo.modulePath == "" {
		return fileContext{}, fmt.Errorf("%s is not inside a Go module with a module path; gorulint needs a go.mod above the linted files", formatDisplayPath(cwd, absPath))
	}
	relPath, err := filepath.Rel(modInfo.root, absPath)
	if err != nil {
		return fileContext{}, fmt.Errorf("relativize %s against module root %s: %w", formatDisplayPath(cwd, absPath), modInfo.root, err)
	}

	src, err := os.ReadFile(absPath)
	if err != nil {
		return fileContext{}, fmt.Errorf("read %s: %w", absPath, err)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, absPath, src, parser.ParseComments)
	if err != nil {
		return fileContext{}, fmt.Errorf("parse %s: %w", formatDisplayPath(cwd, absPath), err)
	}
	inDefaultBuild, err := build.Default.MatchFile(filepath.Dir(absPath), filepath.Base(absPath))
	if err != nil {
		return fileContext{}, fmt.Errorf("match the build constraints of %s: %w", formatDisplayPath(cwd, absPath), err)
	}

	return fileContext{
		absPath:     absPath,
		relPath:     filepath.ToSlash(relPath),
		displayPath: formatDisplayPath(cwd, absPath),
		layer:       resolveLayer(absPath, modInfo.root),
		modulePath:  modInfo.modulePath,
		modRoot:     modInfo.root,
		isTest:      strings.HasSuffix(absPath, "_test.go"),
		testOnly:    strings.HasSuffix(absPath, "_test.go") || !inDefaultBuild,
		src:         src,
		fset:        fset,
		file:        file,
		imports:     collectImports(file),
	}, nil
}

func lintFile(ctx fileContext) []Violation {
	var violations []Violation
	violations = append(violations, checkLayerImports(ctx)...)
	violations = append(violations, checkNoInternalImportOutsideLayers(ctx)...)
	violations = append(violations, checkNoHTTPInCore(ctx)...)
	violations = append(violations, checkNoFatalOutsideMain(ctx)...)
	violations = append(violations, checkNoInitFunc(ctx)...)
	violations = append(violations, checkNoAPIKeyJSONLeak(ctx)...)
	violations = append(violations, checkNoDirectPersistence(ctx)...)
	violations = append(violations, checkToolDecodeArgs(ctx)...)
	violations = append(violations, checkNoSwallowedError(ctx)...)
	violations = append(violations, checkMaxFileLines(ctx)...)
	violations = append(violations, checkNoComments(ctx)...)
	return violations
}

func formatDisplayPath(cwd, absPath string) string {
	if rel, err := filepath.Rel(cwd, absPath); err == nil && rel != "." && isWithinBase(rel) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(filepath.Clean(absPath))
}

func isWithinBase(rel string) bool {
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func compareViolation(a, b Violation) int {
	return cmp.Or(
		cmp.Compare(a.File, b.File),
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Col, b.Col),
		cmp.Compare(a.Rule, b.Rule),
		cmp.Compare(a.Message, b.Message),
		cmp.Compare(a.Fix, b.Fix),
	)
}
