package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func u64Ptr(v uint64) *uint64 { return &v }

func boolPointer(v bool) *bool { return &v }

func secretWrite(action, value string) *SecretWrite {
	return &SecretWrite{action: action, value: value}
}

func settingsOf(t *testing.T, h *harness) SettingsSnapshot {
	t.Helper()
	snapshot, err := h.rt.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	return snapshot
}

func snapshotProvider(snapshot SettingsSnapshot, name string) *ProviderSettings {
	for i := range snapshot.Providers {
		if snapshot.Providers[i].Name == name {
			return &snapshot.Providers[i]
		}
	}
	return nil
}

func snapshotModel(snapshot SettingsSnapshot, alias string) *ModelAliasSettings {
	for i := range snapshot.Models {
		if snapshot.Models[i].Alias == alias {
			return &snapshot.Models[i]
		}
	}
	return nil
}

func requireSettingsError(t *testing.T, err error, code, field string) *SettingsError {
	t.Helper()
	var settingsErr *SettingsError
	if !errors.As(err, &settingsErr) {
		t.Fatalf("expected *SettingsError, got %v", err)
	}
	if settingsErr.Code != code {
		t.Fatalf("settings error code = %q, want %q (%v)", settingsErr.Code, code, err)
	}
	if field != "" && settingsErr.Field != field {
		t.Fatalf("settings error field = %q, want %q (%v)", settingsErr.Field, field, err)
	}
	return settingsErr
}

func (h *harness) updateModelAliasContext(t *testing.T, alias string, window int) SettingsSnapshot {
	t.Helper()
	snapshot := settingsOf(t, h)
	existing := snapshotModel(snapshot, alias)
	if existing == nil {
		t.Fatalf("model alias %q not found", alias)
	}
	updated, err := h.rt.UpdateModelAlias(context.Background(), alias, ModelUpdateRequest{
		BaseRevision:  u64Ptr(snapshot.Revision),
		Provider:      existing.Provider,
		Model:         existing.Model,
		Name:          existing.Name,
		ContextWindow: window,
	})
	if err != nil {
		t.Fatalf("update model alias %q: %v", alias, err)
	}
	return updated
}

