package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
)

type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *logCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *logCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func captureLog(t *testing.T) *logCapture {
	t.Helper()
	capture := &logCapture{}
	log.SetOutput(capture)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return capture
}

func TestDiscoveryFailureLogOmitsTheBaseURLPath(t *testing.T) {
	const pathMarker = "path-marker-0123456789"
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "https://api.example.com/" + pathMarker + "/v1", AutoDiscover: true}
	p := &scriptedProvider{listErr: errors.New("upstream 503")}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": p})
	logs := captureLog(t)

	if snapshot := h.mustConfig(t, false); len(snapshot.DiscoveryErrors) != 1 {
		t.Fatalf("expected the discovery failure to be reported: %+v", snapshot.DiscoveryErrors)
	}
	out := logs.String()
	if strings.Contains(out, pathMarker) {
		t.Fatalf("the base URL path reached the log: %q", out)
	}
	if !strings.Contains(out, `provider "p" (https://api.example.com): upstream 503`) {
		t.Fatalf("expected the warning to name only the endpoint origin: %q", out)
	}
}

func TestDiscoveryFailureSanitizesURLInLogAndDTO(t *testing.T) {
	const pathMarker = "path-marker-0123456789"
	const baseURL = "https://api.example.com/" + pathMarker + "/v1"
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: baseURL, AutoDiscover: true}
	urlErr := &url.Error{Op: "Get", URL: baseURL + "/models", Err: errors.New("dial tcp: connection refused")}
	p := &scriptedProvider{listErr: fmt.Errorf("openai provider: list models failed: %w", urlErr)}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": p})
	logs := captureLog(t)

	snapshot := h.mustConfig(t, false)
	if len(snapshot.DiscoveryErrors) != 1 {
		t.Fatalf("expected the discovery failure to be reported: %+v", snapshot.DiscoveryErrors)
	}
	dtoError := snapshot.DiscoveryErrors[0].Error
	if strings.Contains(dtoError, pathMarker) {
		t.Fatalf("the base URL path reached discovery_errors: %q", dtoError)
	}
	if !strings.Contains(dtoError, "https://api.example.com") || !strings.Contains(dtoError, "dial tcp: connection refused") {
		t.Fatalf("expected the sanitized DTO error to keep the origin and cause: %q", dtoError)
	}
	out := logs.String()
	if strings.Contains(out, pathMarker) {
		t.Fatalf("the base URL path reached the log: %q", out)
	}
	if !strings.Contains(out, `provider "p" (https://api.example.com):`) {
		t.Fatalf("expected the log to name only the endpoint origin: %q", out)
	}
}

func TestWarnInsecureProviderLogsOnlyTheEndpointOrigin(t *testing.T) {
	logs := captureLog(t)
	const secret = "hunter2"
	warnInsecureProvider("p", "http://user:"+secret+"@10.0.0.5:8080/"+secret+"/v1", "key")
	out := logs.String()
	if strings.Contains(out, secret) {
		t.Fatalf("the warning leaked credentials or the base URL path: %q", out)
	}
	if !strings.Contains(out, "cleartext to http://10.0.0.5:8080;") {
		t.Fatalf("expected the warning to name only the endpoint origin: %q", out)
	}

	for _, baseURL := range []string{"https://10.0.0.5/v1", "http://localhost:11434/v1"} {
		warnInsecureProvider("quiet", baseURL, "key")
	}
	warnInsecureProvider("nokey", "http://10.0.0.5/v1", "")
	if after := logs.String(); strings.Contains(after, "quiet") || strings.Contains(after, "nokey") {
		t.Fatalf("no warning expected for https, loopback, or keyless providers: %q", after)
	}
}

func TestConfigSnapshotDoesNotExposeProviderSecrets(t *testing.T) {
	const snapshotValue = "snapshot-marker-123"
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "http://p/v1", APIKey: snapshotValue}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	raw, err := json.Marshal(h.mustConfig(t, false))
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if strings.Contains(string(raw), snapshotValue) || strings.Contains(fmt.Sprintf("%+v", h.mustConfig(t, false)), snapshotValue) {
		t.Fatalf("config snapshot exposed the provider API key: %s", raw)
	}
}

