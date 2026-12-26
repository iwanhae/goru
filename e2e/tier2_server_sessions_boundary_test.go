//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTier2_Server_UnknownAPIRouteReturns404NotSPA(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		status, headers, body := ts.DoRequest(t, method, "/api/nonexistent", nil, "")
		if status != http.StatusNotFound {
			t.Fatalf("%s /api/nonexistent expected 404, got %d body=%s", method, status, string(body))
		}
		if strings.Contains(headers.Get("Content-Type"), "text/html") || strings.Contains(string(body), `id="root"`) {
			t.Fatalf("%s /api/nonexistent returned SPA HTML instead of 404 plain text", method)
		}
	}
}

func TestTier2_Server_ServesAnyHostOriginContentTypeWithinBodyLimits(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	post := func(host string, header http.Header, contentType, body string) (int, []byte) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.BaseURL+"/api/sessions", strings.NewReader(body))
		if err != nil {
			t.Fatalf("create request: %v", err)
		}
		req.Host = host
		for key, values := range header {
			req.Header[key] = values
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := ts.Client.Do(req)
		if err != nil {
			t.Fatalf("execute request: %v", err)
		}
		defer closeQuietly(resp.Body)
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	crossSiteBrowser := http.Header{}
	crossSiteBrowser.Set("Origin", "http://attacker.example")
	crossSiteBrowser.Set("Sec-Fetch-Site", "cross-site")
	probes := []struct {
		name        string
		host        string
		header      http.Header
		contentType string
	}{
		{name: "plain", contentType: "application/json"},
		{name: "foreign hostname", host: "attacker.example:8080", contentType: "application/json"},
		{name: "lan address", host: "192.168.0.10:8080", contentType: "application/json"},
		{name: "cross-site browser", header: crossSiteBrowser, contentType: "application/json"},
		{name: "text/plain", contentType: "text/plain"},
		{name: "no content type"},
	}
	for _, probe := range probes {
		status, body := post(probe.host, probe.header, probe.contentType, `{"model":"primary"}`)
		if status != http.StatusCreated {
			t.Errorf("%s: expected the request to be served normally (201), got %d body=%s", probe.name, status, body)
		}
	}
	if list, _ := ts.ListSessions(t); len(list) != len(probes) {
		t.Fatalf("expected %d created sessions, got %+v", len(probes), list)
	}

	oversized := strings.Repeat("m", 2<<20)
	if status, body := post("", nil, "application/json", `{"model":"`+oversized+`"}`); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: expected 413, got %d body=%.200s", status, body)
	}
	if status, body := post("", nil, "application/json", `{"model":"primary"} trailing`); status != http.StatusBadRequest {
		t.Fatalf("trailing data: expected 400, got %d body=%s", status, body)
	}
}

func TestTier2_Server_MissingAssetReturns404InsteadOfSPA(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	status, headers, body := ts.DoRequest(t, http.MethodGet, "/assets/does-not-exist.js", nil, "")
	if status != http.StatusNotFound || strings.Contains(headers.Get("Content-Type"), "text/html") {
		t.Fatalf("missing assets must return 404 instead of the SPA shell, got %d %q body=%s", status, headers.Get("Content-Type"), body)
	}
}

func TestTier2_Server_InvalidConfigHotReloadRetainsPreviousValid(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.MaxSteps = 5
	ts := startServer(t, ServerOptions{Config: cfg})

	ts.WriteConfigRaw(t, "{invalid json!!!")
	retained, _ := ts.GetConfig(t, "")
	if retained.DefaultModel != "primary" || retained.MaxSteps != 5 {
		t.Fatalf("expected prior valid config retained after corrupt hot-reload, got %+v", retained)
	}

	recovered := *cfg
	recovered.Agent.MaxSteps = 11
	ts.WriteConfigSpec(t, recovered)
	after, _ := ts.GetConfig(t, "")
	if after.MaxSteps != 11 {
		t.Fatalf("expected hot-reload recovery to max_steps 11, got %d", after.MaxSteps)
	}
}

