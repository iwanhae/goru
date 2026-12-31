package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
)

func multiProviderConfig() (store.Config, map[string]*scriptedProvider) {
	cfg := testConfig()
	cfg.Providers = map[string]store.ProviderConfig{
		"one": {Type: "openai", BaseURL: "http://one/v1", AutoDiscover: true},
		"two": {Type: "openai", BaseURL: "http://two/v1"},
	}
	cfg.Models = map[string]store.ModelConfig{
		"fast": {Provider: "one", Model: "m1", Name: "Fast One"},
		"alt":  {Provider: "two", Model: "m2", ContextWindow: 64000},
	}
	cfg.Agent.DefaultModel = "fast"
	providers := map[string]*scriptedProvider{
		"one": {models: infos("auto-a", "auto-b")},
		"two": {models: infos("auto-c")},
	}
	return cfg, providers
}

func modelIDs(snapshot ConfigSnapshot) []string {
	ids := make([]string, len(snapshot.Models))
	for i, m := range snapshot.Models {
		ids[i] = m.ID
	}
	return ids
}

func findOption(snapshot ConfigSnapshot, id string) *ModelOption {
	for i := range snapshot.Models {
		if snapshot.Models[i].ID == id {
			return &snapshot.Models[i]
		}
	}
	return nil
}

func TestConfigSnapshotListsModelsAndCachesDiscoveryPerTTL(t *testing.T) {
	cfg, providers := multiProviderConfig()
	h := newHarness(t, cfg, providers)
	one, two := providers["one"], providers["two"]

	now := time.Now()
	h.rt.catalog.now = func() time.Time { return now }

	snapshot := h.mustConfig(t, false)
	if snapshot.DefaultModel != "fast" || snapshot.MaxSteps != 5 || len(snapshot.DiscoveryErrors) != 0 {
		t.Fatalf("unexpected snapshot metadata: %+v", snapshot)
	}
	if snapshot.Workdir != h.workdir || snapshot.HomeDir != h.st.HomeDir() {
		t.Fatalf("unexpected snapshot paths: workdir=%q home=%q", snapshot.Workdir, snapshot.HomeDir)
	}
	if got := len(snapshot.Tools); got == 0 || snapshot.Tools[0] != "read" {
		t.Fatalf("expected registry tools in snapshot, got %v", snapshot.Tools)
	}
	if got := strings.Join(snapshot.Shells, ","); got != "bash,sh" || snapshot.DefaultShell != "bash" {
		t.Fatalf("expected shell catalog and default shell in snapshot, got shells=%v default=%q", snapshot.Shells, snapshot.DefaultShell)
	}
	if got, want := modelIDs(snapshot), "alt,fast,one/auto-a,one/auto-b"; strings.Join(got, ",") != want {
		t.Fatalf("unexpected model order: %s", strings.Join(got, ","))
	}
	if fast := findOption(snapshot, "fast"); fast == nil || fast.Name != "Fast One" || fast.Provider != "one" || fast.Model != "m1" || !fast.ContextWindowDefault || fast.ContextWindow != store.DefaultContextWindow || fast.Discovered {
		t.Fatalf("unexpected explicit model option: %+v", fast)
	}
	if alt := findOption(snapshot, "alt"); alt == nil || alt.ContextWindow != 64000 || alt.ContextWindowDefault || alt.Name != "alt" {
		t.Fatalf("unexpected explicit context window option: %+v", alt)
	}
	if discovered := findOption(snapshot, "one/auto-a"); discovered == nil || !discovered.Discovered || discovered.Provider != "one" || discovered.Model != "auto-a" || discovered.Name != "auto-a (one)" || !discovered.ContextWindowDefault {
		t.Fatalf("unexpected discovered option: %+v", discovered)
	}
	if one.listCalls != 1 || two.listCalls != 0 {
		t.Fatalf("expected single discovery call for one and none for two, got one=%d two=%d", one.listCalls, two.listCalls)
	}

	h.mustConfig(t, false)
	if one.listCalls != 1 {
		t.Fatalf("expected discovery result cached within TTL, got %d calls", one.listCalls)
	}

	now = now.Add(modelDiscoverTTL)
	h.mustConfig(t, false)
	if one.listCalls != 2 {
		t.Fatalf("expected cache expiry to trigger rediscovery, got %d calls", one.listCalls)
	}

	h.mustConfig(t, true)
	if one.listCalls != 3 {
		t.Fatalf("expected forced refresh to bypass cache, got %d calls", one.listCalls)
	}
}

