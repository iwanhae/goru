package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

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
			modulePath, parseErr := parseModuleDirective(src)
			if parseErr != nil {
				return modRootInfo{}, fmt.Errorf("parse %s: %w", candidate, parseErr)
			}
			info := modRootInfo{
				root:       dir,
				modulePath: modulePath,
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

func parseModuleDirective(src []byte) (string, error) {
	var modulePath string
	found := false
	inBlock := false
	for idx, raw := range strings.Split(string(src), "\n") {
		lineNum := idx + 1
		code := strings.TrimSpace(stripGoModComment(strings.TrimSuffix(raw, "\r")))
		if code == "" {
			continue
		}
		if inBlock {
			if strings.HasPrefix(code, ")") {
				inBlock = false
			}
			continue
		}
		fields := strings.Fields(code)
		if fields[0] == "module" {
			if found {
				return "", fmt.Errorf("line %d: duplicate module directive", lineNum)
			}
			if len(fields) != 2 {
				return "", fmt.Errorf("line %d: malformed module directive %q", lineNum, code)
			}
			value := fields[1]
			if strings.HasPrefix(value, "\"") || strings.HasPrefix(value, "`") {
				unquoted, err := strconv.Unquote(value)
				if err != nil {
					return "", fmt.Errorf("line %d: malformed module directive %q: %w", lineNum, code, err)
				}
				value = unquoted
			} else if strings.ContainsAny(value, "\"`") {
				return "", fmt.Errorf("line %d: malformed module directive %q", lineNum, code)
			}
			if value == "" || strings.ContainsAny(value, " \t\r\n\"`()") {
				return "", fmt.Errorf("line %d: empty or malformed module path %q", lineNum, value)
			}
			modulePath = value
			found = true
			continue
		}
		if len(fields) >= 2 && fields[1] == "(" && !strings.HasSuffix(code, ")") {
			inBlock = true
		}
	}
	if !found {
		return "", fmt.Errorf("go.mod has no module directive")
	}
	return modulePath, nil
}

func checkZeroExternalDeps(displayPath string, src []byte) []Violation {
	var violations []Violation
	report := func(line, col int, dep string) {
		violations = append(violations, violationAt(displayPath, line, col, "arch/zero-external-deps",
			fmt.Sprintf("external dependency %q is forbidden in go.mod (zero external Go dependencies policy)", dep),
			"Remove the require directive and implement the functionality using only the Go standard library"))
	}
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
					report(lineNum, col, entry)
				}
				inRequireBlock = false
			default:
				report(lineNum, col, code)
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
					report(lineNum, col, entry)
				}
			default:
				report(lineNum, col, inner)
				inRequireBlock = true
			}
		case rest != "":
			report(lineNum, col, rest)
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