func TestTier2_Server_HotReloadRejectsNegativeMaxSteps(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.MaxSteps = 7
	ts := startServer(t, ServerOptions{Config: cfg})

	invalid := *cfg
	invalid.Agent.MaxSteps = -1
	ts.WriteConfigSpec(t, invalid)

	got, _ := ts.GetConfig(t, "")
	if got.MaxSteps != 7 {
		t.Fatalf("expected negative max_steps rejected and previous max_steps=7 retained, got %d", got.MaxSteps)
	}
}

func TestTier2_Server_StartupFailsFastOnCorruptConfig(t *testing.T) {
	t.Parallel()
	goruHome := t.TempDir()
	corruptRaw := `{"version": 1, "broken": [`
	ts := startServer(t, ServerOptions{
		GoruHome:          goruHome,
		RawConfig:         corruptRaw,
		ExpectStartupFail: true,
	})
	if ts.ExitCode() == 0 {
		t.Fatalf("expected non-zero exit code on corrupt config.json")
	}

	afterRaw, err := os.ReadFile(filepath.Join(goruHome, "config.json"))
	if err != nil {
		t.Fatalf("read config.json after failed startup: %v", err)
	}
	if string(afterRaw) != corruptRaw {
		t.Fatalf("corrupt config.json was overwritten on failed startup: got %q", string(afterRaw))
	}
}

func TestTier2_Server_ConfigFilePermissionsPreserved0600(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	status, _, raw := ts.DoJSON(t, http.MethodPatch, "/api/config/models", map[string]any{
		"model":          "primary",
		"context_window": 32768,
	})
	if status != http.StatusOK {
		t.Fatalf("PATCH /api/config/models failed: status=%d body=%s", status, string(raw))
	}
	info, err := os.Stat(filepath.Join(ts.GoruHome, "config.json"))
	if err != nil {
		t.Fatalf("stat config.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.json mode 0600 after atomic rewrite, got %o", info.Mode().Perm())
	}
}

func TestTier2_Server_PathTraversalStaticBlocked(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	paths := []string{
		"/../../go.mod",
		"/..%2F..%2Fgo.mod",
		"/..%2F..%2Fetc%2Fpasswd",
	}
	for _, p := range paths {
		_, _, body := ts.DoRequest(t, http.MethodGet, p, nil, "")
		text := string(body)
		if strings.Contains(text, "module goru") || strings.Contains(text, "root:x:0:0") {
			t.Fatalf("path traversal %s leaked host file contents", p)
		}
	}
}

func TestTier2_Models_PatchContextWindowRejectsInvalidInputs(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sBadJSON, _, bodyBadJSON := ts.DoRequest(t, http.MethodPatch, "/api/config/models", strings.NewReader("{bad"), "application/json")
	if sBadJSON != http.StatusBadRequest || strings.TrimSpace(string(bodyBadJSON)) == "" {
		t.Fatalf("expected 400 plain-text error for malformed JSON, got %d %q", sBadJSON, string(bodyBadJSON))
	}

	cases := []map[string]any{
		{"model": "", "context_window": 4096},
		{"model": "unknown-model", "context_window": 4096},
		{"model": "primary", "context_window": -5},
	}
	for _, payload := range cases {
		status, _, body := ts.DoJSON(t, http.MethodPatch, "/api/config/models", payload)
		if status != http.StatusBadRequest || strings.TrimSpace(string(body)) == "" {
			t.Fatalf("expected 400 for payload %+v, got %d %q", payload, status, string(body))
		}
	}
}

func TestTier2_Models_PatchContextWindowZeroResetsToDefault(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Models["primary"] = ModelConfigSpec{Provider: "mock", Model: "mock-primary", ContextWindow: 16384}
	ts := startServer(t, ServerOptions{Config: cfg})

	status, _, raw := ts.DoJSON(t, http.MethodPatch, "/api/config/models", map[string]any{
		"model":          "primary",
		"context_window": 0,
	})
	if status != http.StatusOK {
		t.Fatalf("PATCH reset context_window status=%d body=%s", status, string(raw))
	}
	var out ModelContextResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if out.ContextWindow != 128000 || !out.ContextWindowDefault {
		t.Fatalf("expected default 128000 (default=true), got %+v", out)
	}
}