func TestUpdateModelAliasContextWindowValidatesAndPersists(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})

	updated := h.updateModelAliasContext(t, "local", 64000)
	if option := snapshotModel(updated, "local"); option == nil || option.ContextWindow != 64000 || option.EffectiveContextWindow != 64000 {
		t.Fatalf("unexpected updated model alias: %+v", option)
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

	reset := restarted.updateModelAliasContext(t, "local", 0)
	if option := snapshotModel(reset, "local"); option == nil || option.ContextWindow != 0 || option.EffectiveContextWindow != store.DefaultContextWindow {
		t.Fatalf("expected reset to default window, got %+v", option)
	}

	snapshot := settingsOf(t, restarted)
	_, err = restarted.rt.UpdateModelAlias(context.Background(), "ghost", ModelUpdateRequest{
		BaseRevision: u64Ptr(snapshot.Revision), Provider: "p", Model: "m1",
	})
	_ = requireSettingsError(t, err, SettingsCodeNotFound, "")

	_, err = restarted.rt.UpdateModelAlias(context.Background(), "local", ModelUpdateRequest{
		BaseRevision: u64Ptr(snapshot.Revision), Provider: "p", Model: "m1", ContextWindow: -1,
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "context_window")

	_, err = restarted.rt.UpdateModelAlias(context.Background(), "local", ModelUpdateRequest{
		BaseRevision: u64Ptr(snapshot.Revision), Provider: "ghost", Model: "m1",
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "provider")

	_, err = restarted.rt.UpdateModelAlias(context.Background(), "local", ModelUpdateRequest{
		Provider: "p", Model: "m1",
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "base_revision")
}

func TestUpdateModelContextWindowDirectRefAndLegacyEntries(t *testing.T) {
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.AutoDiscover = true
	cfg.Providers["p"] = pcfg
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {models: infos("dynamic")}})
	ctx := context.Background()
	h.mustConfig(t, true)

	snapshot := settingsOf(t, h)
	updated, err := h.rt.UpdateModelContextWindow(ctx, ModelContextUpdateRequest{
		BaseRevision:  u64Ptr(snapshot.Revision),
		Model:         " p/dynamic ",
		ContextWindow: 4096,
	})
	if err != nil {
		t.Fatalf("update direct model context: %v", err)
	}
	model := snapshotModel(updated, "p/dynamic")
	if model == nil || model.Provider != "p" || model.Model != "dynamic" || model.ContextWindow != 4096 || model.EffectiveContextWindow != 4096 {
		t.Fatalf("unexpected direct ref snapshot entry: %+v", model)
	}
	persisted, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if mc := persisted.Models["p/dynamic"]; mc.Provider != "p" || mc.Model != "dynamic" || mc.ContextWindow != 4096 {
		t.Fatalf("direct ref context window not persisted: %+v", mc)
	}
	detail := h.createSession(t, "p/dynamic")
	if detail.ContextWindow != 4096 || detail.ContextWindowDefault {
		t.Fatalf("session must use the direct ref context window, got %+v", detail)
	}

	updated, err = h.rt.UpdateModelContextWindow(ctx, ModelContextUpdateRequest{
		BaseRevision:  u64Ptr(updated.Revision),
		Model:         "p/dynamic",
		ContextWindow: 0,
	})
	if err != nil {
		t.Fatalf("reset direct model context: %v", err)
	}
	if model := snapshotModel(updated, "p/dynamic"); model == nil || model.ContextWindow != 0 || model.EffectiveContextWindow != store.DefaultContextWindow {
		t.Fatalf("unexpected reset direct ref entry: %+v", model)
	}

	legacyCfg := testConfig()
	legacyCfg.Models[" spaced "] = store.ModelConfig{Provider: "p", Model: "m1", Name: "Legacy Spaced", ContextWindow: 12345}
	legacy := newHarness(t, legacyCfg, map[string]*scriptedProvider{"p": {}})
	legacySnapshot := settingsOf(t, legacy)
	if legacyModel := snapshotModel(legacySnapshot, " spaced "); legacyModel == nil || legacyModel.ContextWindow != 12345 || legacyModel.EffectiveContextWindow != 12345 {
		t.Fatalf("legacy model key not loaded or honored: %+v", legacyModel)
	}
	legacyUpdated, err := legacy.rt.UpdateModelContextWindow(ctx, ModelContextUpdateRequest{
		BaseRevision:  u64Ptr(legacySnapshot.Revision),
		Model:         " spaced ",
		ContextWindow: 888,
	})
	if err != nil {
		t.Fatalf("update legacy key: %v", err)
	}
	legacyModel := snapshotModel(legacyUpdated, " spaced ")
	if legacyModel == nil || legacyModel.ContextWindow != 888 || legacyModel.Name != "Legacy Spaced" {
		t.Fatalf("unexpected updated legacy entry: %+v", legacyModel)
	}

	current := settingsOf(t, h)
	staleRevision := current.Revision
	if _, err := h.rt.UpdateModelContextWindow(ctx, ModelContextUpdateRequest{
		BaseRevision: u64Ptr(staleRevision), Model: "p/dynamic", ContextWindow: 1000,
	}); err != nil {
		t.Fatalf("update context before stale check: %v", err)
	}
	rawBefore, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.rt.UpdateModelContextWindow(ctx, ModelContextUpdateRequest{
		BaseRevision: u64Ptr(staleRevision), Model: "p/dynamic", ContextWindow: 2000,
	})
	_ = requireSettingsError(t, err, SettingsCodeRevisionConflict, "")
	rawAfter, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfter) != string(rawBefore) {
		t.Fatal("stale model context update must not modify config")
	}

	revision := settingsOf(t, h).Revision
	for _, tc := range []struct {
		name  string
		req   ModelContextUpdateRequest
		field string
	}{
		{name: "missing revision", req: ModelContextUpdateRequest{Model: "p/dynamic", ContextWindow: 1}, field: "base_revision"},
		{name: "empty model", req: ModelContextUpdateRequest{BaseRevision: u64Ptr(revision), Model: "  ", ContextWindow: 1}, field: "model"},
		{name: "negative context", req: ModelContextUpdateRequest{BaseRevision: u64Ptr(revision), Model: "p/dynamic", ContextWindow: -1}, field: "context_window"},
		{name: "unknown alias", req: ModelContextUpdateRequest{BaseRevision: u64Ptr(revision), Model: "ghost", ContextWindow: 1}, field: "model"},
		{name: "unknown provider ref", req: ModelContextUpdateRequest{BaseRevision: u64Ptr(revision), Model: "ghost/x", ContextWindow: 1}, field: "model"},
	} {
		_, err := h.rt.UpdateModelContextWindow(ctx, tc.req)
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, tc.field)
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

func TestSettingsUpdateReportsIOFailuresAsInternal(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	snapshot := settingsOf(t, h)
	if err := os.Remove(h.st.ConfigPath()); err != nil {
		t.Fatalf("remove config file: %v", err)
	}
	if err := os.Mkdir(h.st.ConfigPath(), 0o700); err != nil {
		t.Fatalf("replace config with directory: %v", err)
	}

	_, err := h.rt.UpdateToolsSettings(context.Background(), ToolsUpdateRequest{
		BaseRevision: u64Ptr(snapshot.Revision),
		Shell:        ShellUpdate{DefaultTimeoutSec: 10, MaxTimeoutSec: 20, SpillRetentionDays: 2},
	})
	var settingsErr *SettingsError
	if err == nil || errors.As(err, &settingsErr) {
		t.Fatalf("expected an unwrapped I/O error for a config write failure, got %v", err)
	}
}

func TestSettingsUpdateInvalidExternalConfigIsInternal(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	snapshot := settingsOf(t, h)
	broken := `{"version":1,"server":{"addr":"127.0.0.1:8080"},"providers":{"p":{"type":"openai","base_url":"","auto_discover":false}},"models":{"local":{"provider":"p","model":"m1"},"alt":{"provider":"p","model":"m2"}}}`
	if err := os.WriteFile(h.st.ConfigPath(), []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(h.st.ConfigPath(), future, future); err != nil {
		t.Fatal(err)
	}

	_, err := h.rt.UpdateToolsSettings(context.Background(), ToolsUpdateRequest{
		BaseRevision: u64Ptr(snapshot.Revision),
		Shell:        ShellUpdate{DefaultTimeoutSec: 10, MaxTimeoutSec: 20, SpillRetentionDays: 2},
	})
	var settingsErr *SettingsError
	var fieldErr *store.FieldError
	if err == nil || errors.As(err, &settingsErr) || errors.As(err, &fieldErr) {
		t.Fatalf("broken external config must be opaque internal error, got %#v", err)
	}
	raw, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != broken {
		t.Fatalf("broken external config must remain untouched, got %s", raw)
	}
	if after := settingsOf(t, h); after.Revision != snapshot.Revision || after.Tools.Shell != snapshot.Tools.Shell {
		t.Fatalf("broken external config must leave previous settings and revision: %+v want %+v", after, snapshot)
	}
}

func TestSettingsSnapshotReportsViewsReferencesAndCounts(t *testing.T) {
	t.Setenv("GORU_SETTINGS_PRESENT", "env-secret")
	t.Setenv("GORU_SETTINGS_ABSENT", "")
	enabled := false
	cfg := store.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:9090"
	cfg.Providers = map[string]store.ProviderConfig{
		"zeta":  {Type: store.ProviderTypeOpenCodeGo, APIKey: envRef("GORU_SETTINGS_PRESENT")},
		"alpha": {Type: store.ProviderTypeOpenAI, BaseURL: "http://alpha/v1", APIKey: "inline-secret"},
		"beta":  {Type: store.ProviderTypeOpenAI, BaseURL: "http://beta/v1", APIKey: envBraceRef("GORU_SETTINGS_ABSENT")},
	}
	cfg.Models = map[string]store.ModelConfig{
		"slow": {Provider: "beta", Model: "m2"},
		"fast": {Provider: "alpha", Model: "m1", Name: " Fast ", ContextWindow: 32000},
	}
	cfg.Agent = store.AgentConfig{
		DefaultModel:       "fast",
		MaxSteps:           7,
		SystemPrompt:       "sys",
		AppendSystemPrompt: "app",
		Compaction: store.CompactionConfig{
			Enabled:          &enabled,
			ReserveTokens:    2000,
			KeepRecentTokens: 3000,
			Model:            "alpha/m1",
		},
	}
	cfg.Tools.Shell = store.ShellToolConfig{DefaultTimeoutSec: 11, MaxTimeoutSec: 22, SpillRetentionDays: 3}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"alpha": {}, "beta": {}, "zeta": {}})

	h.createSession(t, "fast")
	h.createSession(t, "alpha/m1")
	h.createSession(t, "slow")
	emptySession := h.createSession(t, "fast")
	ghostSession := h.createSession(t, "fast")
	setModel := func(id, model string) {
		sess, err := h.rt.lookup(id)
		if err != nil {
			t.Fatalf("lookup session %s: %v", id, err)
		}
		h.rt.mu.Lock()
		sess.meta.Model = model
		h.rt.mu.Unlock()
	}
	setModel(emptySession.ID, "")
	setModel(ghostSession.ID, "ghost")

	snapshot := settingsOf(t, h)
	_, wantRevision := h.mgr.CurrentWithGeneration()
	if snapshot.Revision != wantRevision {
		t.Fatalf("snapshot revision = %d, want %d", snapshot.Revision, wantRevision)
	}
	if snapshot.Server != (ServerSettings{Addr: "127.0.0.1:9090", ActiveAddr: "127.0.0.1:9090", RestartRequired: false}) {
		t.Fatalf("unexpected server settings: %+v", snapshot.Server)
	}
	providerNames := make([]string, len(snapshot.Providers))
	for i, p := range snapshot.Providers {
		providerNames[i] = p.Name
	}
	if strings.Join(providerNames, ",") != "alpha,beta,zeta" {
		t.Fatalf("providers must be sorted by name, got %v", providerNames)
	}
	modelAliases := make([]string, len(snapshot.Models))
	for i, m := range snapshot.Models {
		modelAliases[i] = m.Alias
	}
	if strings.Join(modelAliases, ",") != "fast,slow" {
		t.Fatalf("models must be sorted by alias, got %v", modelAliases)
	}

	alpha := snapshotProvider(snapshot, "alpha")
	if alpha == nil || alpha.Type != "openai" || alpha.BaseURL != "http://alpha/v1" || alpha.SessionCount != 2 {
		t.Fatalf("unexpected alpha provider: %+v", alpha)
	}
	if strings.Join(alpha.ModelAliases, ",") != "fast" {
		t.Fatalf("unexpected alpha aliases: %v", alpha.ModelAliases)
	}
	if strings.Join(alpha.ReferencedBy, ",") != "agent.compaction.model,agent.default_model,models.fast" {
		t.Fatalf("unexpected alpha references: %v", alpha.ReferencedBy)
	}
	if alpha.APIKey.Configured != true || alpha.APIKey.Source != "inline" || alpha.APIKey.EnvVar != "" || alpha.APIKey.EnvPresent != nil {
		t.Fatalf("unexpected alpha api_key view: %+v", alpha.APIKey)
	}

	beta := snapshotProvider(snapshot, "beta")
	if beta == nil || beta.SessionCount != 1 || strings.Join(beta.ModelAliases, ",") != "slow" || strings.Join(beta.ReferencedBy, ",") != "models.slow" {
		t.Fatalf("unexpected beta provider: %+v", beta)
	}
	if !beta.APIKey.Configured || beta.APIKey.Source != "env" || beta.APIKey.EnvVar != "GORU_SETTINGS_ABSENT" || beta.APIKey.EnvPresent == nil || *beta.APIKey.EnvPresent {
		t.Fatalf("unexpected beta api_key view: %+v", beta.APIKey)
	}

	zeta := snapshotProvider(snapshot, "zeta")
	if zeta == nil || zeta.BaseURL != store.DefaultOpenCodeGoBaseURL || zeta.SessionCount != 0 {
		t.Fatalf("unexpected zeta provider: %+v", zeta)
	}
	if zeta.ModelAliases == nil || len(zeta.ModelAliases) != 0 || zeta.ReferencedBy == nil || len(zeta.ReferencedBy) != 0 {
		t.Fatalf("empty provider lists must be non-nil: %+v", zeta)
	}
	if !zeta.APIKey.Configured || zeta.APIKey.Source != "env" || zeta.APIKey.EnvVar != "GORU_SETTINGS_PRESENT" || zeta.APIKey.EnvPresent == nil || !*zeta.APIKey.EnvPresent {
		t.Fatalf("unexpected zeta api_key view: %+v", zeta.APIKey)
	}

	fast := snapshotModel(snapshot, "fast")
	if fast == nil || fast.Name != "Fast" || fast.ContextWindow != 32000 || fast.EffectiveContextWindow != 32000 || fast.SessionCount != 1 {
		t.Fatalf("unexpected fast model: %+v", fast)
	}
	if strings.Join(fast.ReferencedBy, ",") != "agent.default_model" {
		t.Fatalf("unexpected fast references: %v", fast.ReferencedBy)
	}
	slow := snapshotModel(snapshot, "slow")
	if slow == nil || slow.ContextWindow != 0 || slow.EffectiveContextWindow != store.DefaultContextWindow || slow.SessionCount != 1 {
		t.Fatalf("unexpected slow model: %+v", slow)
	}
	if slow.ReferencedBy == nil || len(slow.ReferencedBy) != 0 {
		t.Fatalf("empty alias references must be non-nil: %+v", slow.ReferencedBy)
	}

	if snapshot.Agent.DefaultModel != "fast" || snapshot.Agent.MaxSteps != 7 || snapshot.Agent.SystemPrompt != "sys" || snapshot.Agent.AppendSystemPrompt != "app" {
		t.Fatalf("unexpected agent settings: %+v", snapshot.Agent)
	}
	if snapshot.Agent.Compaction != (CompactionSettings{Enabled: false, ReserveTokens: 2000, KeepRecentTokens: 3000, Model: "alpha/m1"}) {
		t.Fatalf("unexpected compaction settings: %+v", snapshot.Agent.Compaction)
	}
	if snapshot.Tools.Shell != (ShellSettings{DefaultTimeoutSec: 11, MaxTimeoutSec: 22, SpillRetentionDays: 3}) {
		t.Fatalf("unexpected tools settings: %+v", snapshot.Tools)
	}

	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal settings snapshot: %v", err)
	}
	if strings.Contains(string(raw), "inline-secret") || strings.Contains(string(raw), "env-secret") {
		t.Fatalf("settings snapshot leaked an api key value: %s", raw)
	}
}

