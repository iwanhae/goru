package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

type testStubTool struct {
	name        string
	description string
	execute     func(ctx context.Context, args json.RawMessage) tool.Result
}

func (t *testStubTool) Spec() llm.ToolSpec {
	description := t.description
	if description == "" {
		description = "test stub tool " + t.name
	}
	return llm.ToolSpec{
		Name:        t.name,
		Description: description,
		Parameters:  map[string]any{"type": "object"},
	}
}

func (t *testStubTool) Execute(ctx context.Context, args json.RawMessage) tool.Result {
	if t.execute != nil {
		return t.execute(ctx, args)
	}
	return tool.Result{Output: t.name}
}

func subagentBaseToolNames() []string {
	return store.EffectiveSubagents(store.DefaultConfig())[0].Tools
}

func newSubagentHarness(t *testing.T, cfg store.Config, providers map[string]*scriptedProvider, extra ...tool.Tool) *harness {
	t.Helper()
	if providers == nil {
		providers = map[string]*scriptedProvider{"p": {}}
	}
	deps := buildDependencies(t, "", "", providers)
	deps.writeConfig(t, cfg)
	present := slices.Clone(deps.registry.Names())
	for _, name := range subagentBaseToolNames() {
		if slices.Contains(present, name) {
			continue
		}
		deps.registry.Register(&testStubTool{name: name})
	}
	for _, extraTool := range extra {
		deps.registry.Register(extraTool)
	}
	h := startHarness(t, deps, providers)
	t.Cleanup(func() {
		h.rt.Close()
	})
	return h
}

func newSeededSubagentHarness(t *testing.T, cfg store.Config, providers map[string]*scriptedProvider, seed func(*store.Store, string), extra ...tool.Tool) *harness {
	t.Helper()
	if providers == nil {
		providers = map[string]*scriptedProvider{"p": {}}
	}
	deps := buildDependencies(t, "", "", providers)
	deps.writeConfig(t, cfg)
	present := slices.Clone(deps.registry.Names())
	for _, name := range subagentBaseToolNames() {
		if slices.Contains(present, name) {
			continue
		}
		deps.registry.Register(&testStubTool{name: name})
	}
	for _, extraTool := range extra {
		deps.registry.Register(extraTool)
	}
	seed(deps.store, deps.workdir)
	h := startHarness(t, deps, providers)
	t.Cleanup(func() {
		h.rt.Close()
	})
	return h
}

func restartSubagentHarness(t *testing.T, h *harness) *harness {
	t.Helper()
	deps := buildDependencies(t, h.st.HomeDir(), h.workdir, h.providers)
	deps.loadExistingConfig(t)
	present := slices.Clone(deps.registry.Names())
	for _, name := range subagentBaseToolNames() {
		if slices.Contains(present, name) {
			continue
		}
		deps.registry.Register(&testStubTool{name: name})
	}
	restarted := startHarness(t, deps, h.providers)
	t.Cleanup(func() {
		restarted.rt.Close()
	})
	return restarted
}

func scheduleSubagent(t *testing.T, h *harness, callerID, description, prompt string) string {
	t.Helper()
	result, err := h.rt.ScheduleSubagent(context.Background(), callerID, tool.ScheduleSubagentRequest{
		Description: description,
		Prompt:      prompt,
	})
	if err != nil {
		t.Fatalf("schedule subagent: %v", err)
	}
	return result.ID
}

func lastUserContent(req llm.ChatRequest) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == llm.RoleUser {
			return req.Messages[i].Content
		}
	}
	return ""
}

func waitForCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(awaitTimeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func requestToolNames(req llm.ChatRequest) []string {
	names := make([]string, len(req.Tools))
	for i, spec := range req.Tools {
		names[i] = spec.Name
	}
	return names
}

func writeReloadedConfig(t *testing.T, h *harness, cfg store.Config, bump time.Duration) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(h.st.ConfigPath(), raw, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	future := time.Now().Add(bump)
	if err := os.Chtimes(h.st.ConfigPath(), future, future); err != nil {
		t.Fatalf("bump config mtime: %v", err)
	}
}

func sessionNotificationEntries(t *testing.T, h *harness, sessionID string) []Message {
	t.Helper()
	detail, err := h.rt.GetSession(sessionID)
	if err != nil {
		t.Fatalf("get session %s: %v", sessionID, err)
	}
	var out []Message
	for _, entry := range detail.Messages {
		if entry.SubagentResult != nil {
			out = append(out, entry)
		}
	}
	return out
}

func awaitChildStatus(t *testing.T, h *harness, parentID, childID string, want tool.SubagentStatus) tool.SubagentInspection {
	t.Helper()
	var inspection tool.SubagentInspection
	waitForCondition(t, fmt.Sprintf("child %s to become %s", childID, want), func() bool {
		var err error
		inspection, err = h.rt.InspectSubagent(context.Background(), parentID, childID, tool.InspectSubagentOptions{})
		return err == nil && inspection.Status == want
	})
	return inspection
}

func unknownTypeError(t *testing.T, err error) tool.UnknownSubagentTypeError {
	t.Helper()
	var unknown tool.UnknownSubagentTypeError
	if !errors.As(err, &unknown) {
		t.Fatalf("expected UnknownSubagentTypeError, got %v", err)
	}
	return unknown
}