func TestConfigHotReloadRebuildsProvidersAndDiscoveryCache(t *testing.T) {
	cfg, providers := multiProviderConfig()
	h := newHarness(t, cfg, providers)
	one, two := providers["one"], providers["two"]

	h.mustConfig(t, false)
	detail := h.createSession(t, "fast")

	reloaded := cfg
	reloaded.Providers = maps.Clone(cfg.Providers)
	twoCfg := reloaded.Providers["two"]
	twoCfg.AutoDiscover = true
	reloaded.Providers["two"] = twoCfg
	reloaded.Agent.DefaultModel = "alt"
	raw, err := json.Marshal(reloaded)
	if err != nil {
		t.Fatalf("marshal reloaded config: %v", err)
	}
	if err := os.WriteFile(h.st.ConfigPath(), raw, 0o600); err != nil {
		t.Fatalf("write reloaded config: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(h.st.ConfigPath(), future, future); err != nil {
		t.Fatalf("bump config mtime: %v", err)
	}

	snapshot := h.mustConfig(t, false)
	if snapshot.DefaultModel != "alt" {
		t.Fatalf("expected hot-reloaded default model, got %+v", snapshot)
	}
	if findOption(snapshot, "two/auto-c") == nil {
		t.Fatalf("expected discovery for newly enabled provider: %v", modelIDs(snapshot))
	}
	if one.listCalls != 2 || two.listCalls != 1 {
		t.Fatalf("expected provider rebuild to reset discovery caches, got one=%d two=%d", one.listCalls, two.listCalls)
	}

	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Model: strPtr("alt")}); err != nil {
		t.Fatalf("patch model: %v", err)
	}
	two.setQueue(textReply("from-two", llm.Usage{}))
	events := h.chat(t, detail.ID, "route to two")
	if !hasEventType(events, "done") || two.requestCount() != 1 || two.lastRequest().Model != "m2" {
		t.Fatalf("expected patched session to route to provider two, got events=%v requests=%+v", eventTypes(events), two.requests)
	}

	invalid := cfg
	invalid.Agent.MaxSteps = -1
	raw, err = json.Marshal(invalid)
	if err != nil {
		t.Fatalf("marshal invalid config: %v", err)
	}
	if err := os.WriteFile(h.st.ConfigPath(), raw, 0o600); err != nil {
		t.Fatalf("write invalid config: %v", err)
	}
	if err := os.Chtimes(h.st.ConfigPath(), future.Add(time.Second), future.Add(time.Second)); err != nil {
		t.Fatalf("bump config mtime: %v", err)
	}
	if snapshot := h.mustConfig(t, false); snapshot.DefaultModel != "alt" {
		t.Fatalf("invalid hot reload must retain previous config, got %+v", snapshot)
	}
}

func strPtr(s string) *string { return &s }

func envRef(name string) string { return "$" + name }

func envBraceRef(name string) string { return "${" + name + "}" }

