package fs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"goru/core/llm"
	"goru/core/tool"
)

type writeTool struct {
	workdir string
}

func NewWriteTool(workdir string) tool.Tool {
	return &writeTool{workdir: workdir}
}

func (t *writeTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "write",
		Description: "Create a new file or overwrite an existing file. Parent directories are created automatically.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to write (relative to workdir or absolute; ~ is supported).",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Full text content to write to the file.",
				},
			},
			"required": []string{"path", "content"},
		},
	}
}

type writeArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (t *writeTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args writeArgs
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	if strings.TrimSpace(args.Path) == "" {
		return tool.Result{Output: "path is required", IsError: true}
	}

	resolved := resolvePath(WorkdirFromContext(ctx, t.workdir), args.Path)
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return tool.Result{Output: fmt.Sprintf("mkdir %s: %v", filepath.Dir(resolved), err), IsError: true}
	}
	target, err := writeFileAtomic(resolved, []byte(args.Content))
	if err != nil {
		return tool.Result{Output: fmt.Sprintf("write %s: %v", resolved, err), IsError: true}
	}
	return tool.Result{Output: fmt.Sprintf("Wrote %d bytes to %s", len(args.Content), target)}
}
