package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"goru/internal/llm"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func testToolSpecs(names ...string) []llm.ToolSpec {
	specs := make([]llm.ToolSpec, 0, len(names))
	for _, name := range names {
		specs = append(specs, llm.ToolSpec{Name: name, Description: "description for " + name})
	}
	return specs
}

func TestBuildSystemPromptDefaultWithAndWithoutRG(t *testing.T) {
	withoutRG := buildSystemPrompt(promptOptions{
		Workdir: "/tmp/proj",
		Model:   "test-model",
		Tools:   testToolSpecs("read", "write", "edit", "shell"),
	})
	if !strings.Contains(withoutRG, "<tools>") || !strings.Contains(withoutRG, "<guidelines>") {
		t.Fatalf("expected <tools> and <guidelines> sections, got:\n%s", withoutRG)
	}
	if !strings.Contains(withoutRG, "- read: description for read") {
		t.Fatalf("expected tool descriptions from specs, got:\n%s", withoutRG)
	}
	if !strings.Contains(withoutRG, "Use shell to list and search files") {
		t.Fatalf("expected shell search fallback guideline without rg, got:\n%s", withoutRG)
	}
	if !strings.Contains(withoutRG, "Use shell for running builds, tests, git, and shell commands.") {
		t.Fatalf("expected shell command guideline, got:\n%s", withoutRG)
	}
	if strings.Contains(withoutRG, "bash") {
		t.Fatalf("expected no bash tool references, got:\n%s", withoutRG)
	}
	if strings.Contains(withoutRG, "Shell:") || strings.Contains(withoutRG, "shell's syntax") {
		t.Fatalf("expected no shell environment or syntax guideline without a configured runner, got:\n%s", withoutRG)
	}
	if !strings.Contains(withoutRG, "Model: test-model") {
		t.Fatalf("expected model in environment, got:\n%s", withoutRG)
	}
	if !strings.Contains(withoutRG, "Platform: "+runtime.GOOS+"/"+runtime.GOARCH) {
		t.Fatalf("expected platform in environment, got:\n%s", withoutRG)
	}
	today := time.Now().Format("2006-01-02")
	if strings.Contains(withoutRG, today) || strings.Contains(strings.ToLower(withoutRG), "today's date") {
		t.Fatalf("system prompt must not include current date for KV cache stability, got:\n%s", withoutRG)
	}

	withRG := buildSystemPrompt(promptOptions{
		Workdir: "/tmp/proj",
		Tools:   testToolSpecs("read", "write", "edit", "shell", "rg"),
	})
	if !strings.Contains(withRG, "Use rg to search file contents") {
		t.Fatalf("expected rg guideline when rg is registered, got:\n%s", withRG)
	}

	withShell := buildSystemPrompt(promptOptions{
		Workdir: "/tmp/proj",
		Model:   "test-model",
		Shell:   "powershell (pwsh -NoProfile -NonInteractive -Command)",
		Tools:   testToolSpecs("read", "write", "edit", "shell"),
	})
	if !strings.Contains(withShell, "Shell: powershell (pwsh -NoProfile -NonInteractive -Command)") {
		t.Fatalf("expected Shell environment line, got:\n%s", withShell)
	}
	if !strings.Contains(withShell, "The shell tool runs commands via powershell (pwsh -NoProfile -NonInteractive -Command); write commands using that shell's syntax.") {
		t.Fatalf("expected shell syntax guideline, got:\n%s", withShell)
	}
}