func TestSettingsProviderCRUDAndValidation(t *testing.T) {
	t.Setenv("GORU_SETTINGS_NEW", "new-secret")
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "http://p/v1", APIKey: "stored-key"}
	cfg.Providers["q"] = store.ProviderConfig{Type: "openai", BaseURL: "http://q/v1"}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}, "q": {}})
	ctx := context.Background()

	initial := settingsOf(t, h)
	created, err := h.rt.CreateProvider(ctx, ProviderCreateRequest{
		BaseRevision: u64Ptr(initial.Revision),
		Name:         "newp",
		Type:         store.ProviderTypeOpenCodeGo,
		BaseURL:      "",
		AutoDiscover: true,
		APIKey:       secretWrite("set", "$GORU_SETTINGS_NEW"),
	})
	if err != nil {
		t.Fatalf("create provider: %v", err)
	}
	if created.Revision != initial.Revision+1 {
		t.Fatalf("create provider revision = %d, want %d", created.Revision, initial.Revision+1)
	}
	newp := snapshotProvider(created, "newp")
	if newp == nil || newp.Type != store.ProviderTypeOpenCodeGo || newp.BaseURL != store.DefaultOpenCodeGoBaseURL || !newp.AutoDiscover {
		t.Fatalf("unexpected created provider: %+v", newp)
	}
	if !newp.APIKey.Configured || newp.APIKey.Source != "env" || newp.APIKey.EnvVar != "GORU_SETTINGS_NEW" || newp.APIKey.EnvPresent == nil || !*newp.APIKey.EnvPresent {
		t.Fatalf("unexpected created api_key view: %+v", newp.APIKey)
	}
	persisted, err := h.st.LoadConfig()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if persisted.Providers["newp"].APIKey != "${GORU_SETTINGS_NEW}" {
		t.Fatalf("expected normalized env key persisted, got %q", persisted.Providers["newp"].APIKey)
	}

	revision := created.Revision
	rawBefore, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		req   ProviderCreateRequest
		field string
	}{
		{
			name:  "keep on create",
			req:   ProviderCreateRequest{BaseRevision: u64Ptr(revision), Name: "other", Type: "openai", BaseURL: "http://o/v1", APIKey: secretWrite("keep", "")},
			field: "api_key",
		},
		{
			name:  "missing api key",
			req:   ProviderCreateRequest{BaseRevision: u64Ptr(revision), Name: "other", Type: "openai", BaseURL: "http://o/v1"},
			field: "api_key",
		},
		{
			name:  "invalid name",
			req:   ProviderCreateRequest{BaseRevision: u64Ptr(revision), Name: "bad/name", Type: "openai", BaseURL: "http://o/v1", APIKey: secretWrite("clear", "")},
			field: "name",
		},
		{
			name:  "duplicate name",
			req:   ProviderCreateRequest{BaseRevision: u64Ptr(revision), Name: "p", Type: "openai", BaseURL: "http://o/v1", APIKey: secretWrite("clear", "")},
			field: "name",
		},
		{
			name:  "missing type",
			req:   ProviderCreateRequest{BaseRevision: u64Ptr(revision), Name: "other", BaseURL: "http://o/v1", APIKey: secretWrite("clear", "")},
			field: "type",
		},
		{
			name:  "invalid base url",
			req:   ProviderCreateRequest{BaseRevision: u64Ptr(revision), Name: "other", Type: "openai", BaseURL: "ftp://o/v1", APIKey: secretWrite("clear", "")},
			field: "base_url",
		},
		{
			name:  "missing base revision",
			req:   ProviderCreateRequest{Name: "other", Type: "openai", BaseURL: "http://o/v1", APIKey: secretWrite("clear", "")},
			field: "base_revision",
		},
	} {
		_, err := h.rt.CreateProvider(ctx, tc.req)
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, tc.field)
	}
	rawAfter, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfter) != string(rawBefore) || settingsOf(t, h).Revision != revision {
		t.Fatalf("failed provider creates must not persist or bump the revision")
	}

	snapshot := settingsOf(t, h)
	updated, err := h.rt.UpdateProvider(ctx, "p", ProviderUpdateRequest{
		AuthMethod:          store.ProviderAuthMethodAPIKey,
		BaseRevision:        u64Ptr(snapshot.Revision),
		Type:                "openai",
		BaseURL:             " http://p2/v1 ",
		AutoDiscover:        true,
		HeaderTimeoutSec:    5,
		ChunkIdleTimeoutSec: 6,
		APIKey:              secretWrite("keep", ""),
	})
	if err != nil {
		t.Fatalf("update provider: %v", err)
	}
	p := snapshotProvider(updated, "p")
	if p == nil || p.BaseURL != "http://p2/v1" || !p.AutoDiscover || p.HeaderTimeoutSec != 5 || p.ChunkIdleTimeoutSec != 6 || p.APIKey.Source != "inline" {
		t.Fatalf("unexpected updated provider: %+v", p)
	}
	persisted, err = h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Providers["p"].APIKey != "stored-key" {
		t.Fatalf("keep must preserve the stored key, got %q", persisted.Providers["p"].APIKey)
	}

	updated, err = h.rt.UpdateProvider(ctx, "p", ProviderUpdateRequest{
		AuthMethod:   store.ProviderAuthMethodAPIKey,
		BaseRevision: u64Ptr(updated.Revision),
		Type:         "openai",
		BaseURL:      "http://p2/v1",
		APIKey:       secretWrite("clear", ""),
	})
	if err != nil {
		t.Fatalf("clear provider key: %v", err)
	}
	if p := snapshotProvider(updated, "p"); p == nil || p.APIKey.Configured {
		t.Fatalf("clear must remove the api key: %+v", p)
	}

	updated, err = h.rt.UpdateProvider(ctx, "p", ProviderUpdateRequest{
		AuthMethod:   store.ProviderAuthMethodAPIKey,
		BaseRevision: u64Ptr(updated.Revision),
		Type:         "openai",
		BaseURL:      "http://p2/v1",
		APIKey:       secretWrite("set", "$GORU_SETTINGS_NEW"),
	})
	if err != nil {
		t.Fatalf("set provider key: %v", err)
	}
	p = snapshotProvider(updated, "p")
	if p == nil || !p.APIKey.Configured || p.APIKey.Source != "env" || p.APIKey.EnvVar != "GORU_SETTINGS_NEW" {
		t.Fatalf("unexpected env key view: %+v", p)
	}

	staleRevision := updated.Revision
	_, err = h.rt.UpdateProvider(ctx, "p", ProviderUpdateRequest{
		AuthMethod:   store.ProviderAuthMethodAPIKey,
		BaseRevision: u64Ptr(staleRevision),
		Type:         "openai",
		BaseURL:      "http://p3/v1",
		APIKey:       secretWrite("keep", ""),
	})
	if err != nil {
		t.Fatalf("second update: %v", err)
	}
	rawBefore, err = os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.rt.UpdateProvider(ctx, "p", ProviderUpdateRequest{
		AuthMethod:   store.ProviderAuthMethodAPIKey,
		BaseRevision: u64Ptr(staleRevision),
		Type:         "openai",
		BaseURL:      "http://stale/v1",
		APIKey:       secretWrite("clear", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeRevisionConflict, "")
	rawAfter, err = os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfter) != string(rawBefore) {
		t.Fatal("stale provider update must not modify the config file")
	}

	_, err = h.rt.UpdateProvider(ctx, "ghost", ProviderUpdateRequest{
		AuthMethod:   store.ProviderAuthMethodAPIKey,
		BaseRevision: u64Ptr(settingsOf(t, h).Revision),
		Type:         "openai",
		BaseURL:      "http://ghost/v1",
		APIKey:       secretWrite("clear", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeNotFound, "")

	_, err = h.rt.UpdateProvider(ctx, "p", ProviderUpdateRequest{
		AuthMethod:   store.ProviderAuthMethodAPIKey,
		BaseRevision: u64Ptr(settingsOf(t, h).Revision),
		Type:         "openai",
		BaseURL:      "http://bad/v1?x=1",
		APIKey:       secretWrite("clear", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "base_url")
}

func TestSettingsModelAliasCRUDAndBlockers(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["q"] = store.ProviderConfig{Type: "openai", BaseURL: "http://q/v1"}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}, "q": {}})
	ctx := context.Background()

	initial := settingsOf(t, h)
	created, err := h.rt.CreateModelAlias(ctx, ModelCreateRequest{
		BaseRevision: u64Ptr(initial.Revision),
		Alias:        "fast",
		Provider:     "q",
		Model:        " model-q ",
		Name:         " Fast Q ",
	})
	if err != nil {
		t.Fatalf("create model alias: %v", err)
	}
	fast := snapshotModel(created, "fast")
	if fast == nil || fast.Provider != "q" || fast.Model != "model-q" || fast.Name != "Fast Q" || fast.EffectiveContextWindow != store.DefaultContextWindow {
		t.Fatalf("unexpected created alias: %+v", fast)
	}

	revision := created.Revision
	rawBefore, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		req   ModelCreateRequest
		field string
	}{
		{name: "duplicate alias", req: ModelCreateRequest{BaseRevision: u64Ptr(revision), Alias: "fast", Provider: "q", Model: "m"}, field: "alias"},
		{name: "invalid alias", req: ModelCreateRequest{BaseRevision: u64Ptr(revision), Alias: "bad/alias", Provider: "q", Model: "m"}, field: "alias"},
		{name: "unknown provider", req: ModelCreateRequest{BaseRevision: u64Ptr(revision), Alias: "new", Provider: "ghost", Model: "m"}, field: "provider"},
		{name: "missing model", req: ModelCreateRequest{BaseRevision: u64Ptr(revision), Alias: "new", Provider: "q", Model: "   "}, field: "model"},
		{name: "negative context", req: ModelCreateRequest{BaseRevision: u64Ptr(revision), Alias: "new", Provider: "q", Model: "m", ContextWindow: -1}, field: "context_window"},
		{name: "missing revision", req: ModelCreateRequest{Alias: "new", Provider: "q", Model: "m"}, field: "base_revision"},
	} {
		_, err := h.rt.CreateModelAlias(ctx, tc.req)
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, tc.field)
	}
	rawAfter, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfter) != string(rawBefore) || settingsOf(t, h).Revision != revision {
		t.Fatal("failed alias creates must not persist or bump the revision")
	}

	snapshot := settingsOf(t, h)
	updated, err := h.rt.UpdateModelAlias(ctx, "alt", ModelUpdateRequest{
		BaseRevision:  u64Ptr(snapshot.Revision),
		Provider:      "q",
		Model:         " model-q ",
		Name:          " Alt Q ",
		ContextWindow: 1000,
	})
	if err != nil {
		t.Fatalf("update model alias: %v", err)
	}
	if alt := snapshotModel(updated, "alt"); alt == nil || alt.Provider != "q" || alt.Model != "model-q" || alt.Name != "Alt Q" || alt.ContextWindow != 1000 || alt.EffectiveContextWindow != 1000 {
		t.Fatalf("unexpected updated alias: %+v", alt)
	}
	_, err = h.rt.UpdateModelAlias(ctx, "ghost", ModelUpdateRequest{BaseRevision: u64Ptr(updated.Revision), Provider: "q", Model: "m"})
	_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	_, err = h.rt.UpdateModelAlias(ctx, "alt", ModelUpdateRequest{BaseRevision: u64Ptr(updated.Revision), Provider: "q", Model: "m", ContextWindow: -1})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "context_window")
	_, err = h.rt.UpdateModelAlias(ctx, "alt", ModelUpdateRequest{BaseRevision: u64Ptr(updated.Revision), Provider: "ghost", Model: "m"})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "provider")

	snapshot = settingsOf(t, h)
	_, err = h.rt.DeleteModelAlias(ctx, "local", snapshot.Revision)
	settingsErr := requireSettingsError(t, err, SettingsCodeInUse, "")
	if strings.Join(settingsErr.UsedBy, ",") != "agent.default_model" {
		t.Fatalf("unexpected local alias blockers: %v", settingsErr.UsedBy)
	}

	snapshot = settingsOf(t, h)
	agentReq := AgentUpdateRequest{
		BaseRevision:       u64Ptr(snapshot.Revision),
		DefaultModel:       "fast",
		MaxSteps:           snapshot.Agent.MaxSteps,
		SystemPrompt:       snapshot.Agent.SystemPrompt,
		AppendSystemPrompt: snapshot.Agent.AppendSystemPrompt,
		Compaction: CompactionUpdate{
			Enabled:          boolPointer(snapshot.Agent.Compaction.Enabled),
			ReserveTokens:    snapshot.Agent.Compaction.ReserveTokens,
			KeepRecentTokens: snapshot.Agent.Compaction.KeepRecentTokens,
			Model:            snapshot.Agent.Compaction.Model,
		},
		Subagents: snapshot.Agent.Subagents,
	}
	snapshot, err = h.rt.UpdateAgentSettings(ctx, agentReq)
	if err != nil {
		t.Fatalf("update agent default model: %v", err)
	}
	snapshot, err = h.rt.DeleteModelAlias(ctx, "local", snapshot.Revision)
	if err != nil {
		t.Fatalf("delete unreferenced alias: %v", err)
	}
	if snapshotModel(snapshot, "local") != nil {
		t.Fatal("deleted alias must be absent from the snapshot")
	}

	_, err = h.rt.DeleteProvider(ctx, "q", snapshot.Revision)
	settingsErr = requireSettingsError(t, err, SettingsCodeInUse, "")
	if strings.Join(settingsErr.UsedBy, ",") != "agent.default_model,models.alt,models.fast" {
		t.Fatalf("unexpected provider blockers: %v", settingsErr.UsedBy)
	}
	_, err = h.rt.DeleteModelAlias(ctx, "fast", snapshot.Revision)
	settingsErr = requireSettingsError(t, err, SettingsCodeInUse, "")
	if strings.Join(settingsErr.UsedBy, ",") != "agent.default_model" {
		t.Fatalf("unexpected fast alias blockers: %v", settingsErr.UsedBy)
	}

	snapshot = settingsOf(t, h)
	agentReq.BaseRevision = u64Ptr(snapshot.Revision)
	agentReq.DefaultModel = ""
	snapshot, err = h.rt.UpdateAgentSettings(ctx, agentReq)
	if err != nil {
		t.Fatalf("clear agent default model: %v", err)
	}
	snapshot, err = h.rt.DeleteModelAlias(ctx, "fast", snapshot.Revision)
	if err != nil {
		t.Fatalf("delete fast alias: %v", err)
	}
	snapshot, err = h.rt.DeleteModelAlias(ctx, "alt", snapshot.Revision)
	if err != nil {
		t.Fatalf("delete alt alias: %v", err)
	}
	snapshot, err = h.rt.DeleteProvider(ctx, "q", snapshot.Revision)
	if err != nil {
		t.Fatalf("delete unreferenced provider: %v", err)
	}
	if snapshotProvider(snapshot, "q") != nil {
		t.Fatal("deleted provider must be absent from the snapshot")
	}
	_, err = h.rt.DeleteProvider(ctx, "p", snapshot.Revision)
	settingsErr = requireSettingsError(t, err, SettingsCodeInUse, "")
	if settingsErr.Message != "at least one provider must remain" || len(settingsErr.UsedBy) != 0 {
		t.Fatalf("unexpected last-provider error: %v", settingsErr)
	}
}