func TestUpdateModelContextWindowValidatesAndPersists(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})

	updated, err := h.rt.UpdateModelContextWindow("local", 64000)
	if err != nil {
		t.Fatalf("update context window: %v", err)
	}
	if updated != (ModelContextUpdate{Model: "local", ContextWindow: 64000, ContextWindowDefault: false}) {
		t.Fatalf("unexpected update result: %+v", updated)
	}
	persisted, err := h.st.LoadConfig()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if persisted.Models["local"].ContextWindow != 64000 {
		t.Fatalf("context window not persisted: %+v", persisted.Models["local"])
	}
	if option := findOption(h.mustConfig(t, false), "local"); option == nil || option.ContextWindow != 64000 || option.ContextWindowDefault {
		t.Fatalf("expected config snapshot to reflect the update: %+v", option)
	}
	restarted := h.restart(t)
	if option := findOption(restarted.mustConfig(t, false), "local"); option == nil || option.ContextWindow != 64000 || option.ContextWindowDefault {
		t.Fatalf("expected the updated context window to survive a restart: %+v", option)
	}

	discovered, err := h.rt.UpdateModelContextWindow("p/dynamic", 4096)
	if err != nil {
		t.Fatalf("update discovered model: %v", err)
	}
	if discovered != (ModelContextUpdate{Model: "p/dynamic", ContextWindow: 4096, ContextWindowDefault: false}) {
		t.Fatalf("unexpected discovered update result: %+v", discovered)
	}

	reset, err := h.rt.UpdateModelContextWindow("local", 0)
	if err != nil {
		t.Fatalf("reset context window: %v", err)
	}
	if reset != (ModelContextUpdate{Model: "local", ContextWindow: store.DefaultContextWindow, ContextWindowDefault: true}) {
		t.Fatalf("expected reset to default window, got %+v", reset)
	}

	for _, tc := range []struct {
		name   string
		model  string
		window int
		want   error
	}{
		{name: "empty model", model: "", window: 10, want: ErrInvalidModel},
		{name: "empty model with negative window", model: "", window: -1, want: ErrInvalidModel},
		{name: "unknown model", model: "ghost", window: 10, want: ErrInvalidModel},
		{name: "unknown provider", model: "ghost/model", window: 10, want: ErrInvalidModel},
		{name: "negative window", model: "local", window: -1, want: ErrInvalidInput},
	} {
		if _, err := h.rt.UpdateModelContextWindow(tc.model, tc.window); !errors.Is(err, tc.want) {
			t.Errorf("%s: expected %v, got %v", tc.name, tc.want, err)
		}
	}
}

func TestSessionsPersistAcrossRestart(t *testing.T) {
	providers := map[string]*scriptedProvider{"p": {}}
	h := newHarness(t, testConfig(), providers)
	providers["p"].setQueue(
		toolReply("tc1", "write", `{"path":"persist.txt","content":"kept"}`, llm.Usage{TotalTokens: 10}),
		textReply("persisted reply", llm.Usage{TotalTokens: 20}),
	)
	detail := h.createSession(t, "")
	h.chat(t, detail.ID, "hello persist")
	title := "Restarted Session"
	if _, err := h.rt.PatchSession(context.Background(), detail.ID, PatchSessionInput{Title: &title}); err != nil {
		t.Fatalf("patch title: %v", err)
	}

	restarted := h.restart(t)
	list := restarted.rt.ListSessions()
	if len(list) != 1 || list[0].ID != detail.ID || list[0].Title != "Restarted Session" {
		t.Fatalf("unexpected restored session list: %+v", list)
	}
	stored, err := restarted.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get restored session: %v", err)
	}
	if stored.Title != "Restarted Session" || storedRoles(stored.Messages) != "user,assistant,tool,assistant" || stored.Messages[2].IsError {
		t.Fatalf("unexpected restored session detail: %+v", stored)
	}

	providers["p"].setQueue(textReply("after restart", llm.Usage{}))
	events := restarted.chat(t, detail.ID, "hello again")
	if !hasEventType(events, "done") {
		t.Fatalf("expected restored session to accept chat, got %v", eventTypes(events))
	}
	req := providers["p"].lastRequest()
	if got, want := requestRoles(req), "system,user,assistant,tool,assistant,user"; got != want {
		t.Fatalf("expected restored history on next request, got %s want %s", got, want)
	}
	if req.Messages[4].Content != "persisted reply" || req.Messages[5].Content != "hello again" {
		t.Fatalf("unexpected restored history contents: %s", messageContents(req))
	}
}