func TestBuildSystemPromptOverridesAndAddendum(t *testing.T) {
	home := t.TempDir()
	writeTestFile(t, filepath.Join(home, systemPromptFileName), "from SYSTEM.md")
	writeTestFile(t, filepath.Join(home, appendPromptFileName), "from APPEND_SYSTEM.md")

	p1 := buildSystemPrompt(promptOptions{
		HomeDir:            home,
		Tools:              testToolSpecs("read", "shell"),
		AppendSystemPrompt: "from config append",
	})
	if !strings.HasPrefix(p1, "from SYSTEM.md") {
		t.Fatalf("expected SYSTEM.md base prompt, got:\n%s", p1)
	}
	if strings.Contains(p1, "<tools>") || strings.Contains(p1, "<guidelines>") {
		t.Fatalf("expected default tools/guidelines omitted on override, got:\n%s", p1)
	}
	if !strings.Contains(p1, "from APPEND_SYSTEM.md") || !strings.Contains(p1, "from config append") {
		t.Fatalf("expected both addendum parts, got:\n%s", p1)
	}

	p2 := buildSystemPrompt(promptOptions{
		HomeDir:            home,
		CustomSystemPrompt: "from config system_prompt",
		Tools:              testToolSpecs("read"),
	})
	if !strings.HasPrefix(p2, "from config system_prompt") {
		t.Fatalf("expected config system_prompt to override SYSTEM.md, got:\n%s", p2)
	}
	if strings.Contains(p2, "from SYSTEM.md") {
		t.Fatalf("did not expect SYSTEM.md content when config system_prompt is set, got:\n%s", p2)
	}
}