func TestSettingsAgentToolsServerUpdates(t *testing.T) {
	cfg := testConfig()
	cfg.Agent.Subagents.Concurrency = 3
	cfg.Agent.Subagents.Agents = map[string]store.SubagentConfig{
		"reviewer": {Description: "Reviews code", Prompt: "Review carefully.", Tools: []string{"read"}},
	}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	ctx := context.Background()

	snapshot := settingsOf(t, h)
	updated, err := h.rt.UpdateAgentSettings(ctx, AgentUpdateRequest{
		BaseRevision:       u64Ptr(snapshot.Revision),
		DefaultModel:       " alt ",
		MaxSteps:           9,
		SystemPrompt:       " sys ",
		AppendSystemPrompt: " app ",
		Compaction: CompactionUpdate{
			Enabled:          boolPointer(false),
			ReserveTokens:    123,
			KeepRecentTokens: 456,
			Model:            " local ",
		},
		Subagents: SubagentsSettings{MaxDepth: 2},
	})
	if err != nil {
		t.Fatalf("update agent: %v", err)
	}
	if updated.Revision != snapshot.Revision+1 {
		t.Fatalf("agent update revision = %d, want %d", updated.Revision, snapshot.Revision+1)
	}
	if updated.Agent.DefaultModel != "alt" || updated.Agent.MaxSteps != 9 || updated.Agent.SystemPrompt != " sys " || updated.Agent.AppendSystemPrompt != " app " {
		t.Fatalf("unexpected agent settings: %+v", updated.Agent)
	}
	if updated.Agent.Compaction != (CompactionSettings{Enabled: false, ReserveTokens: 123, KeepRecentTokens: 456, Model: "local"}) {
		t.Fatalf("unexpected compaction settings: %+v", updated.Agent.Compaction)
	}
	if updated.Agent.Subagents.MaxDepth != 2 {
		t.Fatalf("unexpected subagent settings: %+v", updated.Agent.Subagents)
	}
	persisted, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Agent.DefaultModel != "alt" || persisted.Agent.Compaction.Model != "local" || *persisted.Agent.Compaction.Enabled || persisted.Agent.Subagents.MaxDepth != 2 {
		t.Fatalf("agent settings not persisted: %+v", persisted.Agent)
	}
	if persisted.Agent.Subagents.Concurrency != 3 || len(persisted.Agent.Subagents.Agents) != 1 {
		t.Fatalf("agent settings update must preserve other subagent config: %+v", persisted.Agent.Subagents)
	}
	if _, ok := persisted.Agent.Subagents.Agents["reviewer"]; !ok {
		t.Fatalf("configured subagent agents were dropped: %+v", persisted.Agent.Subagents.Agents)
	}

	revision := updated.Revision
	rawBefore, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	validAgent := AgentUpdateRequest{
		BaseRevision: u64Ptr(revision),
		DefaultModel: "local",
		MaxSteps:     3,
		Compaction: CompactionUpdate{
			Enabled:          boolPointer(true),
			ReserveTokens:    100,
			KeepRecentTokens: 200,
		},
		Subagents: SubagentsSettings{MaxDepth: 1},
	}
	agentCases := []struct {
		name  string
		edit  func(*AgentUpdateRequest)
		field string
	}{
		{name: "missing enabled", edit: func(r *AgentUpdateRequest) { r.Compaction.Enabled = nil }, field: "agent.compaction.enabled"},
		{name: "negative max steps", edit: func(r *AgentUpdateRequest) { r.MaxSteps = -1 }, field: "agent.max_steps"},
		{name: "zero max depth", edit: func(r *AgentUpdateRequest) { r.Subagents.MaxDepth = 0 }, field: "agent.subagents.max_depth"},
		{name: "zero reserve", edit: func(r *AgentUpdateRequest) { r.Compaction.ReserveTokens = 0 }, field: "agent.compaction.reserve_tokens"},
		{name: "zero keep", edit: func(r *AgentUpdateRequest) { r.Compaction.KeepRecentTokens = 0 }, field: "agent.compaction.keep_recent_tokens"},
		{name: "unknown default model", edit: func(r *AgentUpdateRequest) { r.DefaultModel = "ghost" }, field: "agent.default_model"},
		{name: "unknown compaction model", edit: func(r *AgentUpdateRequest) { r.Compaction.Model = "ghost/x" }, field: "agent.compaction.model"},
	}
	for _, tc := range agentCases {
		req := validAgent
		tc.edit(&req)
		_, err := h.rt.UpdateAgentSettings(ctx, req)
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, tc.field)
	}
	rawAfter, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfter) != string(rawBefore) || settingsOf(t, h).Revision != revision {
		t.Fatal("rejected agent updates must not persist or bump the revision")
	}

	toolsUpdated, err := h.rt.UpdateToolsSettings(ctx, ToolsUpdateRequest{
		BaseRevision: u64Ptr(revision),
		Shell:        ShellUpdate{DefaultTimeoutSec: 10, MaxTimeoutSec: 20, SpillRetentionDays: 3},
	})
	if err != nil {
		t.Fatalf("update tools: %v", err)
	}
	if toolsUpdated.Tools.Shell != (ShellSettings{DefaultTimeoutSec: 10, MaxTimeoutSec: 20, SpillRetentionDays: 3}) {
		t.Fatalf("unexpected tools settings: %+v", toolsUpdated.Tools)
	}
	persisted, err = h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Tools.Shell != (store.ShellToolConfig{DefaultTimeoutSec: 10, MaxTimeoutSec: 20, SpillRetentionDays: 3}) {
		t.Fatalf("tools settings not persisted: %+v", persisted.Tools)
	}
	revision = toolsUpdated.Revision
	rawBefore, err = os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	toolCases := []struct {
		name  string
		shell ShellUpdate
		field string
	}{
		{name: "zero default", shell: ShellUpdate{DefaultTimeoutSec: 0, MaxTimeoutSec: 20, SpillRetentionDays: 3}, field: "tools.shell.default_timeout_sec"},
		{name: "zero max", shell: ShellUpdate{DefaultTimeoutSec: 10, MaxTimeoutSec: 0, SpillRetentionDays: 3}, field: "tools.shell.max_timeout_sec"},
		{name: "default over max", shell: ShellUpdate{DefaultTimeoutSec: 21, MaxTimeoutSec: 20, SpillRetentionDays: 3}, field: "tools.shell.default_timeout_sec"},
		{name: "zero retention", shell: ShellUpdate{DefaultTimeoutSec: 10, MaxTimeoutSec: 20, SpillRetentionDays: 0}, field: "tools.shell.spill_retention_days"},
	}
	for _, tc := range toolCases {
		_, err := h.rt.UpdateToolsSettings(ctx, ToolsUpdateRequest{BaseRevision: u64Ptr(revision), Shell: tc.shell})
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, tc.field)
	}
	rawAfter, err = os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfter) != string(rawBefore) || settingsOf(t, h).Revision != revision {
		t.Fatal("rejected tools updates must not persist or bump the revision")
	}

	serverUpdated, err := h.rt.UpdateServerSettings(ctx, ServerUpdateRequest{
		BaseRevision: u64Ptr(revision),
		Addr:         " :9099 ",
	})
	if err != nil {
		t.Fatalf("update server: %v", err)
	}
	if serverUpdated.Server.Addr != ":9099" || serverUpdated.Server.ActiveAddr != "127.0.0.1:8080" || !serverUpdated.Server.RestartRequired {
		t.Fatalf("unexpected server settings: %+v", serverUpdated.Server)
	}
	persisted, err = h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Server.Addr != ":9099" {
		t.Fatalf("server addr not persisted: %q", persisted.Server.Addr)
	}
	serverUpdated, err = h.rt.UpdateServerSettings(ctx, ServerUpdateRequest{
		BaseRevision: u64Ptr(serverUpdated.Revision),
		Addr:         "127.0.0.1:8080",
	})
	if err != nil {
		t.Fatalf("revert server addr: %v", err)
	}
	if serverUpdated.Server.RestartRequired {
		t.Fatalf("matching active addr must clear restart_required: %+v", serverUpdated.Server)
	}
	_, err = h.rt.UpdateServerSettings(ctx, ServerUpdateRequest{
		BaseRevision: u64Ptr(serverUpdated.Revision),
		Addr:         "not-an-addr",
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "addr")
}

