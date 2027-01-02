package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func newAuthTestClient(server *httptest.Server) *OpenCodeAuthClient {
	return &OpenCodeAuthClient{
		BaseURL:    server.URL,
		HTTPClient: server.Client(),
		ClientID:   "test-client",
	}
}

func TestOpenCodeAuthStartDeviceLoginResolvesRelativeURIs(t *testing.T) {
	var mu sync.Mutex
	var gotPath, gotClientID, gotContentType, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotPath = r.URL.Path
		gotClientID = r.Header.Get("Client-Id")
		gotContentType = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code":               "device-1",
			"user_code":                 "CODE-1",
			"verification_uri":          "/console/device?user_code=CODE-1",
			"verification_uri_complete": "/console/device?complete=1",
			"expires_in":                600,
			"interval":                  5,
		})
	}))
	defer server.Close()
	client := newAuthTestClient(server)
	login, err := client.StartDeviceLogin(context.Background())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if gotPath != "/console/auth/device/code" || gotClientID != "test-client" || !strings.Contains(gotContentType, "application/json") {
		t.Fatalf("unexpected request: path=%q client=%q content-type=%q", gotPath, gotClientID, gotContentType)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil || payload["client_id"] != "test-client" {
		t.Fatalf("unexpected body %q err=%v", gotBody, err)
	}
	if login.DeviceCode != "device-1" || login.UserCode != "CODE-1" || login.ExpiresIn != 600 || login.Interval != 5 {
		t.Fatalf("unexpected login: %+v", login)
	}
	if login.VerificationURI != server.URL+"/console/device?user_code=CODE-1" || login.VerificationURIComplete != server.URL+"/console/device?complete=1" {
		t.Fatalf("unexpected verification URIs: %+v", login)
	}
}

func TestOpenCodeAuthPollDeviceTokenFlows(t *testing.T) {
	deviceCode := "secret-device-code-123"
	cases := []struct {
		name       string
		status     int
		body       string
		pending    bool
		slowDown   bool
		sentinel   error
		wantResult bool
		wantCode   string
	}{
		{name: "pending", status: 400, body: `{"error":"authorization_pending"}`, pending: true},
		{name: "slow down", status: 400, body: `{"error":"slow_down"}`, slowDown: true},
		{name: "denied", status: 400, body: `{"error":{"code":"access_denied","message":"user said no"}}`, sentinel: ErrOAuthAccessDenied, wantCode: "access_denied"},
		{name: "expired", status: 400, body: `{"error":"expired_token","error_description":"expired ` + deviceCode + `"}`, sentinel: ErrOAuthExpired, wantCode: "expired_token"},
		{name: "success", status: 200, body: `{"access_token":"access-1","refresh_token":"refresh-1","token_type":"bearer","expires_in":3600}`, wantResult: true},
		{name: "redacted server error", status: 500, body: `{"message":"failed for ` + deviceCode + `"}`, wantCode: ""},
		{name: "rate limited", status: 429, body: `{"error":"slow_down"}`, sentinel: ErrOAuthRateLimited, wantCode: "rate_limited"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var gotGrant, gotDevice, gotClient, gotContentType, gotPath string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]string
				_ = json.NewDecoder(r.Body).Decode(&payload)
				mu.Lock()
				gotGrant = payload["grant_type"]
				gotDevice = payload["device_code"]
				gotClient = payload["client_id"]
				gotContentType = r.Header.Get("Content-Type")
				gotPath = r.URL.Path
				mu.Unlock()
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			client := newAuthTestClient(server)
			result, err := client.PollDeviceToken(context.Background(), deviceCode)
			if gotPath != "/console/auth/device/token" || gotGrant != openCodeDeviceGrantType || gotDevice != deviceCode || gotClient != "test-client" || !strings.Contains(gotContentType, "application/json") {
				t.Fatalf("unexpected request: path=%q grant=%q device=%q client=%q content-type=%q", gotPath, gotGrant, gotDevice, gotClient, gotContentType)
			}
			if tc.sentinel != nil {
				if !errors.Is(err, tc.sentinel) {
					t.Fatalf("want sentinel %v, got %v", tc.sentinel, err)
				}
				var authErr *OpenCodeAuthError
				if !errors.As(err, &authErr) || authErr.StatusCode != tc.status || authErr.Code != tc.wantCode {
					t.Fatalf("unexpected auth error: %+v", err)
				}
				if strings.Contains(err.Error(), deviceCode) {
					t.Fatalf("error leaked device code: %v", err)
				}
				return
			}
			if tc.pending || tc.slowDown {
				if err != nil || result.Pending != tc.pending || result.SlowDown != tc.slowDown {
					t.Fatalf("unexpected poll result: %+v err=%v", result, err)
				}
				return
			}
			if tc.wantResult {
				if err != nil {
					t.Fatalf("poll: %v", err)
				}
				if result.Token.AccessToken != "access-1" || result.Token.RefreshToken != "refresh-1" || result.Token.ExpiresIn != 3600 {
					t.Fatalf("unexpected token: %+v", result.Token)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error")
			}
			var authErr *OpenCodeAuthError
			if !errors.As(err, &authErr) || authErr.StatusCode != tc.status {
				t.Fatalf("unexpected error type: %v", err)
			}
			if strings.Contains(err.Error(), deviceCode) {
				t.Fatalf("error leaked device code: %v", err)
			}
		})
	}
}

