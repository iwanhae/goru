//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestTier1_Server_FirstRunAutoCreatesConfig(t *testing.T) {
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	probe, err := (&net.ListenConfig{}).Listen(probeCtx, "tcp", "127.0.0.1:8080")
	probeCancel()
	if err != nil {
		skipUnlessCoverageIsRequired(t, fmt.Sprintf("port 8080 is already in use, the first-run default cannot be exercised: %v", err))
	}
	_ = probe.Close()

	goruHome := t.TempDir()
	ts := startServer(t, ServerOptions{
		GoruHome:        goruHome,
		Addr:            "127.0.0.1:8080",
		SkipWriteConfig: true,
	})

	cfgPath := filepath.Join(goruHome, "config.json")
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("expected auto-created config.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.json mode 0600, got %o", info.Mode().Perm())
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read auto-created config.json: %v", err)
	}
	var diskCfg ConfigSpec
	if err := json.Unmarshal(raw, &diskCfg); err != nil {
		t.Fatalf("parse auto-created config.json: %v", err)
	}
	if diskCfg.Version != 1 {
		t.Fatalf("expected config version 1, got %d", diskCfg.Version)
	}
	if diskCfg.Server.Addr != "127.0.0.1:8080" {
		t.Fatalf("expected loopback-only default server.addr 127.0.0.1:8080, got %q", diskCfg.Server.Addr)
	}

	cfgResp, _ := ts.GetConfig(t, "")
	if cfgResp.HomeDir != goruHome {
		t.Fatalf("expected home_dir %q, got %q", goruHome, cfgResp.HomeDir)
	}

	code := ts.Stop(t)
	if code != 0 {
		t.Fatalf("expected clean exit code 0 on SIGTERM, got %d", code)
	}
}

func TestTier1_Server_ServesEmbeddedWebUIAndAssets(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	status, headers, body := ts.DoRequest(t, http.MethodGet, "/", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET / status=%d body=%s", status, string(body))
	}
	if !strings.Contains(headers.Get("Content-Type"), "text/html") {
		t.Fatalf("expected text/html content type, got %q", headers.Get("Content-Type"))
	}
	html := string(body)
	if !strings.Contains(html, `<div id="root">`) && !strings.Contains(html, `id="root"`) {
		t.Fatalf("expected root mount in index.html, got:\n%s", html)
	}

	assetRe := regexp.MustCompile(`/(assets/[^"'\s>]+)`)
	matches := assetRe.FindAllStringSubmatch(html, -1)
	if len(matches) == 0 {
		t.Fatalf("expected /assets/* references in index.html, got:\n%s", html)
	}
	for _, m := range matches {
		assetPath := "/" + m[1]
		aStatus, _, aBody := ts.DoRequest(t, http.MethodGet, assetPath, nil, "")
		if aStatus != http.StatusOK || len(aBody) == 0 {
			t.Fatalf("GET %s status=%d len=%d", assetPath, aStatus, len(aBody))
		}
	}
}

func TestTier1_Server_SPAFallbackServesIndexHTML(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	_, _, indexBody := ts.DoRequest(t, http.MethodGet, "/", nil, "")
	status, headers, fallbackBody := ts.DoRequest(t, http.MethodGet, "/sessions/arbitrary-client-route", nil, "")
	if status != http.StatusOK {
		t.Fatalf("expected 200 SPA fallback, got %d", status)
	}
	if !strings.Contains(headers.Get("Content-Type"), "text/html") {
		t.Fatalf("expected text/html content type on SPA fallback, got %q", headers.Get("Content-Type"))
	}
	if string(fallbackBody) != string(indexBody) {
		t.Fatalf("SPA fallback body did not match index.html")
	}
}