func TestSettingsRunningGuardAllowsTestAndDiscover(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {models: infos("m1")}})
	detail := h.createSession(t, "local")
	done, started := holdUntilCanceled(h, detail.ID, "hold")
	awaitSignal(t, started)

	snapshot := settingsOf(t, h)
	revision := snapshot.Revision
	rawBefore, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mutators := []struct {
		name string
		run  func() error
	}{
		{
			name: "create provider",
			run: func() error {
				_, err := h.rt.CreateProvider(ctx, ProviderCreateRequest{
					BaseRevision: u64Ptr(revision), Name: "running-new", Type: "openai", BaseURL: "http://new/v1", APIKey: secretWrite("clear", ""),
				})
				return err
			},
		},
		{
			name: "update provider",
			run: func() error {
				_, err := h.rt.UpdateProvider(ctx, "p", ProviderUpdateRequest{
					AuthMethod:   store.ProviderAuthMethodAPIKey,
					BaseRevision: u64Ptr(revision), Type: "openai", BaseURL: "http://p/v1", APIKey: secretWrite("keep", ""),
				})
				return err
			},
		},
		{
			name: "delete provider",
			run: func() error {
				_, err := h.rt.DeleteProvider(ctx, "p", revision)
				return err
			},
		},
		{
			name: "create alias",
			run: func() error {
				_, err := h.rt.CreateModelAlias(ctx, ModelCreateRequest{
					BaseRevision: u64Ptr(revision), Alias: "running-alias", Provider: "p", Model: "m1",
				})
				return err
			},
		},
		{
			name: "update alias",
			run: func() error {
				_, err := h.rt.UpdateModelAlias(ctx, "local", ModelUpdateRequest{
					BaseRevision: u64Ptr(revision), Provider: "p", Model: "m1",
				})
				return err
			},
		},
		{
			name: "delete alias",
			run: func() error {
				_, err := h.rt.DeleteModelAlias(ctx, "alt", revision)
				return err
			},
		},
		{
			name: "update model context",
			run: func() error {
				_, err := h.rt.UpdateModelContextWindow(ctx, ModelContextUpdateRequest{
					BaseRevision: u64Ptr(revision), Model: "local", ContextWindow: 4096,
				})
				return err
			},
		},
		{
			name: "update agent",
			run: func() error {
				_, err := h.rt.UpdateAgentSettings(ctx, AgentUpdateRequest{
					BaseRevision: u64Ptr(revision),
					DefaultModel: "local",
					MaxSteps:     snapshot.Agent.MaxSteps,
					Compaction: CompactionUpdate{
						Enabled:          boolPointer(snapshot.Agent.Compaction.Enabled),
						ReserveTokens:    snapshot.Agent.Compaction.ReserveTokens,
						KeepRecentTokens: snapshot.Agent.Compaction.KeepRecentTokens,
						Model:            snapshot.Agent.Compaction.Model,
					},
					Subagents: snapshot.Agent.Subagents,
				})
				return err
			},
		},
		{
			name: "update tools",
			run: func() error {
				_, err := h.rt.UpdateToolsSettings(ctx, ToolsUpdateRequest{
					BaseRevision: u64Ptr(revision),
					Shell: ShellUpdate{
						DefaultTimeoutSec:  snapshot.Tools.Shell.DefaultTimeoutSec,
						MaxTimeoutSec:      snapshot.Tools.Shell.MaxTimeoutSec,
						SpillRetentionDays: snapshot.Tools.Shell.SpillRetentionDays,
					},
				})
				return err
			},
		},
		{
			name: "update server",
			run: func() error {
				_, err := h.rt.UpdateServerSettings(ctx, ServerUpdateRequest{BaseRevision: u64Ptr(revision), Addr: snapshot.Server.Addr})
				return err
			},
		},
	}
	for _, tc := range mutators {
		settingsErr := requireSettingsError(t, tc.run(), SettingsCodeInUse, "")
		if settingsErr.Message != settingsRunningMessage || len(settingsErr.UsedBy) != 0 {
			t.Fatalf("%s: unexpected running error: %v", tc.name, settingsErr)
		}
	}
	rawAfter, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfter) != string(rawBefore) || settingsOf(t, h).Revision != revision {
		t.Fatal("mutations blocked by a running turn must not modify config or revision")
	}

	testResult, err := h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "p", Type: "openai", BaseURL: "http://p/v1", APIKey: secretWrite("keep", ""),
	})
	if err != nil || !testResult.OK || len(testResult.Models) != 1 || testResult.Models[0].ID != "m1" {
		t.Fatalf("provider test must work while a turn is running: result=%+v err=%v", testResult, err)
	}
	discoverResult, err := h.rt.DiscoverProvider(ctx, "p")
	if err != nil || !discoverResult.OK || len(discoverResult.Models) != 1 {
		t.Fatalf("provider discover must work while a turn is running: result=%+v err=%v", discoverResult, err)
	}

	if _, err := h.rt.CancelSession(detail.ID); err != nil {
		t.Fatalf("cancel session: %v", err)
	}
	outcome := await(t, "the held chat to finish", done)
	if outcome.err == nil {
		t.Fatal("expected the canceled chat to return an error")
	}
}

