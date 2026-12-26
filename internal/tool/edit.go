package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"goru/internal/llm"
)

type editTool struct {
	workdir string
}

func NewEditTool(workdir string) Tool {
	return &editTool{workdir: workdir}
}

func (t *editTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "edit",
		Description: "Replace exact text in an existing file. By default old_text must match exactly once; set replace_all=true to replace all occurrences.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file to edit.",
				},
				"old_text": map[string]any{
					"type":        "string",
					"description": "Exact existing text to replace (must be non-empty).",
				},
				"new_text": map[string]any{
					"type":        "string",
					"description": "Replacement text.",
				},
				"replace_all": map[string]any{
					"type":        "boolean",
					"description": "Replace all occurrences instead of requiring a unique match (default: false).",
				},
			},
			"required": []string{"path", "old_text", "new_text"},
		},
	}
}

type editArgs struct {
	Path       string `json:"path"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all"`
}

func (t *editTool) Execute(_ context.Context, raw json.RawMessage) Result {
	var args editArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Output: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.Path) == "" {
		return Result{Output: "path is required", IsError: true}
	}
	if args.OldText == "" {
		return Result{Output: "old_text must be non-empty", IsError: true}
	}

	resolved := resolvePath(t.workdir, args.Path)
	info, err := os.Stat(resolved)
	if err != nil {
		return Result{Output: fmt.Sprintf("stat %s: %v", resolved, err), IsError: true}
	}
	if !info.Mode().IsRegular() {
		return Result{Output: fmt.Sprintf("%s is not a regular file; edit only rewrites regular files", resolved), IsError: true}
	}
	if info.Size() > maxReadFileBytes {
		return Result{
			Output:  fmt.Sprintf("%s is %d bytes, above the %d MiB limit of edit; use bash with sed or a script to change slices of it", resolved, info.Size(), maxReadFileBytes>>20),
			IsError: true,
		}
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return Result{Output: fmt.Sprintf("read %s: %v", resolved, err), IsError: true}
	}

	content := string(data)
	count := strings.Count(content, args.OldText)
	if count == 0 {
		return Result{Output: fmt.Sprintf("old_text not found in %s", resolved), IsError: true}
	}
	if count > 1 && !args.ReplaceAll {
		return Result{
			Output:  fmt.Sprintf("old_text matched %d times in %s; provide more context or set replace_all=true", count, resolved),
			IsError: true,
		}
	}

	var updated string
	replaced := count
	if args.ReplaceAll {
		updated = strings.ReplaceAll(content, args.OldText, args.NewText)
	} else {
		updated = strings.Replace(content, args.OldText, args.NewText, 1)
		replaced = 1
	}

	target, err := writeFileAtomic(resolved, []byte(updated), info.Mode().Perm())
	if err != nil {
		return Result{Output: fmt.Sprintf("write %s: %v", resolved, err), IsError: true}
	}
	return Result{Output: fmt.Sprintf("Edited %s (%d replacement(s))", target, replaced)}
}