func TestTier1_Server_ShutdownTerminatesRunningBashJobs(t *testing.T) {
	mock := newMockOpenAI(t)
	marker := "goru-e2e-shutdown-sleep-7f3a"
	started := make(chan struct{})
	mock.Enqueue(
		mockToolResp("job", "bash", `{"command":"touch job.started && sleep 45 # `+marker+`","timeout":60}`, &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}),
		MockResponse{ContentChunks: []string{"never finishes"}, StartedCh: started, BlockUntilCanceled: true},
	)
	workdir := t.TempDir()
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream := StartChatStreamAsync(ctx, ts, sess.ID, "start a long job")
	waitForFile(t, filepath.Join(workdir, "job.started"), 5*time.Second)

	if code := ts.Stop(t); code != 0 {
		t.Fatalf("expected a clean shutdown while a bash job runs, got exit code %d:\n%s", code, ts.Logs())
	}
	select {
	case <-stream.Done:
	case <-time.After(10 * time.Second):
		t.Fatal("client stream stayed open after the server shut down")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processExistsWithCmdline(t, marker) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the bash job survived the server shutdown; logs:\n%s", ts.Logs())
}

func processExistsWithCmdline(t *testing.T, marker string) bool {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Skipf("cannot inspect /proc on this platform: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		if strings.Contains(string(raw), marker) {
			return true
		}
	}
	return false
}

func TestTier1_Server_GracefulShutdownOnSIGTERM(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	start := time.Now()
	code := ts.Stop(t)
	elapsed := time.Since(start)
	if code != 0 {
		t.Fatalf("expected exit code 0 on SIGTERM, got %d", code)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("expected graceful shutdown within 5s, took %v", elapsed)
	}
}

func TestTier1_Server_ConfigHotReloadUpdatesModelAndMaxSteps(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.MaxSteps = 4
	ts := startServer(t, ServerOptions{Config: cfg})

	initial, _ := ts.GetConfig(t, "")
	if initial.DefaultModel != "primary" || initial.MaxSteps != 4 {
		t.Fatalf("unexpected initial config: %+v", initial)
	}

	updated := *cfg
	updated.Agent.DefaultModel = "secondary"
	updated.Agent.MaxSteps = 9
	updated.Models = map[string]ModelConfigSpec{
		"primary":   {Provider: "mock", Model: "mock-primary", Name: "Mock Primary"},
		"secondary": {Provider: "mock", Model: "mock-secondary", Name: "Mock Secondary"},
	}
	ts.WriteConfigSpec(t, updated)

	after, _ := ts.GetConfig(t, "")
	if after.DefaultModel != "secondary" {
		t.Fatalf("expected hot-reloaded default_model secondary, got %q", after.DefaultModel)
	}
	if after.MaxSteps != 9 {
		t.Fatalf("expected hot-reloaded max_steps 9, got %d", after.MaxSteps)
	}
	foundSecondary := false
	for _, m := range after.Models {
		if m.ID == "secondary" && m.Model == "mock-secondary" {
			foundSecondary = true
		}
	}
	if !foundSecondary {
		t.Fatalf("expected hot-reloaded model secondary in %+v", after.Models)
	}
}

func TestTier1_Server_StartupPrunesOldBashSpillLogs(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	goruHome := t.TempDir()
	spillDir := filepath.Join(goruHome, "tmp", "bash")
	if err := os.MkdirAll(spillDir, 0o750); err != nil {
		t.Fatalf("mkdir spill dir: %v", err)
	}
	oldPath := filepath.Join(spillDir, "goru-bash-old.log")
	freshPath := filepath.Join(spillDir, "goru-bash-fresh.log")
	if err := os.WriteFile(oldPath, []byte("old spill\n"), 0o600); err != nil {
		t.Fatalf("write old spill: %v", err)
	}
	if err := os.WriteFile(freshPath, []byte("fresh spill\n"), 0o600); err != nil {
		t.Fatalf("write fresh spill: %v", err)
	}
	oldTime := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes old spill: %v", err)
	}

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Tools = &ToolsConfigSpec{
		Bash: BashToolConfigSpec{
			DefaultTimeoutSec:  120,
			MaxTimeoutSec:      600,
			SpillRetentionDays: 7,
		},
	}
	_ = startServer(t, ServerOptions{GoruHome: goruHome, Config: cfg})

	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expected aged spill log to be deleted on startup, stat err=%v", err)
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Fatalf("expected fresh spill log to be retained, stat err=%v", err)
	}
}