func TestDiscoveredContextWindowIsUsedByRunsAndSurvivesDiscoveryFailure(t *testing.T) {
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: store.ProviderTypeOpenAI, BaseURL: "http://p/v1", AutoDiscover: true}
	cfg.Models = map[string]store.ModelConfig{
		"alias": {Provider: "p", Model: "m1"},
	}
	cfg.Agent.DefaultModel = "p/m1"
	p := &scriptedProvider{models: []llm.ModelInfo{{ID: "m1", Name: "Model One", ContextWindow: 1000000}}}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": p})
	now := time.Now()
	h.rt.catalog.now = func() time.Time { return now }
	p.setQueue(textReply("ok", llm.Usage{TotalTokens: 5}))

	beforeDiscovery := h.createSession(t, "p/m1")
	if beforeDiscovery.ContextWindow != store.DefaultContextWindow || !beforeDiscovery.ContextWindowDefault {
		t.Fatalf("expected the default sentinel before discovery, got %+v", beforeDiscovery)
	}
	snapshot := h.mustConfig(t, false)
	discovered := findOption(snapshot, "p/m1")
	if discovered == nil || discovered.Name != "Model One (p)" || discovered.ContextWindow != 1000000 || discovered.ContextWindowDefault || !discovered.Discovered {
		t.Fatalf("unexpected discovered model option: %+v", discovered)
	}
	aliasOption := findOption(snapshot, "alias")
	if aliasOption == nil || aliasOption.ContextWindow != 1000000 || aliasOption.ContextWindowDefault {
		t.Fatalf("alias must use the first-discovery context metadata in the same snapshot, got %+v", aliasOption)
	}
	detail := h.createSession(t, "p/m1")
	if detail.ContextWindow != 1000000 || detail.ContextWindowDefault {
		t.Fatalf("expected session to use discovered context window, got %+v", detail)
	}
	events := h.chat(t, detail.ID, "hello")
	var usage *Event
	for i := range events {
		if events[i].Type == agent.EventUsage {
			usage = &events[i]
		}
	}
	if usage == nil || usage.ContextWindow != 1000000 || usage.ContextWindowDefault {
		t.Fatalf("expected the run to resolve the discovered context window, got %+v", usage)
	}

	now = now.Add(modelDiscoverTTL)
	p.listErr = errors.New("upstream 503")
	failed := h.mustConfig(t, false)
	if len(failed.DiscoveryErrors) != 1 {
		t.Fatalf("expected a discovery error, got %+v", failed.DiscoveryErrors)
	}
	stored, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session after discovery failure: %v", err)
	}
	if stored.ContextWindow != 1000000 || stored.ContextWindowDefault {
		t.Fatalf("last-known context window must survive a discovery failure, got %+v", stored)
	}

	rotated := cfg
	rotated.Providers = maps.Clone(cfg.Providers)
	providerCfg := rotated.Providers["p"]
	providerCfg.APIKey = "rotated-key"
	providerCfg.HeaderTimeoutSec = 30
	providerCfg.BaseURL = "http://p/v1/"
	rotated.Providers["p"] = providerCfg
	raw, err := json.Marshal(rotated)
	if err != nil {
		t.Fatalf("marshal rotated config: %v", err)
	}
	if err := os.WriteFile(h.st.ConfigPath(), raw, 0o600); err != nil {
		t.Fatalf("write rotated config: %v", err)
	}
	stored, err = h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session after credential rotation: %v", err)
	}
	if stored.ContextWindow != 1000000 || stored.ContextWindowDefault {
		t.Fatalf("last-known context window must survive credential or timeout rotation, got %+v", stored)
	}
	restarted := h.restart(t)
	afterRestart, err := restarted.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatalf("get session after restart: %v", err)
	}
	if afterRestart.ContextWindow != store.DefaultContextWindow || !afterRestart.ContextWindowDefault {
		t.Fatalf("the discovered metadata cache must not persist across restart, got %+v", afterRestart)
	}
}

func TestPublicBaseURLKeepsOnlySchemeAndHost(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com:8443/private/v1?ref=1#frag": "https://api.example.com:8443",
		"  http://user:x@10.0.0.5/v1  ":                      "http://10.0.0.5",
		"::not a url":                                        "",
		"mailto:someone@example.com":                         "",
	}
	for raw, want := range cases {
		if got := publicBaseURL(raw); got != want {
			t.Errorf("publicBaseURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
