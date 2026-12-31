package agent

import (
	"fmt"
	"html"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"goru/internal/llm"
)

const (
	maxInstructionFileBytes = 256 * 1024
	systemPromptFileName    = "SYSTEM.md"
	appendPromptFileName    = "APPEND_SYSTEM.md"
)

var instructionCandidates = []string{"AGENTS.md", "CLAUDE.md"}

type promptOptions struct {
	Workdir            string
	HomeDir            string
	Model              string
	Shell              string
	Depth              int
	MaxDepth           int
	Tools              []llm.ToolSpec
	CustomSystemPrompt string
	AppendSystemPrompt string
	Subagent           *SubagentRole
}

const subagentFraming = `You are a focused subagent working for a parent agent.
Your final response is the only result returned to the parent agent.
Work autonomously in the shared workspace.`

type instructionFile struct {
	path    string
	content string
}

func buildSystemPrompt(opts promptOptions) string {
	var sections []string

	if opts.Subagent != nil {
		framing := subagentFraming + "\n" + subagentDelegationPolicy(opts.Depth, opts.MaxDepth) + "\nFinish with a concise report."
		sections = append(sections, fmt.Sprintf("<subagent name=\"%s\">\n%s\n</subagent>", html.EscapeString(strings.TrimSpace(opts.Subagent.Name)), framing))
		if instructions := strings.TrimSpace(opts.Subagent.Instructions); instructions != "" {
			sections = append(sections, wrapSection("instructions", instructions))
		}
		if toolsSection := buildToolsSection(opts.Tools); toolsSection != "" {
			sections = append(sections, wrapSection("tools", toolsSection))
		}
		if guidelines := buildGuidelinesSection(opts.Tools, opts.Shell); guidelines != "" {
			sections = append(sections, wrapSection("guidelines", guidelines))
		}
	} else {
		baseOverride := strings.TrimSpace(opts.CustomSystemPrompt)
		if baseOverride == "" && opts.HomeDir != "" {
			if content, ok := readBoundedFile(filepath.Join(opts.HomeDir, systemPromptFileName)); ok {
				baseOverride = content
			}
		}

		if baseOverride != "" {
			sections = append(sections, baseOverride)
		} else {
			sections = append(sections, "You are goru, a concise local AI coding agent. Help users inspect files, run commands, and modify code.")
			if toolsSection := buildToolsSection(opts.Tools); toolsSection != "" {
				sections = append(sections, wrapSection("tools", toolsSection))
			}
			if guidelines := buildGuidelinesSection(opts.Tools, opts.Shell); guidelines != "" {
				sections = append(sections, wrapSection("guidelines", guidelines))
			}
		}
	}

	var addendumParts []string
	if opts.HomeDir != "" {
		if content, ok := readBoundedFile(filepath.Join(opts.HomeDir, appendPromptFileName)); ok {
			addendumParts = append(addendumParts, content)
		}
	}
	if extra := strings.TrimSpace(opts.AppendSystemPrompt); extra != "" {
		addendumParts = append(addendumParts, extra)
	}
	if len(addendumParts) > 0 {
		sections = append(sections, wrapSection("addendum", strings.Join(addendumParts, "\n\n")))
	}

	isGitRepo := false
	if opts.Workdir != "" {
		_, isGitRepo = findGitRoot(opts.Workdir)
	}

	if files := discoverInstructionFiles(opts.HomeDir, opts.Workdir); len(files) > 0 {
		var b strings.Builder
		b.WriteString("Project-specific instructions and guidelines:")
		for _, f := range files {
			fmt.Fprintf(&b, "\n\n<instructions path=\"%s\">\n%s\n</instructions>", f.path, f.content)
		}
		sections = append(sections, wrapSection("project_context", b.String()))
	}

	var envLines []string
	if opts.Workdir != "" {
		envLines = append(envLines, fmt.Sprintf("Working directory: %s", opts.Workdir))
	}
	envLines = append(envLines, fmt.Sprintf("Platform: %s/%s", runtime.GOOS, runtime.GOARCH))
	if isGitRepo {
		envLines = append(envLines, "Git repository: yes")
	} else {
		envLines = append(envLines, "Git repository: no")
	}
	if model := strings.TrimSpace(opts.Model); model != "" {
		envLines = append(envLines, fmt.Sprintf("Model: %s", model))
	}
	if shell := strings.TrimSpace(opts.Shell); shell != "" {
		envLines = append(envLines, fmt.Sprintf("Shell: %s", shell))
	}
	if opts.MaxDepth > 0 {
		envLines = append(envLines, fmt.Sprintf("Subagent depth: %d/%d", opts.Depth, opts.MaxDepth))
	}
	sections = append(sections, wrapSection("environment", strings.Join(envLines, "\n")))

	return strings.Join(sections, "\n\n")
}

func subagentDelegationPolicy(depth, maxDepth int) string {
	if maxDepth <= 0 {
		return "You cannot create or manage subagents."
	}
	if depth < maxDepth {
		return fmt.Sprintf("You may create and manage child subagents with task_create (current depth %d, maximum depth %d).", depth, maxDepth)
	}
	return fmt.Sprintf("You cannot create or manage subagents because this session reached the maximum depth (%d/%d).", depth, maxDepth)
}

