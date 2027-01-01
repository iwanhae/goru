package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHostPolicyAllowsConfiguredBindingAndBlocksRebinding(t *testing.T) {
	cases := []struct {
		name       string
		listenAddr string
		host       string
		want       bool
	}{
		{name: "loopback localhost", listenAddr: "127.0.0.1:8080", host: "localhost:8080", want: true},
		{name: "loopback 127", listenAddr: "127.0.0.1:8080", host: "127.0.0.1:8080", want: true},
		{name: "loopback 127 subset", listenAddr: "127.0.0.1:8080", host: "127.9.8.7:8080", want: true},
		{name: "loopback ipv6", listenAddr: "127.0.0.1:8080", host: "[::1]:8080", want: true},
		{name: "loopback configured ipv6", listenAddr: "[::1]:8080", host: "[::1]:8080", want: true},
		{name: "loopback wrong port", listenAddr: "127.0.0.1:8080", host: "127.0.0.1:8081", want: false},
		{name: "loopback missing port", listenAddr: "127.0.0.1:8080", host: "127.0.0.1", want: false},
		{name: "loopback attacker", listenAddr: "127.0.0.1:8080", host: "attacker.example:8080", want: false},
		{name: "loopback lookalike", listenAddr: "127.0.0.1:8080", host: "127.0.0.1.evil.example:8080", want: false},
		{name: "specific configured host", listenAddr: "192.168.1.5:9000", host: "192.168.1.5:9000", want: true},
		{name: "specific hostname case", listenAddr: "Workstation.Local:9000", host: "workstation.local:9000", want: true},
		{name: "specific rejects loopback", listenAddr: "192.168.1.5:9000", host: "127.0.0.1:9000", want: false},
		{name: "specific rejects other ip", listenAddr: "192.168.1.5:9000", host: "192.168.1.6:9000", want: false},
		{name: "specific rejects wrong port", listenAddr: "192.168.1.5:9000", host: "192.168.1.5:9001", want: false},
		{name: "wildcard allows lan ip", listenAddr: "0.0.0.0:8080", host: "192.168.0.10:8080", want: true},
		{name: "wildcard allows lan name", listenAddr: "0.0.0.0:8080", host: "goru.lan:8080", want: true},
		{name: "wildcard empty host bind allows lan", listenAddr: ":8080", host: "192.168.0.10:8080", want: true},
		{name: "wildcard ipv6 allows lan", listenAddr: "[::]:8080", host: "192.168.0.10:8080", want: true},
		{name: "wildcard rejects wrong port", listenAddr: "0.0.0.0:8080", host: "192.168.0.10:9999", want: false},
		{name: "wildcard rejects missing port", listenAddr: "0.0.0.0:8080", host: "192.168.0.10", want: false},
		{name: "empty host rejected", listenAddr: "127.0.0.1:8080", host: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := parseHostPolicy(tc.listenAddr)
			if err != nil {
				t.Fatalf("parseHostPolicy(%q): %v", tc.listenAddr, err)
			}
			if got := policy.allows(tc.host); got != tc.want {
				t.Fatalf("allows(%q) with listen addr %q = %v, want %v", tc.host, tc.listenAddr, got, tc.want)
			}
		})
	}
	if _, err := New(&fakeService{}, "not-an-address"); err == nil {
		t.Fatal("invalid listen address must fail server construction")
	}
}

func TestMissingHostIsRejectedBeforeRouting(t *testing.T) {
	handler, err := New(&fakeService{}, "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:8080/api/sessions", nil)
	req.Host = ""
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("missing Host expected 421 plain error, got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestStateChangingAPIRoutesRequireJSONContentType(t *testing.T) {
	svc := &fakeService{}
	ts := newTestServer(t, svc)
	routes := []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodPost, path: "/api/sessions"},
		{method: http.MethodDelete, path: "/api/sessions/abc"},
		{method: http.MethodPost, path: "/api/sessions/abc/cancel"},
		{method: http.MethodPost, path: "/api/sessions/abc/chat", body: `{"message":"hi"}`},
		{method: http.MethodPost, path: "/api/sessions/abc/compact"},
		{method: http.MethodPatch, path: "/api/sessions/abc", body: `{"title":"t"}`},
		{method: http.MethodDelete, path: "/api/settings/providers/p?base_revision=1"},
		{method: http.MethodDelete, path: "/api/settings/providers/p/oauth?base_revision=1"},
		{method: http.MethodDelete, path: "/api/settings/providers/p/oauth/device/login-1"},
		{method: http.MethodPost, path: "/api/settings/providers/p/oauth/device"},
		{method: http.MethodPost, path: "/api/settings/providers/p/discover"},
		{method: http.MethodPatch, path: "/api/settings/agent?base_revision=1", body: `{}`},
		{method: http.MethodPut, path: "/api/sessions/abc", body: `{}`},
	}
	for _, route := range routes {
		for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded; charset=utf-8"} {
			req, err := http.NewRequestWithContext(context.Background(), route.method, ts.URL+route.path, strings.NewReader(route.body))
			if err != nil {
				t.Fatalf("build request: %v", err)
			}
			if contentType != "" {
				req.Header.Set("Content-Type", contentType)
			}
			resp := executeRequest(t, ts, req)
			if resp.Status != http.StatusUnsupportedMediaType {
				t.Errorf("%s %s with Content-Type %q: expected 415, got %d %q", route.method, route.path, contentType, resp.Status, resp.Body)
			}
		}
	}
	if got := svc.callCount(); got != 0 {
		t.Fatalf("requests without JSON content type must not reach the service, got %d calls", got)
	}

	accepted := []struct {
		method      string
		path        string
		contentType string
		status      int
	}{
		{method: http.MethodPost, path: "/api/sessions", contentType: "application/json", status: http.StatusCreated},
		{method: http.MethodDelete, path: "/api/sessions/abc", contentType: "application/json; charset=utf-8", status: http.StatusNoContent},
		{method: http.MethodPost, path: "/api/sessions/abc/cancel", contentType: "application/json", status: http.StatusOK},
	}
	for _, tc := range accepted {
		req, err := http.NewRequestWithContext(context.Background(), tc.method, ts.URL+tc.path, nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		req.Header.Set("Content-Type", tc.contentType)
		resp := executeRequest(t, ts, req)
		if resp.Status != tc.status {
			t.Errorf("%s %s with %q: expected %d, got %d %q", tc.method, tc.path, tc.contentType, tc.status, resp.Status, resp.Body)
		}
	}
}