func TestConfigReportsDiscoveryFailuresWithoutCachingThem(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "http://p/v1", AutoDiscover: true}
	p := &scriptedProvider{models: infos("dynamic"), listErr: errors.New("upstream 503")}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": p})

	for attempt := 1; attempt <= 2; attempt++ {
		snapshot := h.mustConfig(t, false)
		if len(snapshot.Models) != 2 || snapshot.Models[0].ID != "alt" || snapshot.Models[1].ID != "local" {
			t.Fatalf("explicit models must survive a discovery failure, got %+v", snapshot.Models)
		}
		if len(snapshot.DiscoveryErrors) != 1 || snapshot.DiscoveryErrors[0].Provider != "p" || !strings.Contains(snapshot.DiscoveryErrors[0].Error, "upstream 503") {
			t.Fatalf("expected the discovery failure on attempt %d to be reported, got %+v", attempt, snapshot.DiscoveryErrors)
		}
		if p.listCalls != attempt {
			t.Fatalf("failed discovery must not be cached: attempt %d saw %d list calls", attempt, p.listCalls)
		}
	}
	if p.requestCount() != 0 {
		t.Fatalf("discovery must never call the chat endpoint, got %d chat requests", p.requestCount())
	}
}

func TestCreateSessionAndChatOnDiscoveredModel(t *testing.T) {
	cfg := testConfig()
	cfg.Agent.DefaultModel = ""
	cfg.Models = map[string]store.ModelConfig{}
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "http://p/v1", AutoDiscover: true}
	p := &scriptedProvider{models: infos("dynamic")}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": p})
	p.setQueue(textReply("dynamic reply", llm.Usage{TotalTokens: 5}))

	if option := findOption(h.mustConfig(t, true), "p/dynamic"); option == nil || !option.Discovered || option.Model != "dynamic" {
		t.Fatalf("expected the discovered model option, got %+v", h.mustConfig(t, false).Models)
	}
	detail := h.createSession(t, "p/dynamic")
	if detail.Model != "p/dynamic" {
		t.Fatalf("expected the discovered model key on the session, got %q", detail.Model)
	}
	events := h.chat(t, detail.ID, "chat on discovered model")
	if !hasEventType(events, "done") || p.lastRequest().Model != "dynamic" {
		t.Fatalf("expected the request routed to upstream model dynamic, got events=%v request=%+v", eventTypes(events), p.lastRequest())
	}
}

func TestConfigHotReloadRebuildsProviderFromUpdatedConfig(t *testing.T) {
	cfg := testConfig()
	swapRef := envRef("GORU_TEST_SWAP_KEY")
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "http://one/v1", APIKey: swapRef}
	var seen []store.ProviderConfig
	p := &scriptedProvider{}
	deps := buildDependencies(t, "", "", map[string]*scriptedProvider{"p": p})
	deps.factory = func(name string, pcfg store.ProviderConfig) (provider, error) {
		if name != "p" {
			t.Errorf("unexpected provider %q", name)
		}
		seen = append(seen, pcfg)
		return p, nil
	}
	deps.writeConfig(t, cfg)
	h := startHarness(t, deps, map[string]*scriptedProvider{"p": p})
	h.mustConfig(t, false)

	bracedRef := envBraceRef("GORU_TEST_SWAP_KEY")
	updated := cfg
	updated.Providers = map[string]store.ProviderConfig{
		"p": {Type: "openai", BaseURL: "http://two/v1", APIKey: bracedRef},
	}
	raw, err := json.Marshal(updated)
	if err != nil {
		t.Fatalf("marshal updated config: %v", err)
	}
	if err := os.WriteFile(h.st.ConfigPath(), raw, 0o600); err != nil {
		t.Fatalf("write updated config: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(h.st.ConfigPath(), future, future); err != nil {
		t.Fatalf("bump config mtime: %v", err)
	}
	h.mustConfig(t, false)

	if len(seen) < 2 {
		t.Fatalf("expected the factory to rebuild on reload, calls=%d", len(seen))
	}
	last := seen[len(seen)-1]
	if last.BaseURL != "http://two/v1" || last.APIKey != bracedRef {
		t.Fatalf("expected the reloaded provider config passed to the factory, got %+v", last)
	}
}