func TestTier1_Models_GetConfigReturnsMetadataAndTools(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.MaxSteps = 12
	ts := startServer(t, ServerOptions{Config: cfg})

	got, _ := ts.GetConfig(t, "")
	if got.Workdir != ts.Workdir {
		t.Fatalf("expected workdir %q, got %q", ts.Workdir, got.Workdir)
	}
	if got.HomeDir != ts.GoruHome {
		t.Fatalf("expected home_dir %q, got %q", ts.GoruHome, got.HomeDir)
	}
	if got.DefaultModel != "primary" || got.MaxSteps != 12 {
		t.Fatalf("unexpected metadata: default_model=%q max_steps=%d", got.DefaultModel, got.MaxSteps)
	}
	toolSet := make(map[string]bool, len(got.Tools))
	for _, name := range got.Tools {
		toolSet[name] = true
	}
	for _, expected := range []string{"read", "write", "edit", "bash", "rg"} {
		if !toolSet[expected] {
			t.Fatalf("expected tool %q in %v", expected, got.Tools)
		}
	}
	if len(got.Models) == 0 || got.Models[0].ID != "primary" {
		t.Fatalf("expected primary model in config models: %+v", got.Models)
	}
}

func TestTier1_Models_APIKeyEnvVarResolutionAndNoLeak(t *testing.T) {
	t.Parallel()
	mockA := newMockOpenAI(t)
	mockB := newMockOpenAI(t)
	mockA.SetModels([]string{"disc-a"})
	mockA.Enqueue(mockTextResp("reply from A", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}))
	mockB.Enqueue(mockTextResp("reply from B", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}))

	valAlpha := "goru-e2e-val-alpha-9182"
	valBeta := "goru-e2e-val-beta-7364"

	cfg := defaultMockConfig(mockA.BaseURL())
	cfg.Providers = map[string]ProviderConfigSpec{
		"alpha": {
			Type:         "openai",
			BaseURL:      mockA.BaseURL(),
			APIKey:       envRef("GORU_E2E_VAL_A"),
			AutoDiscover: true,
		},
		"beta": {
			Type:    "openai",
			BaseURL: mockB.BaseURL(),
			APIKey:  envBraceRef("GORU_E2E_VAL_B"),
		},
	}
	cfg.Models = map[string]ModelConfigSpec{
		"primary": {Provider: "alpha", Model: "model-a"},
		"second":  {Provider: "beta", Model: "model-b"},
	}

	ts := startServer(t, ServerOptions{
		Config: cfg,
		ExtraEnv: []string{
			"GORU_E2E_VAL_A=" + valAlpha,
			"GORU_E2E_VAL_B=" + valBeta,
		},
	})

	_, rawCfg := ts.GetConfig(t, "")
	assertNoSecretLeak(t, "GET /api/config", rawCfg, valAlpha, valBeta, "GORU_E2E_VAL_A", "GORU_E2E_VAL_B")
	if got := mockA.LastModelsAuth(); got != "Bearer "+valAlpha {
		t.Fatalf("expected /models Authorization Bearer %s, got %q", valAlpha, got)
	}

	sessA, rawCreateA := ts.CreateSession(t, "primary")
	assertNoSecretLeak(t, "POST /api/sessions", rawCreateA, valAlpha, valBeta)
	ChatStreamMustSucceed(t, ts, sessA.ID, "hello alpha")

	sessB, _ := ts.CreateSession(t, "second")
	ChatStreamMustSucceed(t, ts, sessB.ID, "hello beta")

	_, rawDetailA := ts.GetSession(t, sessA.ID)
	assertNoSecretLeak(t, "GET /api/sessions/A", rawDetailA, valAlpha, valBeta)

	reqsA := mockA.Requests()
	if len(reqsA) != 1 || reqsA[0].AuthHeader != "Bearer "+valAlpha {
		t.Fatalf("expected mockA auth Bearer %s, got %+v", valAlpha, reqsA)
	}
	reqsB := mockB.Requests()
	if len(reqsB) != 1 || reqsB[0].AuthHeader != "Bearer "+valBeta {
		t.Fatalf("expected mockB auth Bearer %s, got %+v", valBeta, reqsB)
	}
}

