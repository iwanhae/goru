//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTier4_Scenario_FullCodingAgentWorkflowWithRestart(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	step := 0
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		step++
		switch step {
		case 1:
			return mockToolResp("sc_rg", "rg", `{"pattern":"TODO_CALC","glob":"*.txt"}`, &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		case 2:
			return mockToolResp("sc_read", "read", `{"path":"app.txt"}`, &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		case 3:
			return mockTextResp("Discovered TODO_CALC in app.txt", &UsageDTO{PromptTokens: 55, CompletionTokens: 12, TotalTokens: 67})
		case 4:
			return mockToolResp("sc_write", "write", `{"path":"lib/helper.txt","content":"helper=v1\n"}`, &UsageDTO{PromptTokens: 70, CompletionTokens: 12, TotalTokens: 82})
		case 5:
			return mockToolResp("sc_edit", "edit", `{"path":"app.txt","old_text":"TODO_CALC","new_text":"CALC_DONE"}`, &UsageDTO{PromptTokens: 85, CompletionTokens: 12, TotalTokens: 97})
		case 6:
			return mockTextResp("Created helper and updated app.txt", &UsageDTO{PromptTokens: 100, CompletionTokens: 12, TotalTokens: 112})
		case 7:
			return mockToolResp("sc_shell", "shell", `{"command":"echo VERIFY_START; cat app.txt; sleep 0.2; cat lib/helper.txt; echo VERIFY_OK","timeout":10}`, &UsageDTO{PromptTokens: 115, CompletionTokens: 12, TotalTokens: 127})
		case 8:
			return mockTextResp("Verification passed", &UsageDTO{PromptTokens: 135, CompletionTokens: 10, TotalTokens: 145})
		default:
			return mockTextResp("Post-restart continuation complete", &UsageDTO{PromptTokens: 150, CompletionTokens: 10, TotalTokens: 160})
		}
	})

	workdir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workdir, ".git"), 0o750); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, "AGENTS.md"), []byte("WORKFLOW_PROJECT_RULE_42\n"), 0o600); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, "app.txt"), []byte("status=TODO_CALC\n"), 0o600); err != nil {
		t.Fatalf("write app.txt: %v", err)
	}

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	ts.requirePOSIXSessionShell(t, sess.ID)

	ChatStreamMustSucceed(t, ts, sess.ID, "Find TODO_CALC and inspect app.txt")
	ChatStreamMustSucceed(t, ts, sess.ID, "Add lib/helper.txt and update app.txt")
	ev3 := ChatStreamMustSucceed(t, ts, sess.ID, "Run verification script")

	if len(findEventsByType(ev3, "tool_output_delta")) == 0 {
		t.Fatalf("expected live tool_output_delta during verification shell command")
	}

	appBytes, err := os.ReadFile(filepath.Join(workdir, "app.txt"))
	if err != nil || string(appBytes) != "status=CALC_DONE\n" {
		t.Fatalf("unexpected app.txt on disk: err=%v content=%q", err, string(appBytes))
	}
	helperBytes, err := os.ReadFile(filepath.Join(workdir, "lib", "helper.txt"))
	if err != nil || string(helperBytes) != "helper=v1\n" {
		t.Fatalf("unexpected lib/helper.txt on disk: err=%v content=%q", err, string(helperBytes))
	}

	detailBefore, _ := ts.GetSession(t, sess.ID)
	if detailBefore.Title != "Find TODO_CALC and inspect app.txt" {
		t.Fatalf("unexpected auto-derived title: %q", detailBefore.Title)
	}
	if !strings.Contains(mock.Requests()[0].SystemPrompt(), "WORKFLOW_PROJECT_RULE_42") {
		t.Fatalf("AGENTS.md rule missing from system prompt")
	}

	ts2 := ts.Restart(t)
	detailAfter, _ := ts2.GetSession(t, sess.ID)
	if detailAfter.Title != detailBefore.Title {
		t.Fatalf("title mismatch after restart: before=%q after=%q", detailBefore.Title, detailAfter.Title)
	}
	if len(detailAfter.Records) != len(detailBefore.Records) {
		t.Fatalf("record count mismatch after restart: before=%d after=%d", len(detailBefore.Records), len(detailAfter.Records))
	}
	for i := range detailBefore.Records {
		if string(detailAfter.Records[i]) != string(detailBefore.Records[i]) {
			t.Fatalf("record %d mismatch after restart: before=%s after=%s", i, string(detailBefore.Records[i]), string(detailAfter.Records[i]))
		}
	}

	ev4 := ChatStreamMustSucceed(t, ts2, sess.ID, "Summarize what changed")
	if got := collectEventText(ev4, "assistant_delta"); got != "Post-restart continuation complete" {
		t.Fatalf("unexpected follow-up response: %q", got)
	}
}
