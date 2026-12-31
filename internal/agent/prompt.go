package agent

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const (
	maxInstructionFileBytes = 256 * 1024
	systemPromptFileName    = "SYSTEM.md"
	appendPromptFileName    = "APPEND_SYSTEM.md"
)

var instructionCandidates = []string{"AGENTS.md", "CLAUDE.md"}

var toolDescriptions = map[string]string{
	"read":  "Read file contents with optional line offset and limit.",
	"write": "Create a new file or overwrite an existing file.",
	"edit":  "Make targeted string replacements in an existing file.",
	"shell": "Execute shell commands in the working directory.",
	"rg":    "Search file contents fast using ripgrep.",
}

type promptOptions struct {
	Workdir            string
	HomeDir            string
	Model              string
	Shell              string
	Tools              []string
	CustomSystemPrompt string
	AppendSystemPrompt string
}

type instructionFile struct {
	path    string
	content string
}

func buildSystemPrompt(opts promptOptions) string {
	var sections []string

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
	sections = append(sections, wrapSection("environment", strings.Join(envLines, "\n")))

	return strings.Join(sections, "\n\n")
}

func wrapSection(tag, body string) string {
	return fmt.Sprintf("<%s>\n%s\n</%s>", tag, body, tag)
}

func buildToolsSection(tools []string) string {
	if len(tools) == 0 {
		return ""
	}
	lines := make([]string, 0, len(tools))
	for _, name := range tools {
		if desc, ok := toolDescriptions[name]; ok {
			lines = append(lines, fmt.Sprintf("- %s: %s", name, desc))
		} else {
			lines = append(lines, fmt.Sprintf("- %s", name))
		}
	}
	return strings.Join(lines, "\n")
}

func buildGuidelinesSection(tools []string, shell string) string {
	var rules []string
	if slices.Contains(tools, "read") {
		rules = append(rules, "Use read to inspect files instead of shell commands like cat, head, tail, or sed.")
	}
	if slices.Contains(tools, "rg") {
		rules = append(rules, "Use rg to search file contents and locate patterns instead of shell grep or find.")
	} else if slices.Contains(tools, "shell") {
		rules = append(rules, "Use shell to list and search files when dedicated search tools are unavailable.")
	}
	if slices.Contains(tools, "edit") {
		rules = append(rules, "Use edit for targeted modifications to existing files; read a file before editing it.")
	}
	if slices.Contains(tools, "write") {
		rules = append(rules, "Use write for creating new files or complete rewrites.")
	}
	if slices.Contains(tools, "shell") {
		rules = append(rules, "Use shell for running builds, tests, git, and shell commands.")
	}
	if shell = strings.TrimSpace(shell); shell != "" {
		rules = append(rules, fmt.Sprintf("The shell tool runs commands via %s; write commands using that shell's syntax.", shell))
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
