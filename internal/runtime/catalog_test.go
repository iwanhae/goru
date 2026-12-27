package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestCachedModelsIgnoresEntriesFromAnotherGeneration(t *testing.T) {
	c := newModelCatalog(nil)
	c.now = func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	c.gen = 2
	c.discovered = map[string]discoveredCacheEntry{
		"p": {models: []string{"new-model"}, fetchedAt: c.now()},
	}
	if got, ok := c.cachedModels(1, "p"); ok || got != nil {
		t.Fatalf("a cache lookup for an older generation must miss, got %v ok=%v", got, ok)
	}
	got, ok := c.cachedModels(2, "p")
	if !ok || !slices.Equal(got, []string{"new-model"}) {
		t.Fatalf("a cache lookup for the current generation must hit, got %v ok=%v", got, ok)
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