func chatRequestSystemPrompt(req llm.ChatRequest) string {
	for _, m := range req.Messages {
		if m.Role == llm.RoleSystem {
			return m.Content
		}
	}
	return ""
}

func TestSystemPromptTracksInstructionFileAndConfigHotReloadBetweenTurns(t *testing.T) {
	cfg := testConfig()
	cfg.Agent.AppendSystemPrompt = "APPEND_V1_RULE"
	providers := map[string]*scriptedProvider{"p": {}}
	h := newHarness(t, cfg, providers)
	p := providers["p"]
	p.setQueue(textReply("turn 1", llm.Usage{TotalTokens: 5}), textReply("turn 2", llm.Usage{TotalTokens: 5}))
	agentsPath := filepath.Join(h.workdir, "AGENTS.md")
	if err := os.WriteFile(agentsPath, []byte("AGENTS_V1_RULE\n"), 0o600); err != nil {
		t.Fatalf("write AGENTS.md v1: %v", err)
	}
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn 1 prompt")

	if err := os.WriteFile(agentsPath, []byte("AGENTS_V2_RULE\n"), 0o600); err != nil {
		t.Fatalf("write AGENTS.md v2: %v", err)
	}
	updated := cfg
	updated.Agent.AppendSystemPrompt = "APPEND_V2_RULE"
	raw, err := json.Marshal(updated)
	if err != nil {
		t.Fatalf("marshal updated config: %v", err)
	}
	if err := os.WriteFile(h.st.ConfigPath(), raw, 0o600); err != nil {
		t.Fatalf("write updated config: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(h.st.ConfigPath(), future, future); err != nil {
		t.Fatalf("bump config mtime: %v", err)
	}
	h.chat(t, detail.ID, "turn 2 prompt")

	sys1 := chatRequestSystemPrompt(p.requests[0])
	sys2 := chatRequestSystemPrompt(p.requests[1])
	if !strings.Contains(sys1, "AGENTS_V1_RULE") || !strings.Contains(sys1, "APPEND_V1_RULE") || strings.Contains(sys1, "V2") {
		t.Fatalf("turn 1 system prompt mismatch:\n%s", sys1)
	}
	if !strings.Contains(sys2, "AGENTS_V2_RULE") || !strings.Contains(sys2, "APPEND_V2_RULE") || strings.Contains(sys2, "V1") {
		t.Fatalf("turn 2 system prompt must pick up the updated AGENTS.md and config without restart:\n%s", sys2)
	}
}

func TestUpdateModelContextWindowReportsIOFailuresAsInternal(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	if err := os.Remove(h.st.ConfigPath()); err != nil {
		t.Fatalf("remove config file: %v", err)
	}
	if err := os.Mkdir(h.st.ConfigPath(), 0o700); err != nil {
		t.Fatalf("replace config with directory: %v", err)
	}

	_, err := h.rt.UpdateModelContextWindow("local", 4096)
	if err == nil || errors.Is(err, ErrInvalidModel) || errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected an unwrapped I/O error for a config write failure, got %v", err)
	}
	if _, err := h.rt.UpdateModelContextWindow("", 4096); !errors.Is(err, ErrInvalidModel) {
		t.Fatalf("expected ErrInvalidModel for an empty model key, got %v", err)
	}
}