func TestOpenCodeAuthRefreshToken(t *testing.T) {
	var mu sync.Mutex
	var gotGrant, gotRefresh, gotClient string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		gotGrant = payload["grant_type"]
		gotRefresh = payload["refresh_token"]
		gotClient = payload["client_id"]
		mu.Unlock()
		if payload["refresh_token"] == "bad-refresh" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"bad-refresh rejected"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "new-access",
			"refresh_token": "new-refresh",
			"token_type":    "bearer",
			"expires_in":    7200,
		})
	}))
	defer server.Close()
	client := newAuthTestClient(server)
	token, err := client.RefreshToken(context.Background(), "old-refresh")
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if gotGrant != "refresh_token" || gotRefresh != "old-refresh" || gotClient != "test-client" {
		t.Fatalf("unexpected refresh request: grant=%q refresh=%q client=%q", gotGrant, gotRefresh, gotClient)
	}
	if token.AccessToken != "new-access" || token.RefreshToken != "new-refresh" || token.ExpiresIn != 7200 {
		t.Fatalf("unexpected token: %+v", token)
	}
	_, err = client.RefreshToken(context.Background(), "bad-refresh")
	if err == nil {
		t.Fatal("expected refresh error")
	}
	var authErr *OpenCodeAuthError
	if !errors.As(err, &authErr) || authErr.StatusCode != http.StatusBadRequest || authErr.Code != "invalid_grant" {
		t.Fatalf("unexpected refresh error: %v", err)
	}
	if strings.Contains(err.Error(), "bad-refresh") {
		t.Fatalf("refresh error leaked token: %v", err)
	}
}

func TestOpenCodeAuthListOrgs(t *testing.T) {
	var mu sync.Mutex
	var gotAuth, gotAccept, gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotPath = r.URL.Path
		mu.Unlock()
		if r.Header.Get("Authorization") == "Bearer bad-access" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"token bad-access rejected"}`))
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "org-1", "name": "One", "blocked": false},
			{"id": "org-2", "name": "Two", "blocked": true},
		})
	}))
	defer server.Close()
	client := newAuthTestClient(server)
	orgs, err := client.ListOrgs(context.Background(), "good-access")
	if err != nil {
		t.Fatalf("list orgs: %v", err)
	}
	if gotPath != "/console/api/orgs" || gotAuth != "Bearer good-access" || !strings.Contains(gotAccept, "application/json") {
		t.Fatalf("unexpected request: path=%q auth=%q accept=%q", gotPath, gotAuth, gotAccept)
	}
	if len(orgs) != 2 || orgs[0].ID != "org-1" || orgs[0].Name != "One" || !orgs[1].Blocked {
		t.Fatalf("unexpected orgs: %+v", orgs)
	}
	_, err = client.ListOrgs(context.Background(), "bad-access")
	if err == nil {
		t.Fatal("expected list orgs error")
	}
	var authErr *OpenCodeAuthError
	if !errors.As(err, &authErr) || authErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unexpected list orgs error: %v", err)
	}
	if strings.Contains(err.Error(), "bad-access") {
		t.Fatalf("list orgs error leaked access token: %v", err)
	}
}

func TestOpenCodeAuthClientDefaults(t *testing.T) {
	client := NewOpenCodeAuthClient()
	if client.BaseURL != "https://opencode.ai" || client.ClientID != "opencode-cli" || client.HTTPClient == nil || client.HTTPClient.Timeout != 30*time.Second {
		t.Fatalf("unexpected defaults: %+v", client)
	}
}