func TestTier2_Models_AutoDiscoveryFailureDoesNotBreakConfig(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetModelsError(http.StatusInternalServerError, `{"error":"upstream models unavailable"}`)

	cfg := defaultMockConfig(mock.BaseURL())
	p := cfg.Providers["mock"]
	p.AutoDiscover = true
	cfg.Providers["mock"] = p

	ts := startServer(t, ServerOptions{Config: cfg})
	got, _ := ts.GetConfig(t, "?refresh=1")
	foundPrimary := false
	for _, m := range got.Models {
		if m.ID == "primary" {
			foundPrimary = true
		}
	}
	if !foundPrimary {
		t.Fatalf("expected static alias primary despite discovery 500, got %+v", got.Models)
	}
	if len(got.DiscoveryErrors) != 1 || got.DiscoveryErrors[0].Provider != "mock" || !strings.Contains(got.DiscoveryErrors[0].Error, "500") {
		t.Fatalf("expected the discovery failure to be reported for provider mock, got %+v", got.DiscoveryErrors)
	}
}

func TestTier2_Models_MissingEnvVarAPIKeySendsNoBearerAndNeverLeaks(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(mockTextResp("ok", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}))

	cfg := defaultMockConfig(mock.BaseURL())
	p := cfg.Providers["mock"]
	p.APIKey = "$GORU_E2E_UNSET_VAR_XYZ"
	cfg.Providers["mock"] = p

	ts := startServer(t, ServerOptions{Config: cfg})
	_, rawCfg := ts.GetConfig(t, "")
	assertNoSecretLeak(t, "GET /api/config", rawCfg, "GORU_E2E_UNSET_VAR_XYZ")

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "hello unset env")

	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 upstream request, got %d", len(reqs))
	}
	if reqs[0].AuthHeader != "" {
		t.Fatalf("expected empty Authorization header for unset env var, got %q", reqs[0].AuthHeader)
	}
}

func TestTier2_Models_LiteralAPIKeyNeverExposedAnywhere(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	literalVal := "goru-e2e-literal-val-5519"
	cfg := defaultMockConfig(mock.BaseURL())
	p := cfg.Providers["mock"]
	p.APIKey = literalVal
	cfg.Providers["mock"] = p

	ts := startServer(t, ServerOptions{Config: cfg})

	_, rawCfg := ts.GetConfig(t, "")
	assertNoSecretLeak(t, "GET /api/config", rawCfg, literalVal)

	_, _, rawPatch := ts.DoJSON(t, http.MethodPatch, "/api/config/models", map[string]any{
		"model":          "primary",
		"context_window": 64000,
	})
	assertNoSecretLeak(t, "PATCH /api/config/models", rawPatch, literalVal)

	sess, rawCreate := ts.CreateSession(t, "")
	assertNoSecretLeak(t, "POST /api/sessions", rawCreate, literalVal)

	_, rawDetail := ts.GetSession(t, sess.ID)
	assertNoSecretLeak(t, "GET /api/sessions/{id}", rawDetail, literalVal)

	_, _, rawErr := ts.DoJSON(t, http.MethodPost, "/api/sessions", map[string]string{"model": "does-not-exist"})
	assertNoSecretLeak(t, "400 error body", rawErr, literalVal)
}