func wrapSection(tag, body string) string {
	return fmt.Sprintf("<%s>\n%s\n</%s>", tag, body, tag)
}

func buildToolsSection(tools []llm.ToolSpec) string {
	if len(tools) == 0 {
		return ""
	}
	lines := make([]string, 0, len(tools))
	for _, tool := range tools {
		lines = append(lines, fmt.Sprintf("- %s: %s", tool.Name, tool.Description))
	}
	return strings.Join(lines, "\n")
}

func buildGuidelinesSection(tools []llm.ToolSpec, shell string) string {
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		names[tool.Name] = true
	}
	var rules []string
	if names["read"] {
		rules = append(rules, "Use read to inspect files instead of shell commands like cat, head, tail, or sed.")
	}
	if names["rg"] {
		rules = append(rules, "Use rg to search file contents and locate patterns instead of shell grep or find.")
	} else if names["shell"] {
		rules = append(rules, "Use shell to list and search files when dedicated search tools are unavailable.")
	}
	if names["edit"] {
		rules = append(rules, "Use edit for targeted modifications to existing files; read a file before editing it.")
	}
	if names["write"] {
		rules = append(rules, "Use write for creating new files or complete rewrites.")
	}
	if names["shell"] {
		rules = append(rules, "Use shell for running builds, tests, git, and shell commands.")
	}
	if shell = strings.TrimSpace(shell); shell != "" {
		rules = append(rules, fmt.Sprintf("The shell tool runs commands via %s; write commands using that shell's syntax.", shell))
	}
	if names["task_create"] {
		rules = append(rules, "Use task_create to delegate substantial independent work to a subagent; it starts in the background and returns a task_id immediately.")
	}
	if names["task_wait"] {
		rules = append(rules, "Use task_wait to wait for one or more subagents to finish instead of polling task_inspect.")
	}
	if names["task_send"] {
		rules = append(rules, "Use task_send to deliver follow-up instructions to a subagent by task_id.")
	}
	if names["task_stop"] {
		rules = append(rules, "Use task_stop to cancel a subagent that is no longer needed.")
	}
	if names["task_list"] {
		rules = append(rules, "Use task_list to see subagents and their status.")
	}
	if names["task_inspect"] {
		rules = append(rules, "Use task_inspect to check a subagent's queue position, execution trace, or paginate its full final output.")
	}
	rules = append(rules,
		"Be concise and accurate in your responses.",
		"Show file paths clearly when working with files.",
	)

	lines := make([]string, len(rules))
	for i, r := range rules {
		lines[i] = "- " + r
	}
	return strings.Join(lines, "\n")
}

func discoverInstructionFiles(homeDir, workdir string) []instructionFile {
	var out []instructionFile
	seen := make(map[string]struct{})

	addFile := func(path string) {
		canonical := canonicalPath(path)
		if _, exists := seen[canonical]; exists {
			return
		}
		content, ok := readBoundedFile(path)
		if !ok {
			return
		}
		seen[canonical] = struct{}{}
		out = append(out, instructionFile{
			path:    canonical,
			content: content,
		})
	}

	if homeDir != "" {
		addFile(filepath.Join(homeDir, "AGENTS.md"))
	}

	if workdir == "" {
		return out
	}
	absWorkdir, err := filepath.Abs(workdir)
	if err != nil {
		return out
	}
	absWorkdir = canonicalPath(absWorkdir)

	stopDir := absWorkdir
	if gitRoot, ok := findGitRoot(absWorkdir); ok {
		stopDir = gitRoot
	} else if userHome, err := os.UserHomeDir(); err == nil {
		userHome = canonicalPath(userHome)
		if isWithinDir(absWorkdir, userHome) {
			stopDir = userHome
		}
	}

	var dirs []string
	cur := absWorkdir
	for {
		dirs = append(dirs, cur)
		if cur == stopDir {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	for i := len(dirs) - 1; i >= 0; i-- {
		for _, candidate := range instructionCandidates {
			p := filepath.Join(dirs[i], candidate)
			info, err := os.Stat(p)
			if err != nil || info.IsDir() {
				continue
			}
			addFile(p)
			break
		}
	}

	return out
}

func findGitRoot(startDir string) (string, bool) {
	abs, err := filepath.Abs(startDir)
	if err != nil {
		return "", false
	}
	cur := canonicalPath(abs)
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

func isWithinDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func canonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(path)
}

func readBoundedFile(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	if info.Size() > maxInstructionFileBytes {
		log.Printf("warning: skipping oversized instruction file %s (%d bytes > %d)", path, info.Size(), maxInstructionFileBytes)
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	if info.Size() > maxInstructionFileBytes {
		log.Printf("warning: skipping oversized instruction file %s (%d bytes > %d)", path, info.Size(), maxInstructionFileBytes)
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxInstructionFileBytes+1))
	if err != nil {
		return "", false
	}
	if len(data) > maxInstructionFileBytes {
		log.Printf("warning: skipping oversized instruction file %s (> %d bytes)", path, maxInstructionFileBytes)
		return "", false
	}
	content := strings.TrimSpace(string(data))
	if content == "" {
		return "", false
	}
	return content, true
}
