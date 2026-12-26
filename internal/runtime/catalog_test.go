package runtime

import (
	"bytes"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"testing"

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
	const token = "sk-live-0123456789"
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "https://api.example.com/" + token + "/v1", AutoDiscover: true}
	p := &scriptedProvider{listErr: errors.New("upstream 503")}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": p})
	logs := captureLog(t)

	if snapshot := h.mustConfig(t, false); len(snapshot.DiscoveryErrors) != 1 {
		t.Fatalf("expected the discovery failure to be reported: %+v", snapshot.DiscoveryErrors)
	}
	out := logs.String()
	if strings.Contains(out, token) {
		t.Fatalf("the base URL path reached the log: %q", out)
	}
	if !strings.Contains(out, `provider "p" (https://api.example.com): upstream 503`) {
		t.Fatalf("expected the warning to name only the endpoint origin: %q", out)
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