func TestTier2_Models_InvalidCompactionModelFailsFastNoFallback(t *testing.T) {
	t.Parallel()
	mockPrimary := newMockOpenAI(t)
	mockBadCompactor := newMockOpenAI(t)

	badStartupCfg := defaultMockConfig(mockPrimary.BaseURL())
	badStartupCfg.Agent.Compaction.Model = "nonexistent/model"
	failedTS := startServer(t, ServerOptions{
		Config:            badStartupCfg,
		ExpectStartupFail: true,
	})
	if failedTS.ExitCode() == 0 {
		t.Fatalf("expected startup failure on unknown agent.compaction.model")
	}

	mockPrimary.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("SHOULD_NEVER_FALLBACK_TO_PRIMARY", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15})
		}
		return mockTextResp("primary reply "+strings.Repeat("p", 120), &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30})
	})
	mockBadCompactor.SetHandler(func(r RecordedChatRequest) MockResponse {
		return MockResponse{
			StatusCode: http.StatusInternalServerError,
			ErrorBody:  `{"error":{"message":"dedicated compactor unavailable"}}`,
		}
	})

	validCfg := defaultMockConfig(mockPrimary.BaseURL())
	validCfg.Providers["badcmp"] = ProviderConfigSpec{Type: "openai", BaseURL: mockBadCompactor.BaseURL()}
	validCfg.Models["broken-compactor"] = ModelConfigSpec{Provider: "badcmp", Model: "broken-m"}
	validCfg.Agent.Compaction.Model = "broken-compactor"
	validCfg.Agent.Compaction.KeepRecentTokens = 20

	ts := startServer(t, ServerOptions{Config: validCfg})

	badHotReload := *validCfg
	badHotReload.Agent.Compaction = &CompactionConfigSpec{
		Enabled:          validCfg.Agent.Compaction.Enabled,
		ReserveTokens:    validCfg.Agent.Compaction.ReserveTokens,
		KeepRecentTokens: validCfg.Agent.Compaction.KeepRecentTokens,
		Model:            "unknown/model",
	}
	ts.WriteConfigSpec(t, badHotReload)
	stillValid, _ := ts.GetConfig(t, "")
	if stillValid.DefaultModel != "primary" {
		t.Fatalf("expected hot-reload rejection to retain valid config, got %+v", stillValid)
	}

	sess, _ := ts.CreateSession(t, "primary")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("a", 150))
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 "+strings.Repeat("b", 150))

	status, _, compactBody := ts.DoJSON(t, http.MethodPost, "/api/sessions/"+sess.ID+"/compact", nil)
	if status < 400 {
		t.Fatalf("expected compaction failure when configured compaction model fails, got %d body=%s", status, string(compactBody))
	}
	if len(mockBadCompactor.Requests()) == 0 {
		t.Fatalf("expected compaction attempt routed to configured compaction provider")
	}
	for _, r := range mockPrimary.Requests() {
		if r.IsCompactionRequest() {
			t.Fatalf("compaction silently fell back to primary provider instead of failing fast")
		}
	}
}

func TestTier2_Sessions_UnknownIDReturns404AcrossAllRoutes(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	missingID := "deadbeef00001111"
	routes := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/sessions/" + missingID, nil},
		{http.MethodPatch, "/api/sessions/" + missingID, map[string]any{"title": "x"}},
		{http.MethodDelete, "/api/sessions/" + missingID, nil},
		{http.MethodPost, "/api/sessions/" + missingID + "/chat", map[string]string{"message": "hi"}},
		{http.MethodPost, "/api/sessions/" + missingID + "/compact", nil},
		{http.MethodPost, "/api/sessions/" + missingID + "/cancel", nil},
	}

	for _, rt := range routes {
		status, _, body := ts.DoJSON(t, rt.method, rt.path, rt.body)
		if status != http.StatusNotFound {
			t.Fatalf("%s %s expected 404, got %d body=%s", rt.method, rt.path, status, string(body))
		}
		if !strings.Contains(strings.ToLower(string(body)), "not found") {
			t.Fatalf("%s %s expected plain-text 'not found' message, got %q", rt.method, rt.path, string(body))
		}
	}
}

func TestTier2_Sessions_CreateWithInvalidModelOrMalformedJSONReturns400(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	s1, _, b1 := ts.DoJSON(t, http.MethodPost, "/api/sessions", map[string]string{"model": "missing-model"})
	if s1 != http.StatusBadRequest || strings.TrimSpace(string(b1)) == "" {
		t.Fatalf("expected 400 for invalid model, got %d %q", s1, string(b1))
	}
	s2, _, b2 := ts.DoRequest(t, http.MethodPost, "/api/sessions", strings.NewReader("{bad json"), "application/json")
	if s2 != http.StatusBadRequest || strings.TrimSpace(string(b2)) == "" {
		t.Fatalf("expected 400 for malformed JSON, got %d %q", s2, string(b2))
	}
}