func TestProviderTestAndDiscover(t *testing.T) {
	t.Setenv("GORU_PROVIDER_TEST_KEY", "env-secret-value")
	if encoded, err := json.Marshal(secretWrite("set", "top-secret")); err != nil || string(encoded) != "{}" {
		t.Fatalf("SecretWrite must marshal without exposing fields: %s (%v)", encoded, err)
	}
	cfg := testConfig()
	cfg.Providers = map[string]store.ProviderConfig{
		"p":            {Type: "openai", BaseURL: "http://p/v1", APIKey: "inline-secret"},
		"envp":         {Type: "openai", BaseURL: "http://env/v1", APIKey: envBraceRef("GORU_PROVIDER_TEST_KEY")},
		"fail":         {Type: "openai", BaseURL: "http://draft/v1", APIKey: "inline-secret"},
		"short":        {Type: "openai", BaseURL: "http://short/v1", APIKey: "abc"},
		"slowdiscover": {Type: "openai", BaseURL: "http://slow/v1", APIKey: "abc"},
	}
	models := []llm.ModelInfo{
		{ID: "m1", Name: "Model One", ContextWindow: 220000},
		{ID: "m2"},
	}
	p := &scriptedProvider{models: models}
	envp := &scriptedProvider{models: infos("env-model")}
	fail := &scriptedProvider{listErr: errors.New("auth inline-secret failed at http://draft/v1/models")}
	short := &scriptedProvider{listErr: errors.New("short rejected abc at http://short/v1")}
	slowDiscover := &scriptedProvider{}
	slowDiscover.setListHook(func(ctx context.Context) ([]llm.ModelInfo, error) {
		<-ctx.Done()
		return nil, fmt.Errorf("slow discover abc failed: %w", ctx.Err())
	})
	empty := &scriptedProvider{}
	type factoryCall struct {
		name             string
		key              string
		baseURL          string
		headerTimeoutSec int
	}
	var calls []factoryCall
	deps := buildDependencies(t, "", "", nil)
	deps.factory = func(name string, pcfg store.ProviderConfig) (provider, error) {
		calls = append(calls, factoryCall{name: name, key: pcfg.APIKey, baseURL: pcfg.BaseURL, headerTimeoutSec: pcfg.HeaderTimeoutSec})
		switch name {
		case "p", "":
			return p, nil
		case "envp":
			return envp, nil
		case "fail":
			return fail, nil
		case "short":
			return short, nil
		case "slowdiscover":
			return slowDiscover, nil
		case "empty":
			return empty, nil
		case "factory-fail":
			return nil, fmt.Errorf("factory rejected key %s", pcfg.APIKey)
		default:
			return nil, fmt.Errorf("unknown provider %q", name)
		}
	}
	deps.writeConfig(t, cfg)
	h := startHarness(t, deps, map[string]*scriptedProvider{"p": p, "envp": envp, "fail": fail, "short": short, "slowdiscover": slowDiscover})
	ctx := context.Background()

	before := settingsOf(t, h)
	rawBefore, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}

	result, err := h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "p", Type: "openai", BaseURL: " http://draft/v1 ", HeaderTimeoutSec: 4, APIKey: secretWrite("keep", ""),
	})
	if err != nil {
		t.Fatalf("test provider: %v", err)
	}
	if !result.OK || len(result.Models) != 2 || result.Models[0] != (DiscoveredModel{ID: "m1", Name: "Model One", ContextWindow: 220000}) || result.Models[1].ID != "m2" {
		t.Fatalf("unexpected test result: %+v", result)
	}
	lastCall := calls[len(calls)-1]
	if lastCall.name != "p" || lastCall.key != "inline-secret" || lastCall.baseURL != "http://draft/v1" || lastCall.headerTimeoutSec != 4 {
		t.Fatalf("unexpected provider built for test: %+v", lastCall)
	}

	result, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "envp", Type: "openai", BaseURL: "http://env/v1", APIKey: secretWrite("keep", ""),
	})
	if err != nil || !result.OK {
		t.Fatalf("test env provider: result=%+v err=%v", result, err)
	}
	if got := calls[len(calls)-1].key; got != "env-secret-value" {
		t.Fatalf("keep must resolve the stored env reference, got %q", got)
	}

	result, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("clear", ""),
	})
	if err != nil || !result.OK || calls[len(calls)-1].name != "" {
		t.Fatalf("unnamed test without keep must work: result=%+v err=%v calls=%+v", result, err, calls[len(calls)-1])
	}

	result, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "empty", Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("clear", ""),
	})
	if err != nil || !result.OK || result.Models == nil || len(result.Models) != 0 {
		t.Fatalf("empty model list must be non-nil: result=%+v err=%v", result, err)
	}
	encoded, err := json.Marshal(result)
	if err != nil || string(encoded) != `{"ok":true,"models":[]}` {
		t.Fatalf("unexpected empty success result JSON: %s (%v)", encoded, err)
	}

	_, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "bad/name", Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("clear", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "name")
	_, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("keep", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "name")
	_, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "ghost", Type: "openai", BaseURL: "http://ghost/v1", APIKey: secretWrite("keep", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	_, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Type: "openai", BaseURL: "", APIKey: secretWrite("clear", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "base_url")
	_, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Type: "", BaseURL: "http://draft/v1", APIKey: secretWrite("clear", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "type")

	result, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "fail", Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("set", "inline-secret"),
	})
	if err != nil || result.OK || strings.Contains(result.Error, "inline-secret") || !strings.Contains(result.Error, "***") {
		t.Fatalf("connection failure must be sanitized: result=%+v err=%v", result, err)
	}
	encoded, err = json.Marshal(result)
	if err != nil || strings.Contains(string(encoded), `"models"`) || !strings.Contains(string(encoded), `"ok":false`) {
		t.Fatalf("unexpected failure result JSON: %s (%v)", encoded, err)
	}
	result, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "factory-fail", Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("set", "inline-secret"),
	})
	if err != nil || result.OK || strings.Contains(result.Error, "inline-secret") || !strings.Contains(result.Error, "***") {
		t.Fatalf("factory failure must be sanitized: result=%+v err=%v", result, err)
	}

	pCallsBeforeGet := p.listCalls
	afterTest := settingsOf(t, h)
	if afterTest.Revision != before.Revision || afterTest.Revision != settingsOf(t, h).Revision {
		t.Fatalf("provider test must not change the revision: %d -> %d", before.Revision, afterTest.Revision)
	}
	if local := snapshotModel(afterTest, "local"); local == nil || local.EffectiveContextWindow != store.DefaultContextWindow {
		t.Fatalf("provider test must not populate the discovery cache: %+v", local)
	}
	if p.listCalls != pCallsBeforeGet {
		t.Fatal("GET /api/settings must not trigger discovery")
	}
	rawAfterTest, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfterTest) != string(rawBefore) {
		t.Fatal("provider test must not persist config")
	}

	discovered, err := h.rt.DiscoverProvider(ctx, "p")
	if err != nil || !discovered.OK || len(discovered.Models) != 2 || discovered.Models[0].ID != "m1" {
		t.Fatalf("discover provider: result=%+v err=%v", discovered, err)
	}
	pCallsAfterDiscover := p.listCalls
	afterDiscover := settingsOf(t, h)
	if local := snapshotModel(afterDiscover, "local"); local == nil || local.EffectiveContextWindow != 220000 {
		t.Fatalf("discover must update known effective context: %+v", local)
	}
	if p.listCalls != pCallsAfterDiscover || afterDiscover.Revision != before.Revision {
		t.Fatal("settings reads must not trigger discovery or persist the discovered cache")
	}
	rawAfterDiscover, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfterDiscover) != string(rawBefore) {
		t.Fatal("discover must not persist config")
	}

	failCallsBefore := fail.listCalls
	for attempt := 1; attempt <= 2; attempt++ {
		failed, err := h.rt.DiscoverProvider(ctx, "fail")
		if err != nil || failed.OK || strings.Contains(failed.Error, "inline-secret") || !strings.Contains(failed.Error, "***") {
			t.Fatalf("attempt %d: discover failure must be sanitized: result=%+v err=%v", attempt, failed, err)
		}
		if fail.listCalls != failCallsBefore+attempt {
			t.Fatalf("attempt %d: failed discovery must not be cached, list calls=%d", attempt, fail.listCalls)
		}
	}
	shortCallsBefore := short.listCalls
	for attempt := 1; attempt <= 2; attempt++ {
		failed, err := h.rt.DiscoverProvider(ctx, "short")
		if err != nil || failed.OK || strings.Contains(failed.Error, "abc") || !strings.Contains(failed.Error, "***") {
			t.Fatalf("attempt %d: short-key discover failure must be sanitized: result=%+v err=%v", attempt, failed, err)
		}
		if short.listCalls != shortCallsBefore+attempt {
			t.Fatalf("attempt %d: failed discovery must not be cached, list calls=%d", attempt, short.listCalls)
		}
	}
	slowCtx, cancelSlow := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancelSlow()
	start := time.Now()
	failed, err := h.rt.DiscoverProvider(slowCtx, "slowdiscover")
	if err != nil || failed.OK || strings.Contains(failed.Error, "abc") || !strings.Contains(failed.Error, "***") || !strings.Contains(failed.Error, context.DeadlineExceeded.Error()) {
		t.Fatalf("slow discover failure must time out and redact: result=%+v err=%v", failed, err)
	}
	if elapsed := time.Since(start); elapsed >= modelDiscoverTimeout {
		t.Fatalf("discover with expired parent context took %v, want less than %v", elapsed, modelDiscoverTimeout)
	}
	_, err = h.rt.DiscoverProvider(ctx, "ghost")
	_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
}

