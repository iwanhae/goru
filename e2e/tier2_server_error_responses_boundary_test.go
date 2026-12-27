//go:build e2e

package e2e

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

var securityHeaderNames = []string{
	"Content-Security-Policy",
	"Content-Security-Policy-Report-Only",
	"X-Content-Type-Options",
	"X-Frame-Options",
	"Referrer-Policy",
	"Strict-Transport-Security",
	"Permissions-Policy",
	"Cross-Origin-Opener-Policy",
	"Cross-Origin-Resource-Policy",
	"Cross-Origin-Embedder-Policy",
	"Access-Control-Allow-Origin",
}

func TestTier2_Server_ErrorResponsesCarryNoSecurityHeaders(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	started := make(chan struct{})
	mock.Enqueue(MockResponse{ContentChunks: []string{"partial"}, StartedCh: started, BlockUntilCanceled: true})
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stream := StartChatStreamAsync(ctx, ts, sess.ID, "keep the session busy")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for the in-flight stream to start")
	}

	probes := []struct {
		name        string
		method      string
		path        string
		body        string
		contentType string
		status      int
		message     string
	}{
		{name: "400 malformed json", method: http.MethodPost, path: "/api/sessions", body: "{bad", contentType: "application/json", status: http.StatusBadRequest, message: "invalid JSON body\n"},
		{name: "400 trailing data", method: http.MethodPost, path: "/api/sessions", body: `{"model":"primary"} trailing`, contentType: "application/json", status: http.StatusBadRequest, message: "unexpected data after the JSON body\n"},
		{name: "404 unknown session id", method: http.MethodGet, path: "/api/sessions/deadbeef00001111", status: http.StatusNotFound, message: "session not found: \"deadbeef00001111\"\n"},
		{name: "404 unknown api path", method: http.MethodPost, path: "/api/nonexistent", status: http.StatusNotFound, message: "404 page not found\n"},
		{name: "404 missing asset", method: http.MethodGet, path: "/assets/does-not-exist.js", status: http.StatusNotFound, message: "404 page not found\n"},
		{name: "405 method not allowed", method: http.MethodPost, path: "/", status: http.StatusMethodNotAllowed, message: "method not allowed\n"},
		{name: "409 session running", method: http.MethodPost, path: "/api/sessions/" + sess.ID + "/chat", body: `{"message":"hi"}`, contentType: "application/json", status: http.StatusConflict, message: "session is already running: \"" + sess.ID + "\"\n"},
		{name: "413 oversized body", method: http.MethodPost, path: "/api/sessions", body: `{"model":"` + strings.Repeat("m", 2<<20) + `"}`, contentType: "application/json", status: http.StatusRequestEntityTooLarge, message: "request body exceeds 1 MiB\n"},
	}
	for _, tc := range probes {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		status, headers, raw := ts.DoRequest(t, tc.method, tc.path, body, tc.contentType)
		assertPlainErrorResponse(t, tc.name, status, headers, raw, tc.status, tc.message)
	}

	ts.CancelSession(t, sess.ID)
	select {
	case <-stream.Done:
	case <-time.After(10 * time.Second):
		t.Fatal("the in-flight stream did not finish after the cancel")
	}
}

func assertPlainErrorResponse(t *testing.T, label string, status int, headers http.Header, body []byte, wantStatus int, wantMessage string) {
	t.Helper()
	if status != wantStatus || string(body) != wantMessage {
		t.Errorf("%s: expected %d %q, got %d %q", label, wantStatus, wantMessage, status, body)
	}
	if got := headers.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("%s: expected Content-Type text/plain; charset=utf-8, got %q", label, got)
	}
	for _, header := range securityHeaderNames {
		if got := headers.Values(header); len(got) > 0 {
			t.Errorf("%s: must not set %s, got %q", label, header, got)
		}
	}
}
