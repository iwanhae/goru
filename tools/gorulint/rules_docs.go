package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	architectureDocRule     = "docs/architecture-max-lines"
	architectureDocName     = "ARCHITECTURE.md"
	maxArchitectureDocLines = 99
)

func checkArchitectureDoc(cwd, modRoot string) ([]Violation, error) {
	absPath := filepath.Join(modRoot, architectureDocName)
	displayPath := formatDisplayPath(cwd, absPath)
	src, err := os.ReadFile(absPath)
	if errors.Is(err, os.ErrNotExist) {
		return []Violation{violationAt(displayPath, 1, 1, architectureDocRule,
			"ARCHITECTURE.md is missing",
			"Add it next to go.mod and describe the layers, data flow, and conventions in under 100 lines")}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", displayPath, err)
	}
	src = bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF})
	if len(bytes.TrimSpace(src)) == 0 {
		return []Violation{violationAt(displayPath, 1, 1, architectureDocRule,
			"ARCHITECTURE.md is empty",
			"Describe the layers, data flow, and conventions in under 100 lines")}, nil
	}

	lines := countPhysicalLines(src)
	if lines <= maxArchitectureDocLines {
		return nil, nil
	}
	return []Violation{violationAt(
		displayPath,
		maxArchitectureDocLines+1,
		1,
		architectureDocRule,
		fmt.Sprintf("ARCHITECTURE.md has %d lines (maximum %d)", lines, maxArchitectureDocLines),
		"Do not delete information: compress the description by stating microscopic detail at a higher level of abstraction (per-file and per-function detail becomes layer responsibilities; usage goes to README.md; fix instructions live in lint messages)",
	)}, nil
}