func TestTier1_Models_AutoDiscoveryMergesProviderModels(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetModels([]string{"zeta-model", "alpha-model"})

	cfg := defaultMockConfig(mock.BaseURL())
	p := cfg.Providers["mock"]
	p.AutoDiscover = true
	cfg.Providers["mock"] = p

	ts := startServer(t, ServerOptions{Config: cfg})
	got, _ := ts.GetConfig(t, "")

	var foundExplicit, foundAlpha, foundZeta bool
	for _, m := range got.Models {
		switch m.ID {
		case "primary":
			foundExplicit = !m.Discovered && m.Model == "mock-primary"
		case "mock/alpha-model":
			foundAlpha = m.Discovered && m.Provider == "mock" && m.Model == "alpha-model"
		case "mock/zeta-model":
			foundZeta = m.Discovered && m.Provider == "mock" && m.Model == "zeta-model"
		default:
		}
	}
	if !foundExplicit || !foundAlpha || !foundZeta {
		t.Fatalf("expected explicit + discovered models, got %+v", got.Models)
	}
}

func TestTier1_Models_AutoDiscoveryTTLCacheAndRefreshBypass(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetModels([]string{"model-v1"})

	cfg := defaultMockConfig(mock.BaseURL())
	p := cfg.Providers["mock"]
	p.AutoDiscover = true
	cfg.Providers["mock"] = p

	ts := startServer(t, ServerOptions{Config: cfg})
	_, _ = ts.GetConfig(t, "")
	callsAfterFirst := mock.ModelsCalls()
	_, _ = ts.GetConfig(t, "")
	if mock.ModelsCalls() != callsAfterFirst {
		t.Fatalf("expected /models to be TTL cached, calls went from %d to %d", callsAfterFirst, mock.ModelsCalls())
	}

	mock.SetModels([]string{"model-v1", "model-v2"})
	refreshed1, _ := ts.GetConfig(t, "?refresh=1")
	if mock.ModelsCalls() != callsAfterFirst+1 {
		t.Fatalf("expected ?refresh=1 to call /models again, calls=%d", mock.ModelsCalls())
	}
	hasV2 := false
	for _, m := range refreshed1.Models {
		if m.ID == "mock/model-v2" {
			hasV2 = true
		}
	}
	if !hasV2 {
		t.Fatalf("expected mock/model-v2 after ?refresh=1, got %+v", refreshed1.Models)
	}

	mock.SetModels([]string{"model-v1", "model-v2", "model-v3"})
	refreshedTrue, _ := ts.GetConfig(t, "?refresh=true")
	if mock.ModelsCalls() != callsAfterFirst+2 {
		t.Fatalf("expected ?refresh=true to call /models again, calls=%d", mock.ModelsCalls())
	}
	hasV3 := false
	for _, m := range refreshedTrue.Models {
		if m.ID == "mock/model-v3" {
			hasV3 = true
		}
	}
	if !hasV3 {
		t.Fatalf("expected mock/model-v3 after ?refresh=true, got %+v", refreshedTrue.Models)
	}
}