func TestBuildSystemPromptDiscoveryGitBoundaryAndPrecedence(t *testing.T) {
	root := t.TempDir()
	goruHome := filepath.Join(root, "goru-home")
	aboveGit := filepath.Join(root, "workspace")
	repoRoot := filepath.Join(aboveGit, "repo")
	subDir := filepath.Join(repoRoot, "pkg", "sub")

	if err := os.MkdirAll(filepath.Join(repoRoot, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	writeTestFile(t, filepath.Join(goruHome, "AGENTS.md"), "GLOBAL_RULE")
	writeTestFile(t, filepath.Join(aboveGit, "AGENTS.md"), "OUTSIDE_GIT_RULE")
	writeTestFile(t, filepath.Join(repoRoot, "AGENTS.md"), "REPO_AGENTS_RULE")
	writeTestFile(t, filepath.Join(repoRoot, "CLAUDE.md"), "REPO_CLAUDE_SHOULD_LOSE")
	writeTestFile(t, filepath.Join(repoRoot, "pkg", "CLAUDE.md"), "PKG_CLAUDE_RULE")
	writeTestFile(t, filepath.Join(subDir, "AGENTS.md"), "SUB_AGENTS_RULE")

	got := buildSystemPrompt(promptOptions{
		HomeDir: goruHome,
		Workdir: subDir,
		Tools:   testToolSpecs("read"),
	})

	if strings.Contains(got, "OUTSIDE_GIT_RULE") {
		t.Fatalf("expected discovery to stop at git root, got:\n%s", got)
	}
	if strings.Contains(got, "REPO_CLAUDE_SHOULD_LOSE") {
		t.Fatalf("expected AGENTS.md to win over CLAUDE.md in same dir, got:\n%s", got)
	}
	if !strings.Contains(got, "<project_context>") || !strings.Contains(got, "<environment>") || !strings.Contains(got, "Git repository: yes") {
		t.Fatalf("expected project_context and git environment metadata, got:\n%s", got)
	}

	globalIdx := strings.Index(got, "GLOBAL_RULE")
	repoIdx := strings.Index(got, "REPO_AGENTS_RULE")
	pkgIdx := strings.Index(got, "PKG_CLAUDE_RULE")
	subIdx := strings.Index(got, "SUB_AGENTS_RULE")
	if globalIdx == -1 || repoIdx == -1 || pkgIdx == -1 || subIdx == -1 {
		t.Fatalf("missing expected instruction rules in:\n%s", got)
	}
	if globalIdx >= repoIdx || repoIdx >= pkgIdx || pkgIdx >= subIdx {
		t.Fatalf("expected order global < repo < pkg < sub, got indices %d, %d, %d, %d", globalIdx, repoIdx, pkgIdx, subIdx)
	}
}

func TestBuildSystemPromptDiscoveryStopsAtHomeWithoutGit(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	workSub := filepath.Join(fakeHome, "projects", "app")
	writeTestFile(t, filepath.Join(fakeHome, "AGENTS.md"), "HOME_AGENTS_RULE")
	writeTestFile(t, filepath.Join(workSub, "AGENTS.md"), "APP_AGENTS_RULE")

	got := buildSystemPrompt(promptOptions{
		HomeDir: filepath.Join(fakeHome, ".goru"),
		Workdir: workSub,
	})
	if !strings.Contains(got, "Git repository: no") {
		t.Fatalf("expected Git repository: no, got:\n%s", got)
	}
	homeIdx := strings.Index(got, "HOME_AGENTS_RULE")
	appIdx := strings.Index(got, "APP_AGENTS_RULE")
	if homeIdx == -1 || appIdx == -1 || homeIdx >= appIdx {
		t.Fatalf("expected HOME_AGENTS_RULE before APP_AGENTS_RULE, got:\n%s", got)
	}
}

func TestBuildSystemPromptDiscoverySymlinkDedupAndSizeCap(t *testing.T) {
	dir := t.TempDir()
	goruHome := filepath.Join(dir, "goru-home")
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}

	globalAgents := filepath.Join(goruHome, "AGENTS.md")
	writeTestFile(t, globalAgents, "UNIQUE_SHARED_RULE")

	if err := os.Symlink(globalAgents, filepath.Join(repo, "AGENTS.md")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	got := buildSystemPrompt(promptOptions{
		HomeDir: goruHome,
		Workdir: repo,
	})
	if count := strings.Count(got, "UNIQUE_SHARED_RULE"); count != 1 {
		t.Fatalf("expected symlinked instruction file to be deduplicated (count 1), got %d:\n%s", count, got)
	}

	sub := filepath.Join(repo, "big")
	oversized := strings.Repeat("a", maxInstructionFileBytes+10)
	writeTestFile(t, filepath.Join(sub, "AGENTS.md"), oversized)

	gotBig := buildSystemPrompt(promptOptions{
		HomeDir: goruHome,
		Workdir: sub,
	})
	if strings.Contains(gotBig, oversized[:64]) {
		t.Fatalf("expected oversized instruction file to be skipped")
	}
}

func TestBuildSystemPromptSubagentIgnoresRootOverride(t *testing.T) {
	home := t.TempDir()
	writeTestFile(t, filepath.Join(home, systemPromptFileName), "ROOT_SYSTEM_MD_OVERRIDE")
	writeTestFile(t, filepath.Join(home, appendPromptFileName), "SUBAGENT_ADDENDUM")

	got := buildSystemPrompt(promptOptions{
		HomeDir:            home,
		Workdir:            "/tmp/proj",
		Model:              "test-model",
		Tools:              testToolSpecs("read", "shell"),
		CustomSystemPrompt: "ROOT_CONFIG_OVERRIDE",
		AppendSystemPrompt: "CONFIG_ADDENDUM",
		Subagent:           &SubagentRole{Name: "reviewer", Instructions: "Review every change carefully."},
	})

	if !strings.Contains(got, `<subagent name="reviewer">`) || !strings.Contains(got, "</subagent>") {
		t.Fatalf("expected subagent framing tag with name, got:\n%s", got)
	}
	for _, phrase := range []string{
		"focused subagent",
		"only result returned to the parent",
		"autonomously",
		"cannot create or manage subagents",
		"concise report",
	} {
		if !strings.Contains(got, phrase) {
			t.Fatalf("expected subagent framing to contain %q, got:\n%s", phrase, got)
		}
	}
	if !strings.Contains(got, "<instructions>\nReview every change carefully.\n</instructions>") {
		t.Fatalf("expected configured subagent instructions section, got:\n%s", got)
	}
	if !strings.Contains(got, "<tools>") || !strings.Contains(got, "- read: description for read") {
		t.Fatalf("expected filtered tools section, got:\n%s", got)
	}
	if strings.Contains(got, "- task:") || !strings.Contains(got, "<guidelines>") || !strings.Contains(got, "Use read to inspect files") {
		t.Fatalf("expected filtered guidelines section, got:\n%s", got)
	}
	for _, managementRule := range []string{
		"Use task to delegate",
		"Use send to deliver",
		"Use stop to cancel",
		"Use list to see",
		"Use inspect to check",
	} {
		if strings.Contains(got, managementRule) {
			t.Fatalf("subagent without management tools must not include %q, got:\n%s", managementRule, got)
		}
	}
	if strings.Contains(got, "ROOT_SYSTEM_MD_OVERRIDE") || strings.Contains(got, "ROOT_CONFIG_OVERRIDE") {
		t.Fatalf("subagent prompt must ignore root system prompt overrides, got:\n%s", got)
	}
	if !strings.Contains(got, "SUBAGENT_ADDENDUM") || !strings.Contains(got, "CONFIG_ADDENDUM") {
		t.Fatalf("expected common addendum sections, got:\n%s", got)
	}
	if !strings.Contains(got, "<environment>") || !strings.Contains(got, "Model: test-model") {
		t.Fatalf("expected common environment section, got:\n%s", got)
	}
}

func TestBuildSystemPromptIncludesSubagentManagementGuidelines(t *testing.T) {
	got := buildSystemPrompt(promptOptions{
		Workdir: "/tmp/proj",
		Tools:   testToolSpecs("task_create", "task_wait", "task_send", "task_stop", "task_list", "task_inspect"),
	})
	for _, want := range []string{
		"Use task_create to delegate substantial independent work to a subagent; it starts in the background and returns a task_id immediately.",
		"Use task_wait to wait for one or more subagents to finish instead of polling task_inspect.",
		"Use task_send to deliver follow-up instructions to a subagent by task_id.",
		"Use task_stop to cancel a subagent that is no longer needed.",
		"Use task_list to see subagents and their status.",
		"Use task_inspect to check a subagent's queue position, execution trace, or paginate its full final output.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected management guideline %q, got:\n%s", want, got)
		}
	}

	partial := buildSystemPrompt(promptOptions{
		Workdir: "/tmp/proj",
		Tools:   testToolSpecs("task_create"),
	})
	if !strings.Contains(partial, "Use task_create to delegate") {
		t.Fatalf("expected task_create guideline when task_create is registered, got:\n%s", partial)
	}
	for _, absent := range []string{
		"Use task_wait to wait",
		"Use task_send to deliver",
		"Use task_stop to cancel",
		"Use task_list to see",
		"Use task_inspect to check",
	} {
		if strings.Contains(partial, absent) {
			t.Fatalf("guideline %q must be absent when its tool is not registered, got:\n%s", absent, partial)
		}
	}
}

