package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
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

func TestBuildSystemPromptDefaultWithAndWithoutRG(t *testing.T) {
	withoutRG := buildSystemPrompt(promptOptions{
		Workdir: "/tmp/proj",
		Model:   "test-model",
		Tools:   []string{"read", "write", "edit", "bash"},
	})
	if !strings.Contains(withoutRG, "<tools>") || !strings.Contains(withoutRG, "<guidelines>") {
		t.Fatalf("expected <tools> and <guidelines> sections, got:\n%s", withoutRG)
	}
	if !strings.Contains(withoutRG, "Use bash to list and search files") {
		t.Fatalf("expected bash search fallback guideline without rg, got:\n%s", withoutRG)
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
		Tools:   []string{"read", "write", "edit", "bash", "rg"},
	})
	if !strings.Contains(withRG, "Use rg to search file contents") {
		t.Fatalf("expected rg guideline when rg is registered, got:\n%s", withRG)
	}
}

func TestBuildSystemPromptOverridesAndAddendum(t *testing.T) {
	home := t.TempDir()
	writeTestFile(t, filepath.Join(home, systemPromptFileName), "from SYSTEM.md")
	writeTestFile(t, filepath.Join(home, appendPromptFileName), "from APPEND_SYSTEM.md")

	p1 := buildSystemPrompt(promptOptions{
		HomeDir:            home,
		Tools:              []string{"read", "bash"},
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
		Tools:              []string{"read"},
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
		Tools:   []string{"read"},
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
		t.Fatalf("symlink: %v", err)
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

func TestReadBoundedFileRejectsNonRegularFilesWithoutReading(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "instruction.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	paths := []string{fifo}
	if _, err := os.Stat("/dev/zero"); err == nil {
		link := filepath.Join(dir, "instruction.zero")
		if err := os.Symlink("/dev/zero", link); err == nil {
			paths = append(paths, link)
		}
	}
	for _, path := range paths {
		done := make(chan struct{})
		var content string
		var ok bool
		go func() {
			content, ok = readBoundedFile(path)
			close(done)
		}()
		select {
		case <-done:
			if ok || content != "" {
				t.Fatalf("expected %s to be rejected as a non-regular file, got ok=%v content=%q", path, ok, content)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("readBoundedFile blocked reading non-regular file %s", path)
		}
	}
}
