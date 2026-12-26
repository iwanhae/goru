package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const defaultModulePath = "goru"

type modRootInfo struct {
	root       string
	modulePath string
	found      bool
}

func lookupModuleRoot(cache map[string]modRootInfo, startDir string) (modRootInfo, error) {
	dir := filepath.Clean(startDir)
	var visited []string

	for {
		if info, ok := cache[dir]; ok {
			for _, v := range visited {
				cache[v] = info
			}
			return info, nil
		}
		visited = append(visited, dir)

		candidate := filepath.Join(dir, "go.mod")
		stat, err := os.Stat(candidate)
		if err == nil && !stat.IsDir() {
			src, readErr := os.ReadFile(candidate)
			if readErr != nil {
				return modRootInfo{}, fmt.Errorf("read %s: %w", candidate, readErr)
			}
			info := modRootInfo{
				root:       dir,
				modulePath: parseModulePath(src),
				found:      true,
			}
			for _, v := range visited {
				cache[v] = info
			}
			return info, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return modRootInfo{}, fmt.Errorf("stat %s: %w", candidate, err)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			info := modRootInfo{}
			for _, v := range visited {
				cache[v] = info
			}
			return info, nil
		}
		dir = parent
	}
}

func parseModulePath(src []byte) string {
	for _, raw := range strings.Split(string(src), "\n") {
		code := strings.TrimSpace(stripGoModComment(strings.TrimSuffix(raw, "\r")))
		if code == "" {
			continue
		}
		fields := strings.Fields(code)
		if len(fields) >= 2 && fields[0] == "module" {
			return strings.Trim(fields[1], "\"`")
		}
	}
	return ""
}

func checkZeroExternalDeps(displayPath string, src []byte) []Violation {
	var violations []Violation
	inRequireBlock := false

	for idx, raw := range strings.Split(string(src), "\n") {
		lineNum := idx + 1
		rawLine := strings.TrimSuffix(raw, "\r")
		code := strings.TrimSpace(stripGoModComment(rawLine))
		if code == "" {
			continue
		}
		col := firstNonSpaceCol(rawLine)

		if inRequireBlock {
			switch {
			case code == ")" || strings.HasPrefix(code, ")"):
				inRequireBlock = false
			case strings.HasSuffix(code, ")"):
				entry := strings.TrimSpace(strings.TrimSuffix(code, ")"))
				if entry != "" {
					violations = append(violations, newExternalDepViolation(displayPath, lineNum, col, entry))
				}
				inRequireBlock = false
			default:
				violations = append(violations, newExternalDepViolation(displayPath, lineNum, col, code))
			}
			continue
		}

		if !isRequireDirective(code) {
			continue
		}
		rest := strings.TrimSpace(code[len("require"):])
		switch {
		case strings.HasPrefix(rest, "("):
			inner := strings.TrimSpace(rest[1:])
			switch {
			case inner == "":
				inRequireBlock = true
			case inner == ")":
			case strings.HasSuffix(inner, ")"):
				entry := strings.TrimSpace(strings.TrimSuffix(inner, ")"))
				if entry != "" {
					violations = append(violations, newExternalDepViolation(displayPath, lineNum, col, entry))
				}
			default:
				violations = append(violations, newExternalDepViolation(displayPath, lineNum, col, inner))
				inRequireBlock = true
			}
		case rest != "":
			violations = append(violations, newExternalDepViolation(displayPath, lineNum, col, rest))
		}
	}

	return violations
}

func isRequireDirective(code string) bool {
	if !strings.HasPrefix(code, "require") {
		return false
	}
	if len(code) == len("require") {
		return true
	}
	next := code[len("require")]
	return next == ' ' || next == '\t' || next == '('
}

func stripGoModComment(line string) string {
	inDouble := false
	inBacktick := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case inDouble:
			if ch == '\\' && i+1 < len(line) {
				i++
			} else if ch == '"' {
				inDouble = false
			}
		case inBacktick:
			if ch == '`' {
				inBacktick = false
			}
		default:
			switch ch {
			case '"':
				inDouble = true
			case '`':
				inBacktick = true
			case '/':
				if i+1 < len(line) && line[i+1] == '/' {
					return line[:i]
				}
			}
		}
	}
	return line
}

func firstNonSpaceCol(line string) int {
	for i := 0; i < len(line); i++ {
		if line[i] != ' ' && line[i] != '\t' {
			return i + 1
		}
	}
	return 1
}

func newExternalDepViolation(displayPath string, line, col int, dep string) Violation {
	return Violation{
		File:    displayPath,
		Line:    line,
		Col:     col,
		Rule:    "arch/zero-external-deps",
		Message: fmt.Sprintf("external dependency %q is forbidden in go.mod (zero external Go dependencies policy)", dep),
		Fix:     "Remove the require directive and implement the functionality using only the Go standard library",
	}
}