func TestProviderTestAllowsLegacyProviderNames(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["legacy/provider"] = store.ProviderConfig{Type: "openai", BaseURL: "http://legacy/v1", APIKey: "stored-slash"}
	cfg.Providers["legacy provider"] = store.ProviderConfig{Type: "openai", BaseURL: "http://space/v1", APIKey: "stored-space"}
	type factoryCall struct {
		name    string
		key     string
		baseURL string
	}
	var calls []factoryCall
	p := &scriptedProvider{models: infos("m1")}
	deps := buildDependencies(t, "", "", nil)
	deps.factory = func(name string, pcfg store.ProviderConfig) (provider, error) {
		calls = append(calls, factoryCall{name: name, key: pcfg.APIKey, baseURL: pcfg.BaseURL})
		switch name {
		case "p", "legacy/provider", "legacy provider":
			return p, nil
		default:
			return nil, fmt.Errorf("unknown provider %q", name)
		}
	}
	deps.writeConfig(t, cfg)
	h := startHarness(t, deps, map[string]*scriptedProvider{"p": p})
	ctx := context.Background()

	for _, tc := range []struct {
		name   string
		stored string
	}{
		{name: "legacy/provider", stored: "stored-slash"},
		{name: "legacy provider", stored: "stored-space"},
	} {
		result, err := h.rt.TestProvider(ctx, ProviderTestRequest{
			Name: tc.name, Type: "openai", BaseURL: "http://legacy/v1", APIKey: secretWrite("keep", ""),
		})
		if err != nil || !result.OK {
			t.Fatalf("keep legacy provider %q: result=%+v err=%v", tc.name, result, err)
		}
		if last := calls[len(calls)-1]; last.name != tc.name || last.key != tc.stored {
			t.Fatalf("legacy keep %q built %+v", tc.name, last)
		}
		result, err = h.rt.TestProvider(ctx, ProviderTestRequest{
			Name: tc.name, Type: "openai", BaseURL: "http://legacy/v1", APIKey: secretWrite("set", "new-secret"),
		})
		if err != nil || !result.OK {
			t.Fatalf("set legacy provider %q: result=%+v err=%v", tc.name, result, err)
		}
		if last := calls[len(calls)-1]; last.name != tc.name || last.key != "new-secret" {
			t.Fatalf("legacy set %q built %+v", tc.name, last)
		}
		result, err = h.rt.TestProvider(ctx, ProviderTestRequest{
			Name: tc.name, Type: "openai", BaseURL: "http://legacy/v1", APIKey: secretWrite("clear", ""),
		})
		if err != nil || !result.OK {
			t.Fatalf("clear legacy provider %q: result=%+v err=%v", tc.name, result, err)
		}
		if last := calls[len(calls)-1]; last.name != tc.name || last.key != "" {
			t.Fatalf("legacy clear %q built %+v", tc.name, last)
		}
	}

	_, err := h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "bad/name", Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("clear", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "name")
	_, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "bad/name", Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("set", "x"),
	})
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "name")
	_, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "unknown legacy/name", Type: "openai", BaseURL: "http://draft/v1", APIKey: secretWrite("keep", ""),
	})
	_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
}

func TestSecretWriteRequestDecoding(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "http://p/v1", APIKey: "stored"}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	ctx := context.Background()

	snapshot := settingsOf(t, h)
	var create ProviderCreateRequest
	createRaw := fmt.Sprintf(`{"base_revision":%d,"name":"created","type":"openai","base_url":"http://created/v1","auto_discover":true,"header_timeout_sec":1,"chunk_idle_timeout_sec":2,"api_key":{"action":"set","value":"top-secret"}}`, snapshot.Revision)
	if err := json.Unmarshal([]byte(createRaw), &create); err != nil {
		t.Fatalf("unmarshal create request: %v", err)
	}
	if create.APIKey == nil || create.APIKey.action != "set" || create.APIKey.value != "top-secret" {
		t.Fatalf("unexpected decoded secret write: %+v", create.APIKey)
	}
	created, err := h.rt.CreateProvider(ctx, create)
	if err != nil {
		t.Fatalf("create provider from JSON: %v", err)
	}
	if p := snapshotProvider(created, "created"); p == nil || p.APIKey.Source != "inline" {
		t.Fatalf("unexpected created provider: %+v", p)
	}
	persisted, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Providers["created"].APIKey != "top-secret" {
		t.Fatalf("decoded set key not persisted: %q", persisted.Providers["created"].APIKey)
	}

	var testKeep ProviderTestRequest
	if err := json.Unmarshal([]byte(`{"name":"p","type":"openai","base_url":"http://p/v1","api_key":{"action":"keep"}}`), &testKeep); err != nil {
		t.Fatalf("unmarshal test keep request: %v", err)
	}
	if testKeep.APIKey == nil || testKeep.APIKey.action != "keep" || testKeep.APIKey.value != "" {
		t.Fatalf("unexpected decoded keep: %+v", testKeep.APIKey)
	}
	result, err := h.rt.TestProvider(ctx, testKeep)
	if err != nil || !result.OK {
		t.Fatalf("test keep request: result=%+v err=%v", result, err)
	}

	snapshot = settingsOf(t, h)
	var updateKeep ProviderUpdateRequest
	updateKeepRaw := fmt.Sprintf(`{"base_revision":%d,"type":"openai","base_url":"http://p2/v1","auth_method":"api_key","api_key":{"action":"keep"}}`, snapshot.Revision)
	if err := json.Unmarshal([]byte(updateKeepRaw), &updateKeep); err != nil {
		t.Fatalf("unmarshal update keep request: %v", err)
	}
	if updateKeep.APIKey == nil || updateKeep.APIKey.action != "keep" || updateKeep.APIKey.value != "" {
		t.Fatalf("unexpected decoded update keep: %+v", updateKeep.APIKey)
	}
	updated, err := h.rt.UpdateProvider(ctx, "p", updateKeep)
	if err != nil {
		t.Fatalf("update provider keep: %v", err)
	}
	persisted, err = h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Providers["p"].APIKey != "stored" {
		t.Fatalf("keep via JSON must preserve stored key, got %q", persisted.Providers["p"].APIKey)
	}

	var updateClear ProviderUpdateRequest
	updateClearRaw := fmt.Sprintf(`{"base_revision":%d,"type":"openai","base_url":"http://p2/v1","auth_method":"api_key","api_key":{"action":"clear"}}`, updated.Revision)
	if err := json.Unmarshal([]byte(updateClearRaw), &updateClear); err != nil {
		t.Fatalf("unmarshal update clear request: %v", err)
	}
	if updateClear.APIKey == nil || updateClear.APIKey.action != "clear" || updateClear.APIKey.value != "" {
		t.Fatalf("unexpected decoded update clear: %+v", updateClear.APIKey)
	}
	cleared, err := h.rt.UpdateProvider(ctx, "p", updateClear)
	if err != nil {
		t.Fatalf("update provider clear: %v", err)
	}
	if p := snapshotProvider(cleared, "p"); p == nil || p.APIKey.Configured {
		t.Fatalf("clear via JSON must remove key: %+v", p)
	}

	var createKeep ProviderCreateRequest
	createKeepRaw := fmt.Sprintf(`{"base_revision":%d,"name":"keepnew","type":"openai","base_url":"http://keepnew/v1","api_key":{"action":"keep"}}`, cleared.Revision)
	if err := json.Unmarshal([]byte(createKeepRaw), &createKeep); err != nil {
		t.Fatalf("unmarshal create keep request: %v", err)
	}
	if createKeep.APIKey == nil || createKeep.APIKey.action != "keep" {
		t.Fatalf("unexpected decoded create keep: %+v", createKeep.APIKey)
	}
	_, err = h.rt.CreateProvider(ctx, createKeep)
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "api_key")

	var invalidAction ProviderTestRequest
	if err := json.Unmarshal([]byte(`{"name":"p","type":"openai","base_url":"http://p/v1","api_key":{"action":"bogus"}}`), &invalidAction); err != nil {
		t.Fatalf("unmarshal invalid action: %v", err)
	}
	if invalidAction.APIKey == nil || invalidAction.APIKey.action != "bogus" {
		t.Fatalf("unexpected decoded invalid action: %+v", invalidAction.APIKey)
	}
	_, err = h.rt.TestProvider(ctx, invalidAction)
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "api_key")

	var emptyValue ProviderTestRequest
	if err := json.Unmarshal([]byte(`{"name":"p","type":"openai","base_url":"http://p/v1","api_key":{"action":"set","value":""}}`), &emptyValue); err != nil {
		t.Fatalf("unmarshal empty value: %v", err)
	}
	if emptyValue.APIKey == nil || emptyValue.APIKey.action != "set" || emptyValue.APIKey.value != "" {
		t.Fatalf("unexpected decoded empty value: %+v", emptyValue.APIKey)
	}
	_, err = h.rt.TestProvider(ctx, emptyValue)
	_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "api_key")
}