func TestBuildSystemPromptSubagentDepthPolicy(t *testing.T) {
	allowed := buildSystemPrompt(promptOptions{
		Workdir:  "/tmp/proj",
		Depth:    1,
		MaxDepth: 2,
		Tools:    testToolSpecs("read", "task_create", "task_wait"),
		Subagent: &SubagentRole{Name: "general", Instructions: "Do work."},
	})
	for _, want := range []string{
		"You may create and manage child subagents with task_create (current depth 1, maximum depth 2).",
		"Subagent depth: 1/2",
		"Use task_create to delegate",
	} {
		if !strings.Contains(allowed, want) {
			t.Fatalf("allowed subagent prompt missing %q:\n%s", want, allowed)
		}
	}
	if strings.Contains(allowed, "You cannot create or manage subagents") {
		t.Fatalf("allowed subagent prompt must not claim delegation is blocked:\n%s", allowed)
	}

	blocked := buildSystemPrompt(promptOptions{
		Workdir:  "/tmp/proj",
		Depth:    2,
		MaxDepth: 2,
		Tools:    testToolSpecs("read"),
		Subagent: &SubagentRole{Name: "general", Instructions: "Do work."},
	})
	for _, want := range []string{
		"You cannot create or manage subagents because this session reached the maximum depth (2/2).",
		"Subagent depth: 2/2",
	} {
		if !strings.Contains(blocked, want) {
			t.Fatalf("blocked subagent prompt missing %q:\n%s", want, blocked)
		}
	}
	if strings.Contains(blocked, "You may create and manage child subagents") {
		t.Fatalf("blocked subagent prompt must not allow delegation:\n%s", blocked)
	}

	root := buildSystemPrompt(promptOptions{
		Workdir:  "/tmp/proj",
		Depth:    0,
		MaxDepth: 1,
		Tools:    testToolSpecs("read"),
	})
	if !strings.Contains(root, "Subagent depth: 0/1") {
		t.Fatalf("root prompt must include active depth policy:\n%s", root)
	}
}
