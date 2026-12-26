package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"goru/internal/llm"
)

type writeTool struct {
	workdir string
}

// NewWriteTool creates a tool that creates or overwrites files, creating parent directories as needed.
func NewWriteTool(workdir string) Tool {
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

func (t *writeTool) Execute(_ context.Context, raw json.RawMessage) Result {
	var args writeArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Output: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.Path) == "" {
		return Result{Output: "path is required", IsError: true}
	}

	resolved := ResolvePath(t.workdir, args.Path)
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return Result{Output: fmt.Sprintf("mkdir %s: %v", filepath.Dir(resolved), err), IsError: true}
	}
	if err := os.WriteFile(resolved, []byte(args.Content), 0o644); err != nil {
		return Result{Output: fmt.Sprintf("write %s: %v", resolved, err), IsError: true}
	}
	return Result{Output: fmt.Sprintf("Wrote %d bytes to %s", len(args.Content), resolved)}
}
