package fs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"goru/core/llm"
	"goru/core/tool"
)

const (
	maxReadFileBytes = 32 << 20
	binarySniffBytes = 8192
)

type readTool struct {
	workdir string
}

func NewReadTool(workdir string) tool.Tool {
	return &readTool{workdir: workdir}
}

func (t *readTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "read",
		Description: "Read a text file (with 1-based line numbers) or list a directory's contents. Directories show subdirectories with a trailing '/'.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": fmt.Sprintf("Path to the file or directory (relative to workdir or absolute; ~ is supported). Files larger than %d MiB are rejected; use shell for those.", maxReadFileBytes>>20),
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "1-based starting line or entry number (default: 1).",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": fmt.Sprintf("Maximum number of lines or entries to return (default: %d, max: %d).", defaultMaxLines, defaultMaxLines),
				},
			},
			"required": []string{"path"},
		},
	}
}

type readArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (t *readTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args readArgs
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	if strings.TrimSpace(args.Path) == "" {
		return tool.Result{Output: "path is required", IsError: true}
	}

	offset := args.Offset
	if offset < 1 {
		offset = 1
	}
	limit := args.Limit
	if limit <= 0 || limit > defaultMaxLines {
		limit = defaultMaxLines
	}

	resolved := resolvePath(WorkdirFromContext(ctx, t.workdir), args.Path)
	info, err := os.Stat(resolved)
	if err != nil {
		return tool.Result{Output: fmt.Sprintf("stat %s: %v", resolved, err), IsError: true}
	}

	if info.IsDir() {
		return readDirectory(resolved, offset, limit)
	}
	if !info.Mode().IsRegular() {
		return tool.Result{
			Output:  fmt.Sprintf("%s is not a regular file; read only loads regular files, use shell for devices, pipes, or sockets", resolved),
			IsError: true,
		}
	}
	if info.Size() > maxReadFileBytes {
		return tool.Result{
			Output:  fmt.Sprintf("%s is %d bytes, above the %d MiB limit of read; use shell with head, tail, or sed to inspect slices of it", resolved, info.Size(), maxReadFileBytes>>20),
			IsError: true,
		}
	}
	return readFile(resolved, offset, limit)
}

func readDirectory(path string, offset, limit int) tool.Result {
	entries, err := os.ReadDir(path)
	if err != nil {
		return tool.Result{Output: fmt.Sprintf("read dir %s: %v", path, err), IsError: true}
	}
	if len(entries) == 0 {
		return tool.Result{Output: "(empty directory)"}
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	slices.Sort(names)

	total := len(names)
	startIdx := offset - 1
	if startIdx >= total {
		return tool.Result{Output: fmt.Sprintf("offset %d exceeds total entries (%d)", offset, total), IsError: true}
	}
	endIdx := startIdx + limit
	if endIdx > total {
		endIdx = total
	}

	sliced := strings.Join(names[startIdx:endIdx], "\n")
	out, truncated, shown, _ := truncateHead(sliced, defaultMaxLines, defaultMaxBytes)
	lastShown := startIdx + shown
	if truncated || endIdx < total {
		out += fmt.Sprintf("\n[Showing entries %d-%d of %d. Use offset=%d to continue.]", offset, lastShown, total, lastShown+1)
	}
	return tool.Result{Output: out}
}

func readFile(path string, offset, limit int) tool.Result {
	data, err := os.ReadFile(path)
	if err != nil {
		return tool.Result{Output: fmt.Sprintf("read file %s: %v", path, err), IsError: true}
	}

	if bytes.IndexByte(data[:min(len(data), binarySniffBytes)], 0) >= 0 {
		return tool.Result{Output: fmt.Sprintf("cannot display binary file: %s (%d bytes)", path, len(data)), IsError: true}
	}

	if len(data) == 0 {
		return tool.Result{Output: "(empty file)"}
	}

	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := tool.SplitLines(content)
	total := len(lines)

	startIdx := offset - 1
	if startIdx >= total {
		return tool.Result{Output: fmt.Sprintf("offset %d exceeds total lines (%d)", offset, total), IsError: true}
	}
	endIdx := startIdx + limit
	if endIdx > total {
		endIdx = total
	}

	var b strings.Builder
	for i := startIdx; i < endIdx; i++ {
		if i > startIdx {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d: %s", i+1, lines[i])
	}

	out, truncated, shown, _ := truncateHead(b.String(), defaultMaxLines, defaultMaxBytes)
	lastShown := startIdx + shown
	if truncated || endIdx < total {
		out += fmt.Sprintf("\n[Showing lines %d-%d of %d. Use offset=%d to continue.]", offset, lastShown, total, lastShown+1)
	}
	return tool.Result{Output: out}
}
