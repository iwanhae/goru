package main

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const maxFileLines = 600

func countPhysicalLines(src []byte) int {
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	src = bytes.ReplaceAll(src, []byte("\r"), []byte("\n"))
	if len(src) == 0 {
		return 0
	}
	n := bytes.Count(src, []byte{'\n'})
	if src[len(src)-1] != '\n' {
		n++
	}
	return n
}

var allowedGoDirectives = map[string]bool{
	"//go:build":    true,
	"//go:debug":    true,
	"//go:embed":    true,
	"//go:generate": true,
}

func isGoDirective(text string) bool {
	fields := strings.Fields(text)
	return len(fields) > 0 && allowedGoDirectives[fields[0]]
}

func checkMaxFileLines(ctx fileContext) []Violation {
	if ctx.isTest {
		return nil
	}
	lines := countPhysicalLines(ctx.src)
	if lines <= maxFileLines {
		return nil
	}
	return []Violation{ctx.violationAt(maxFileLines+1, 1, "arch/max-file-lines",
		fmt.Sprintf("file has %d physical lines (maximum allowed is %d)", lines, maxFileLines),
		fmt.Sprintf("Split cohesive responsibilities into separate files within the same package (each <= %d lines)", maxFileLines))}
}

var suppressionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^//\s*nolint(:|\s|$)`),
	regexp.MustCompile(`(?i)^//\s*gorulint:ignore`),
}

func allowedDirectivesText() string {
	directives := make([]string, 0, len(allowedGoDirectives))
	for directive := range allowedGoDirectives {
		directives = append(directives, directive)
	}
	sort.Strings(directives)
	return strings.Join(directives, ", ")
}

func checkNoComments(ctx fileContext) []Violation {
	var violations []Violation
	for _, group := range ctx.file.Comments {
		for _, comment := range group.List {
			if isGoDirective(comment.Text) {
				continue
			}
			msg := fmt.Sprintf("comments are forbidden in Go source files (only %s directives are allowed)", allowedDirectivesText())
			fix := "Remove this comment and express intent via clear naming and structure"
			if strings.HasPrefix(comment.Text, "//go:") {
				msg = fmt.Sprintf("unknown //go: directive; only %s are toolchain directives, everything else is a comment", allowedDirectivesText())
			}
			for _, pattern := range suppressionPatterns {
				if pattern.MatchString(comment.Text) {
					msg = "inline lint suppression comment is forbidden"
					fix = "Fix the underlying issue instead of suppressing the linter"
				}
			}
			violations = append(violations, ctx.violation(comment.Pos(), "style/no-comments", msg, fix))
		}
	}
	return violations
}