func TestProviderTestShortKeyRedactionAndTimeout(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["short"] = store.ProviderConfig{Type: "openai", BaseURL: "http://short/v1", APIKey: "abc"}
	cfg.Providers["slow"] = store.ProviderConfig{Type: "openai", BaseURL: "http://slow/v1", APIKey: "abc"}
	shortProv := &scriptedProvider{listErr: errors.New("upstream rejected abc")}
	slowProv := &scriptedProvider{}
	slowProv.setListHook(func(ctx context.Context) ([]llm.ModelInfo, error) {
		<-ctx.Done()
		return nil, fmt.Errorf("slow request abc failed: %w", ctx.Err())
	})
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}, "short": shortProv, "slow": slowProv})
	ctx := context.Background()

	result, err := h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "short", Type: "openai", BaseURL: "http://short/v1", APIKey: secretWrite("keep", ""),
	})
	if err != nil || result.OK || strings.Contains(result.Error, "abc") || !strings.Contains(result.Error, "***") {
		t.Fatalf("short key failure must be redacted: result=%+v err=%v", result, err)
	}

	start := time.Now()
	result, err = h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "slow", Type: "openai", BaseURL: "http://slow/v1", APIKey: secretWrite("keep", ""),
	})
	if err != nil || result.OK || strings.Contains(result.Error, "abc") || !strings.Contains(result.Error, "***") {
		t.Fatalf("timeout failure must be redacted: result=%+v err=%v", result, err)
	}
	if elapsed := time.Since(start); elapsed < modelDiscoverTimeout {
		t.Fatalf("discovery timeout returned after %v, want at least %v", elapsed, modelDiscoverTimeout)
	}
	if !strings.Contains(result.Error, context.DeadlineExceeded.Error()) {
		t.Fatalf("timeout failure must report a deadline, got %q", result.Error)
	}
}

func TestSettingsRunningGuardDuringCompaction(t *testing.T) {
	h, p := discoveringCompactionHarness(t)
	summarizing := make(chan struct{})
	resume := make(chan struct{})
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if !isCompactionRequest(req) {
			return llm.ChatResponse{}, errors.New("unexpected chat call")
		}
		close(summarizing)
		select {
		case <-resume:
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "SUMMARY"}}, nil
		case <-ctx.Done():
			return llm.ChatResponse{}, ctx.Err()
		}
	})
	done := startCompact(h, discoveringSessionID)
	awaitSignal(t, summarizing)

	snapshot := settingsOf(t, h)
	revision := snapshot.Revision
	rawBefore, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, err = h.rt.UpdateModelContextWindow(ctx, ModelContextUpdateRequest{
		BaseRevision: u64Ptr(revision), Model: "p/dynamic", ContextWindow: 4096,
	})
	settingsErr := requireSettingsError(t, err, SettingsCodeInUse, "")
	if settingsErr.Message != settingsRunningMessage || len(settingsErr.UsedBy) != 0 {
		t.Fatalf("unexpected compact running error: %v", settingsErr)
	}

	testResult, err := h.rt.TestProvider(ctx, ProviderTestRequest{
		Name: "p", Type: "openai", BaseURL: "http://p/v1", APIKey: secretWrite("keep", ""),
	})
	if err != nil || !testResult.OK || len(testResult.Models) != 1 || testResult.Models[0].ID != "dynamic" {
		t.Fatalf("provider test must work while compacting: result=%+v err=%v", testResult, err)
	}
	discoverResult, err := h.rt.DiscoverProvider(ctx, "p")
	if err != nil || !discoverResult.OK || len(discoverResult.Models) != 1 || discoverResult.Models[0].ID != "dynamic" {
		t.Fatalf("provider discover must work while compacting: result=%+v err=%v", discoverResult, err)
	}
	rawAfter, err := os.ReadFile(h.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(rawAfter) != string(rawBefore) || settingsOf(t, h).Revision != revision {
		t.Fatal("settings reads and blocked mutations must not modify config while compacting")
	}

	close(resume)
	outcome := await(t, "held compaction", done)
	if outcome.err != nil {
		t.Fatalf("compaction: %v", outcome.err)
	}
}

func TestSettingsJSONWireShape(t *testing.T) {
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.APIKey = "secret"
	cfg.Providers["p"] = pcfg
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	snapshot := settingsOf(t, h)

	checkKeys := func(label string, raw []byte, want ...string) map[string]json.RawMessage {
		t.Helper()
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatalf("%s: decode: %v (%s)", label, err, raw)
		}
		if len(fields) != len(want) {
			t.Fatalf("%s: got %d keys, want %d: %s", label, len(fields), len(want), raw)
		}
		for _, key := range want {
			if _, ok := fields[key]; !ok {
				t.Fatalf("%s: missing key %q in %s", label, key, raw)
			}
		}
		return fields
	}

	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	top := checkKeys("settings", raw, "revision", "server", "providers", "models", "agent", "tools")
	checkKeys("server", top["server"], "addr", "active_addr", "restart_required")

	var providers []json.RawMessage
	if err := json.Unmarshal(top["providers"], &providers); err != nil || len(providers) != 1 {
		t.Fatalf("providers shape: len=%d err=%v", len(providers), err)
	}
	provider := checkKeys("provider", providers[0],
		"name", "type", "base_url", "auth_method", "auto_discover", "header_timeout_sec", "chunk_idle_timeout_sec",
		"api_key", "model_aliases", "referenced_by", "session_count",
	)
	checkKeys("api_key", provider["api_key"], "configured", "source")

	var models []json.RawMessage
	if err := json.Unmarshal(top["models"], &models); err != nil || len(models) != 2 {
		t.Fatalf("models shape: len=%d err=%v", len(models), err)
	}
	for _, modelRaw := range models {
		checkKeys("model", modelRaw,
			"alias", "provider", "model", "name", "context_window", "effective_context_window", "referenced_by", "session_count",
		)
	}

	agent := checkKeys("agent", top["agent"], "default_model", "max_steps", "system_prompt", "append_system_prompt", "compaction", "subagents")
	checkKeys("compaction", agent["compaction"], "enabled", "reserve_tokens", "keep_recent_tokens", "model")
	checkKeys("subagents", agent["subagents"], "max_depth")
	tools := checkKeys("tools", top["tools"], "shell")
	checkKeys("shell", tools["shell"], "default_timeout_sec", "max_timeout_sec", "spill_retention_days")

	successRaw, err := json.Marshal(ProviderTestResult{OK: true, Models: []DiscoveredModel{{ID: "m1", Name: "Model One", ContextWindow: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	success := checkKeys("provider test success", successRaw, "ok", "models")
	var discovered []json.RawMessage
	if err := json.Unmarshal(success["models"], &discovered); err != nil || len(discovered) != 1 {
		t.Fatalf("discovered models shape: len=%d err=%v", len(discovered), err)
	}
	checkKeys("discovered model", discovered[0], "id", "name", "context_window")
	emptyRaw, err := json.Marshal(ProviderTestResult{OK: true, Models: []DiscoveredModel{}})
	if err != nil || string(emptyRaw) != `{"ok":true,"models":[]}` {
		t.Fatalf("empty success shape: %s (%v)", emptyRaw, err)
	}
	failureRaw, err := json.Marshal(ProviderTestResult{OK: false, Error: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	checkKeys("provider test failure", failureRaw, "ok", "error")
}
