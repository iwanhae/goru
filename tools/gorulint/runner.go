package main

import (
	"cmp"
	"flag"
	"fmt"
	"go/ast"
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

type fileContext struct {
	absPath      string
	relPath      string
	displayPath  string
	layer        string
	modulePath   string
	modRoot      string
	isTest       bool
	src          []byte
	fset         *token.FileSet
	file         *ast.File
	packageFiles []*ast.File
}

func (ctx fileContext) violationAt(line, col int, rule, message, fix string) Violation {
	return Violation{File: ctx.displayPath, Line: line, Col: col, Rule: rule, Message: message, Fix: fix}
}

func (ctx fileContext) violation(pos token.Pos, rule, message, fix string) Violation {
	p := ctx.fset.Position(pos)
	return ctx.violationAt(p.Line, p.Column, rule, message, fix)
}

type collectedFile struct {
	absPath string
}

var skippedDirs = map[string]bool{
	".git":         true,
	"vendor":       true,
	"node_modules": true,
}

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

	modCache := make(map[string]modRootInfo)
	goFiles, modFiles, err := collectTargets(targets, modCache)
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
		violations = append(violations, checkZeroExternalDeps(formatDisplayPath(cwd, modFile), src)...)
		docRoots[filepath.Dir(modFile)] = true
	}

	contexts := make([]fileContext, 0, len(goFiles))
	packages := make(map[string][]*ast.File)
	for _, cf := range goFiles {
		ctx, fileErr := resolveFileContext(cf, cwd, modCache)
		if fileErr != nil {
			return nil, fileErr
		}
		docRoots[ctx.modRoot] = true
		key := packageKey(ctx.file, ctx.absPath)
		packages[key] = append(packages[key], ctx.file)
		contexts = append(contexts, ctx)
	}
	for i := range contexts {
		contexts[i].packageFiles = packages[packageKey(contexts[i].file, contexts[i].absPath)]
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

func packageKey(file *ast.File, absPath string) string {
	return filepath.Dir(absPath) + "\x00" + file.Name.Name
}

func incompleteViolationError(violations []Violation) error {
	for _, v := range violations {
		if v.Message == "" || v.Fix == "" {
			return fmt.Errorf("rule %s reported %s:%d without a fix; every violation must set both Violation.Message and Violation.Fix", v.Rule, v.File, v.Line)
		}
	}
	return nil
}

func collectTargets(targets []string, modCache map[string]modRootInfo) ([]collectedFile, []string, error) {
	seenGo := make(map[string]bool)
	seenMod := make(map[string]bool)
	var goFiles []collectedFile
	var modFiles []string

	for _, arg := range targets {
		norm, err := normalizeTarget(arg)
		if err != nil {
			return nil, nil, err
		}

		absTarget, err := filepath.Abs(norm)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve %q: %w", arg, err)
		}
		absTarget = filepath.Clean(absTarget)

		info, err := os.Stat(absTarget)
		if err != nil {
			return nil, nil, fmt.Errorf("stat %q: %w", arg, err)
		}

		if !info.IsDir() {
			base := filepath.Base(absTarget)
			switch {
			case base == "go.mod":
				if !seenMod[absTarget] {
					seenMod[absTarget] = true
					modFiles = append(modFiles, absTarget)
				}
			case strings.HasSuffix(base, ".go"):
				if !seenGo[absTarget] {
					seenGo[absTarget] = true
					goFiles = append(goFiles, collectedFile{absPath: absTarget})
				}
			default:
				return nil, nil, fmt.Errorf("unsupported target file %q: expected .go file or go.mod", arg)
			}
			continue
		}

		walkErr := filepath.WalkDir(absTarget, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != absTarget && skippedDirs[d.Name()] {
					skip, skipErr := skipDirectory(path, modCache)
					if skipErr != nil {
						return skipErr
					}
					if skip {
						return filepath.SkipDir
					}
				}
				return nil
			}
			cleanPath := filepath.Clean(path)
			switch {
			case d.Name() == "go.mod":
				if !seenMod[cleanPath] {
					seenMod[cleanPath] = true
					modFiles = append(modFiles, cleanPath)
				}
			case strings.HasSuffix(d.Name(), ".go"):
				if !seenGo[cleanPath] {
					seenGo[cleanPath] = true
					goFiles = append(goFiles, collectedFile{absPath: cleanPath})
				}
			}
			return nil
		})
		if walkErr != nil {
			return nil, nil, fmt.Errorf("walk %q: %w", arg, walkErr)
		}
	}

	slices.SortFunc(goFiles, func(a, b collectedFile) int {
		return cmp.Compare(a.absPath, b.absPath)
	})
	slices.Sort(modFiles)

	return goFiles, modFiles, nil
}

func skipDirectory(dir string, cache map[string]modRootInfo) (bool, error) {
	if filepath.Base(dir) == ".git" {
		return true, nil
	}
	info, err := lookupModuleRoot(cache, dir)
	if err != nil || !info.found {
		return false, err
	}
	rel, err := filepath.Rel(info.root, dir)
	if err != nil {
		return false, fmt.Errorf("relativize %s against module root %s: %w", dir, info.root, err)
	}
	relSlash := filepath.ToSlash(rel)
	return relSlash == webTreeDir || strings.HasPrefix(relSlash, webTreeDir+"/"), nil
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

func resolveFileContext(cf collectedFile, cwd string, modCache map[string]modRootInfo) (fileContext, error) {
	modInfo, err := lookupModuleRoot(modCache, filepath.Dir(cf.absPath))
	if err != nil {
		return fileContext{}, err
	}
	if !modInfo.found || modInfo.modulePath == "" {
		return fileContext{}, fmt.Errorf("%s is not inside a Go module with a module path; gorulint needs a go.mod above the linted files", formatDisplayPath(cwd, cf.absPath))
	}
	relPath, err := filepath.Rel(modInfo.root, cf.absPath)
	if err != nil {
		return fileContext{}, fmt.Errorf("relativize %s against module root %s: %w", formatDisplayPath(cwd, cf.absPath), modInfo.root, err)
	}

	src, err := os.ReadFile(cf.absPath)
	if err != nil {
		return fileContext{}, fmt.Errorf("read %s: %w", cf.absPath, err)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, cf.absPath, src, parser.ParseComments)
	if err != nil {
		return fileContext{}, fmt.Errorf("parse %s: %w", formatDisplayPath(cwd, cf.absPath), err)
	}

	return fileContext{
		absPath:     cf.absPath,
		relPath:     filepath.ToSlash(relPath),
		displayPath: formatDisplayPath(cwd, cf.absPath),
		layer:       resolveLayer(cf.absPath, modInfo.root),
		modulePath:  modInfo.modulePath,
		modRoot:     modInfo.root,
		isTest:      strings.HasSuffix(cf.absPath, "_test.go"),
		src:         src,
		fset:        fset,
		file:        file,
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
