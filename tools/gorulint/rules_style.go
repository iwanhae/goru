package main

import (
	"bytes"
	"fmt"
	"strings"
)

const maxFileLines = 600

func countPhysicalLines(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	n := bytes.Count(src, []byte{'\n'})
	if src[len(src)-1] != '\n' {
		n++
	}
	return n
}

func checkMaxFileLines(ctx fileContext) []Violation {
	if ctx.isTest {
		return nil
	}
	lines := countPhysicalLines(ctx.src)
	if lines <= maxFileLines {
		return nil
	}
	return []Violation{
		{
			File:    ctx.displayPath,
			Line:    maxFileLines + 1,
			Col:     1,
			Rule:    "arch/max-file-lines",
			Message: fmt.Sprintf("file has %d physical lines (maximum allowed is %d)", lines, maxFileLines),
			Fix:     "Split cohesive responsibilities into separate files within the same package (each <= 600 lines)",
		},
	}
}

func isGoDirective(text string) bool {
	return len(text) > len("//go:") &&
		strings.HasPrefix(text, "//go:") &&
		text[5] >= 'a' && text[5] <= 'z'
}

func checkNoComments(ctx fileContext) []Violation {
	var violations []Violation
	for _, group := range ctx.file.Comments {
		for _, comment := range group.List {
			if isGoDirective(comment.Text) {
				continue
			}
			pos := ctx.fset.Position(comment.Pos())
			lower := strings.ToLower(comment.Text)
			msg := "comments are forbidden in Go source files (only //go: compiler directives are allowed)"
			fix := "Remove this comment and express intent via clear naming and structure"
			if strings.Contains(lower, "nolint") || strings.Contains(lower, "gorulint") {
				msg = "inline lint suppression comment is forbidden"
				fix = "Fix the underlying issue instead of suppressing the linter"
			}
			violations = append(violations, Violation{
				File:    ctx.displayPath,
				Line:    pos.Line,
				Col:     pos.Column,
				Rule:    "style/no-comments",
				Message: msg,
				Fix:     fix,
			})
		}
	}
	return violations
}