func TestTier2_Sessions_PatchWithInvalidModelOrMalformedJSONReturns400(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "primary")
	_, _ = ts.PatchSession(t, sess.ID, map[string]any{"title": "Original"})

	s1, _, _ := ts.DoJSON(t, http.MethodPatch, "/api/sessions/"+sess.ID, map[string]any{
		"title": "Mutated",
		"model": "does-not-exist",
	})
	if s1 != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid patch model, got %d", s1)
	}

	s2, _, _ := ts.DoRequest(t, http.MethodPatch, "/api/sessions/"+sess.ID, strings.NewReader("{bad"), "application/json")
	if s2 != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed patch JSON, got %d", s2)
	}

	after, _ := ts.GetSession(t, sess.ID)
	if after.Title != "Original" || after.Model != "primary" {
		t.Fatalf("failed PATCH mutated session state: %+v", after)
	}
}

func TestTier2_Sessions_DeleteTwiceSecondReturns404(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	ts.DeleteSession(t, sess.ID)

	status, _, _ := ts.DoRequest(t, http.MethodDelete, "/api/sessions/"+sess.ID, nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 on second DELETE, got %d", status)
	}
}

func TestTier2_Sessions_PatchRacingADeleteReturns404(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	jsonlPath := filepath.Join(ts.GoruHome, "sessions", sess.ID+".jsonl")
	if err := os.Remove(jsonlPath); err != nil {
		t.Fatalf("remove the transcript while the session stays registered: %v", err)
	}

	status, _, body := ts.DoJSON(t, http.MethodPatch, "/api/sessions/"+sess.ID, map[string]any{"title": "Late rename"})
	if status != http.StatusNotFound || !strings.Contains(strings.ToLower(string(body)), "not found") {
		t.Fatalf("expected 404 for a patch whose transcript is gone, got %d body=%s", status, body)
	}
	if _, err := os.Stat(jsonlPath); !os.IsNotExist(err) {
		t.Fatalf("a rejected patch must not recreate the transcript, stat err=%v", err)
	}
}

func TestTier2_Sessions_AutoTitleTruncatesLongAndUnicodeMessage(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(mockTextResp("ok", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}))
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	longUnicode := strings.Repeat("한글테스트🚀", 18)
	inputRunes := utf8.RuneCountInString(longUnicode)
	if inputRunes <= 80 {
		t.Fatalf("test fixture must exceed 80 runes, got %d", inputRunes)
	}

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, longUnicode)

	detail, _ := ts.GetSession(t, sess.ID)
	if !utf8.ValidString(detail.Title) {
		t.Fatalf("auto-derived title is invalid UTF-8: %q", detail.Title)
	}
	if !strings.HasSuffix(detail.Title, "...") {
		t.Fatalf("expected truncated title suffix '...', got %q", detail.Title)
	}
	titleRunes := utf8.RuneCountInString(detail.Title)
	if titleRunes > 63 || titleRunes >= inputRunes {
		t.Fatalf("expected title <= 63 runes and strictly shorter than %d, got %d (%q)", inputRunes, titleRunes, detail.Title)
	}
}

func TestTier2_Sessions_ListEmptyReturnsJSONArrayAndIgnoresStrayFiles(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	list, raw := ts.ListSessions(t)
	if len(list) != 0 || strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("expected empty JSON array [], got %q", string(raw))
	}

	strayPath := filepath.Join(ts.GoruHome, "sessions", "notes.txt")
	if err := os.WriteFile(strayPath, []byte("not a session\n"), 0o600); err != nil {
		t.Fatalf("write stray file: %v", err)
	}

	ts2 := ts.Restart(t)
	list2, raw2 := ts2.ListSessions(t)
	if len(list2) != 0 || strings.TrimSpace(string(raw2)) != "[]" {
		t.Fatalf("expected stray file ignored after restart, got %q", string(raw2))
	}
}
