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

var allowedGoDirectives = map[string]bool{
	"//go:build":    true,
	"//go:debug":    true,
	"//go:embed":    true,
	"//go:generate": true,
}

func isGoDirective(text string) bool {
	verb := strings.SplitN(text, " ", 2)[0]
	return allowedGoDirectives[verb]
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
			msg := "comments are forbidden in Go source files (only //go:build, //go:debug, //go:embed, and //go:generate directives are allowed)"
			fix := "Remove this comment and express intent via clear naming and structure"
			if strings.HasPrefix(comment.Text, "//go:") {
				msg = "unknown //go: directive; only //go:build, //go:debug, //go:embed, and //go:generate are compiler directives, everything else is a comment"
			}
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