func TestTier1_Models_PatchContextWindowPersistsAcrossRestart(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	status, _, raw := ts.DoJSON(t, http.MethodPatch, "/api/config/models", map[string]any{
		"model":          "primary",
		"context_window": 65536,
	})
	if status != http.StatusOK {
		t.Fatalf("PATCH /api/config/models status=%d body=%s", status, string(raw))
	}
	var updated ModelContextResponse
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("unmarshal PATCH response: %v", err)
	}
	if updated.Model != "primary" || updated.ContextWindow != 65536 || updated.ContextWindowDefault {
		t.Fatalf("unexpected PATCH response: %+v", updated)
	}

	ts2 := ts.Restart(t)
	cfgAfter, _ := ts2.GetConfig(t, "")
	found := false
	for _, m := range cfgAfter.Models {
		if m.ID == "primary" {
			found = true
			if m.ContextWindow != 65536 || m.ContextWindowDefault {
				t.Fatalf("expected persisted context_window 65536 (non-default), got %+v", m)
			}
		}
	}
	if !found {
		t.Fatalf("primary model missing after restart: %+v", cfgAfter.Models)
	}
}

func TestTier1_Models_MultiProviderRoutingDistinctEndpoints(t *testing.T) {
	t.Parallel()
	mockA := newMockOpenAI(t)
	mockB := newMockOpenAI(t)
	mockA.Enqueue(mockTextResp("from-A", &UsageDTO{PromptTokens: 5, CompletionTokens: 3, TotalTokens: 8}))
	mockB.Enqueue(mockTextResp("from-B", &UsageDTO{PromptTokens: 6, CompletionTokens: 4, TotalTokens: 10}))

	cfg := defaultMockConfig(mockA.BaseURL())
	cfg.Providers["mockb"] = ProviderConfigSpec{Type: "openai", BaseURL: mockB.BaseURL()}
	cfg.Models["model-b"] = ModelConfigSpec{Provider: "mockb", Model: "remote-b"}

	ts := startServer(t, ServerOptions{Config: cfg})
	sessA, _ := ts.CreateSession(t, "primary")
	sessB, _ := ts.CreateSession(t, "model-b")

	evA := ChatStreamMustSucceed(t, ts, sessA.ID, "ping A")
	evB := ChatStreamMustSucceed(t, ts, sessB.ID, "ping B")

	if got := collectEventText(evA, "assistant_delta"); got != "from-A" {
		t.Fatalf("expected from-A, got %q", got)
	}
	if got := collectEventText(evB, "assistant_delta"); got != "from-B" {
		t.Fatalf("expected from-B, got %q", got)
	}
	reqsA := mockA.Requests()
	reqsB := mockB.Requests()
	if len(reqsA) != 1 || reqsA[0].Model != "mock-primary" {
		t.Fatalf("unexpected mockA requests: %+v", reqsA)
	}
	if len(reqsB) != 1 || reqsB[0].Model != "remote-b" {
		t.Fatalf("unexpected mockB requests: %+v", reqsB)
	}
}

func TestTier1_Models_CredentialBearingBaseURLIsRejectedAtStartup(t *testing.T) {
	goruHome := t.TempDir()
	trimmed := strings.TrimPrefix(newMockOpenAI(t).BaseURL(), "http://")
	urlToken := strings.Join([]string{"goru", "e2e", "url", "token", "4d21"}, "-")
	cfg := defaultMockConfig("http://" + trimmed)
	cfg.Providers["mock"] = ProviderConfigSpec{
		Type:    "openai",
		BaseURL: "http://user:" + urlToken + "@" + trimmed + "?api_key=" + urlToken,
	}
	ts := startServer(t, ServerOptions{
		GoruHome:          goruHome,
		Config:            cfg,
		ExpectStartupFail: true,
	})
	if ts.ExitCode() == 0 {
		t.Fatal("expected goru to refuse a base_url that carries credentials or a query string")
	}
	if !strings.Contains(ts.Logs(), "credentials belong in api_key") {
		t.Fatalf("expected the config error to explain where credentials go, got:\n%s", ts.Logs())
	}
	assertNoSecretLeak(t, "startup log", []byte(ts.Logs()), urlToken)
}
