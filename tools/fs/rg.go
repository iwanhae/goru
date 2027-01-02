package fs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"goru/core/llm"
	"goru/core/tool"
)

const (
	defaultRGLimit   = 100
	maxRGLimit       = 1000
	maxRGLineBytes   = 1000
	rgTimeout        = 30 * time.Second
	maxRGOutputBytes = 8 << 20
	maxRGStderrBytes = 64 << 10
)

var rgOutputLimitNote = fmt.Sprintf("\n[rg output exceeded the %d MiB capture limit and was stopped; narrow the search with a path or glob]", maxRGOutputBytes>>20)

type limitedBuffer struct {
	buf     bytes.Buffer
	limit   int64
	exceeds bool
	onLimit func()
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.exceeds {
		return len(p), nil
	}
	remaining := b.limit - int64(b.buf.Len())
	if int64(len(p)) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.exceeds = true
		if b.onLimit != nil {
			b.onLimit()
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

type rgTool struct {
	workdir string
	rgPath  string
}

func NewRGTool(workdir, rgPath string) tool.Tool {
	if rgPath == "" {
		rgPath = "rg"
	}
	return &rgTool{workdir: workdir, rgPath: rgPath}
}

func (t *rgTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "rg",
		Description: "Search file contents using ripgrep (rg). Respects .gitignore and skips binaries by default.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Regex pattern (or literal string when literal=true) to search for.",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "File or directory to search (default: '.').",
				},
				"glob": map[string]any{
					"type":        "string",
					"description": "Optional glob pattern to filter files (e.g. '*.go').",
				},
				"ignore_case": map[string]any{
					"type":        "boolean",
					"description": "Perform case-insensitive matching (-i).",
				},
				"literal": map[string]any{
					"type":        "boolean",
					"description": "Treat pattern as a literal string (-F).",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": fmt.Sprintf("Maximum number of match lines to return (default: %d, max: %d).", defaultRGLimit, maxRGLimit),
				},
			},
			"required": []string{"pattern"},
		},
	}
}

type rgArgs struct {
	Pattern    string `json:"pattern"`
	Path       string `json:"path"`
	Glob       string `json:"glob"`
	IgnoreCase bool   `json:"ignore_case"`
	Literal    bool   `json:"literal"`
	Limit      int    `json:"limit"`
}

func (t *rgTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args rgArgs
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	if args.Pattern == "" {
		return tool.Result{Output: "pattern is required", IsError: true}
	}

	limit := args.Limit
	if limit <= 0 {
		limit = defaultRGLimit
	}
	if limit > maxRGLimit {
		limit = maxRGLimit
	}

	workdir := WorkdirFromContext(ctx, t.workdir)
	targetPath := "."
	if strings.TrimSpace(args.Path) != "" {
		targetPath = resolvePath(workdir, args.Path)
	}

	cmdArgs := []string{"--no-heading", "--line-number", "--color=never"}
	if args.IgnoreCase {
		cmdArgs = append(cmdArgs, "-i")
	}
	if args.Literal {
		cmdArgs = append(cmdArgs, "-F")
	}
	if strings.TrimSpace(args.Glob) != "" {
		cmdArgs = append(cmdArgs, "-g", args.Glob)
	}
	cmdArgs = append(cmdArgs, "--", args.Pattern, targetPath)

	cmdCtx, cancel := context.WithTimeout(ctx, rgTimeout)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, t.rgPath, cmdArgs...)
	if workdir != "" {
		cmd.Dir = workdir
	}

	stdout := &limitedBuffer{limit: maxRGOutputBytes, onLimit: cancel}
	stderr := &limitedBuffer{limit: maxRGStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	output := stdout.String()
	formatPartial := func() string {
		if strings.TrimSpace(output) == "" {
			return "(no output)"
		}
		return formatRGOutput(output, limit)
	}
	if err != nil && !stdout.exceeds {
		if ctxErr := ctx.Err(); ctxErr != nil {
			note := "[Command cancelled]"
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				note = "[Command timed out]"
			}
			return tool.Result{Output: formatPartial() + "\n" + note, IsError: true}
		}
		if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			return tool.Result{Output: formatPartial() + "\n" + fmt.Sprintf("rg timed out after %s; narrow the search with a path or glob", rgTimeout), IsError: true}
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return tool.Result{Output: "No matches found"}
		}
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		return tool.Result{Output: fmt.Sprintf("rg error: %s", errMsg), IsError: true}
	}

	if strings.TrimSpace(output) == "" {
		if stdout.exceeds {
			return tool.Result{Output: "rg output exceeded the capture limit before producing a complete line" + rgOutputLimitNote}
		}
		return tool.Result{Output: "No matches found"}
	}

	out := formatRGOutput(output, limit)
	if stdout.exceeds {
		out += rgOutputLimitNote
	}
	return tool.Result{Output: out}
}

func formatRGOutput(output string, limit int) string {
	lines := tool.SplitLines(output)
	for i, line := range lines {
		if len(line) > maxRGLineBytes {
			lines[i] = tool.TrimHeadUTF8(line, maxRGLineBytes) + "... [line truncated]"
		}
	}
	output = strings.Join(lines, "\n")

	out, truncated, shown, total := truncateHead(output, limit, defaultMaxBytes)
	if truncated {
		out += fmt.Sprintf("\n[Output truncated; showing first %d of %d lines.]", shown, total)
	}
	return out
}
