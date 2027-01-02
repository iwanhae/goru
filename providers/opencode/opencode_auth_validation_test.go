package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func deviceResponseBody(verificationURI, verificationComplete string, expiresIn, interval int) string {
	payload := map[string]any{
		"device_code": "device-1",
		"user_code":   "USER-1",
		"expires_in":  expiresIn,
		"interval":    interval,
	}
	if verificationURI != "" {
		payload["verification_uri"] = verificationURI
	}
	if verificationComplete != "" {
		payload["verification_uri_complete"] = verificationComplete
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func startServerWithBody(body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
}

func TestOpenCodeAuthVerificationURIValidation(t *testing.T) {
	cases := []struct {
		name       string
		uri        string
		complete   string
		valid      bool
		wantURI    string
		wantSuffix string
	}{
		{name: "javascript scheme", uri: "javascript:alert(1)", valid: false},
		{name: "data scheme", uri: "data:text/html,hi", valid: false},
		{name: "protocol relative", uri: "//evil.example/console", valid: false},
		{name: "different host", uri: "https://evil.example/console", valid: false},
		{name: "missing both", valid: false},
		{name: "valid relative", uri: "/console/device?x=1", valid: true, wantSuffix: "/console/device?x=1"},
		{name: "valid complete relative", complete: "/console/complete?c=1", valid: true, wantSuffix: "/console/complete?c=1"},
		{name: "valid absolute same host", valid: true, wantURI: "absolute"},
		{name: "http target on http base", uri: "/console/http-ok", valid: true, wantSuffix: "/console/http-ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var server *httptest.Server
			uri := tc.uri
			complete := tc.complete
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				body := deviceResponseBody(uri, complete, 600, 5)
				if tc.wantURI == "absolute" {
					payload := map[string]any{
						"device_code":      "device-1",
						"user_code":        "USER-1",
						"expires_in":       600,
						"interval":         5,
						"verification_uri": server.URL + "/console/absolute",
					}
					raw, _ := json.Marshal(payload)
					body = string(raw)
				}
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
			login, err := client.StartDeviceLogin(context.Background())
			if !tc.valid {
				if err == nil {
					t.Fatalf("expected error, got %+v", login)
				}
				var authErr *OpenCodeAuthError
				if !errors.As(err, &authErr) || authErr.Code != "malformed_response" {
					t.Fatalf("expected malformed response error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			if tc.wantURI == "absolute" {
				if login.VerificationURI != server.URL+"/console/absolute" {
					t.Fatalf("unexpected absolute URI: %+v", login)
				}
				return
			}
			got := login.VerificationURI
			if tc.complete != "" {
				got = login.VerificationURIComplete
			}
			if got != server.URL+tc.wantSuffix {
				t.Fatalf("resolved URI = %q, want %q", got, server.URL+tc.wantSuffix)
			}
		})
	}
}

func TestOpenCodeAuthVerificationURIRejectsHTTPForHTTPSBase(t *testing.T) {
	var tlsServer *httptest.Server
	tlsServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uri := "http://" + r.Host + "/console/device"
		if strings.Contains(r.URL.Path, "ok") {
			uri = tlsServer.URL + "/console/device"
		}
		_, _ = w.Write([]byte(deviceResponseBody(uri, "", 600, 5)))
	}))
	defer tlsServer.Close()
	client := &OpenCodeAuthClient{BaseURL: tlsServer.URL + "/bad", HTTPClient: tlsServer.Client()}
	if _, err := client.StartDeviceLogin(context.Background()); err == nil {
		t.Fatal("http URI on https base must be rejected")
	}
	client.BaseURL = tlsServer.URL + "/ok"
	login, err := client.StartDeviceLogin(context.Background())
	if err != nil {
		t.Fatalf("https same-host URI must be accepted: %v", err)
	}
	if login.VerificationURI != tlsServer.URL+"/console/device" {
		t.Fatalf("unexpected https URI: %+v", login)
	}
}

func TestOpenCodeAuthDeviceResponseValidationAndIntervalDefault(t *testing.T) {
	t.Run("expires_in must be positive", func(t *testing.T) {
		for _, body := range []string{
			deviceResponseBody("/console/device", "", 0, 5),
			deviceResponseBody("/console/device", "", -10, 5),
			`{"device_code":"d","user_code":"u","verification_uri":"/console/device","expires_in":0,"interval":5}`,
			`{bad json`,
		} {
			server := startServerWithBody(body)
			client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
			_, err := client.StartDeviceLogin(context.Background())
			server.Close()
			var authErr *OpenCodeAuthError
			if !errors.As(err, &authErr) || authErr.Code != "malformed_response" {
				t.Fatalf("body %q: expected malformed response error, got %v", body, err)
			}
		}
	})

	t.Run("interval defaults and preserves", func(t *testing.T) {
		for _, tc := range []struct {
			interval int
			want     int
		}{
			{interval: 0, want: 5},
			{interval: -3, want: 5},
			{interval: 1, want: 1},
			{interval: 12, want: 12},
		} {
			server := startServerWithBody(deviceResponseBody("/console/device", "", 600, tc.interval))
			client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
			login, err := client.StartDeviceLogin(context.Background())
			server.Close()
			if err != nil {
				t.Fatalf("interval %d: %v", tc.interval, err)
			}
			if login.Interval != tc.want {
				t.Fatalf("interval %d -> %d, want %d", tc.interval, login.Interval, tc.want)
			}
		}
	})

	t.Run("missing verification URIs", func(t *testing.T) {
		server := startServerWithBody(deviceResponseBody("", "", 600, 5))
		defer server.Close()
		client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
		if _, err := client.StartDeviceLogin(context.Background()); err == nil {
			t.Fatal("missing verification URIs must fail")
		} else {
			var authErr *OpenCodeAuthError
			if !errors.As(err, &authErr) || authErr.Code != "malformed_response" {
				t.Fatalf("unexpected error: %v", err)
			}
		}
	})
}

func tokenResponseServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func TestOpenCodeAuthTokenResponseValidation(t *testing.T) {
	invalidBodies := []string{
		`{"access_token":"a","refresh_token":"r","expires_in":0}`,
		`{"access_token":"a","refresh_token":"r","expires_in":-5}`,
		`{"access_token":"a","refresh_token":"r"}`,
		`{"refresh_token":"r","expires_in":3600}`,
		`{bad json`,
	}
	for _, body := range invalidBodies {
		server := tokenResponseServer(t, 200, body)
		client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
		_, err := client.PollDeviceToken(context.Background(), "device")
		server.Close()
		var authErr *OpenCodeAuthError
		if !errors.As(err, &authErr) || authErr.Code != "malformed_response" {
			t.Fatalf("poll body %q: expected malformed response, got %v", body, err)
		}
	}
	missingRefresh := `{"access_token":"a","expires_in":3600}`
	server := tokenResponseServer(t, 200, missingRefresh)
	client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
	if _, err := client.PollDeviceToken(context.Background(), "device"); err == nil {
		t.Fatal("device token without refresh_token must fail")
	} else {
		var authErr *OpenCodeAuthError
		if !errors.As(err, &authErr) || authErr.Code != "malformed_response" {
			t.Fatalf("unexpected missing refresh error: %v", err)
		}
	}
	server.Close()

	validBody := `{"access_token":"a","refresh_token":"r","token_type":"bearer","expires_in":3600}`
	server = tokenResponseServer(t, 200, validBody)
	client = &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
	if result, err := client.PollDeviceToken(context.Background(), "device"); err != nil || result.Token.AccessToken != "a" || result.Token.RefreshToken != "r" {
		t.Fatalf("valid poll result=%+v err=%v", result, err)
	}
	server.Close()

	server = tokenResponseServer(t, 200, `{"access_token":"a","expires_in":3600}`)
	client = &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
	token, err := client.RefreshToken(context.Background(), "supplied-refresh")
	if err != nil || token.AccessToken != "a" || token.RefreshToken != "supplied-refresh" {
		t.Fatalf("refresh fallback token=%+v err=%v", token, err)
	}
	server.Close()

	for _, body := range []string{
		`{"access_token":"a","refresh_token":"r","expires_in":0}`,
		`{"refresh_token":"r","expires_in":3600}`,
		`{"access_token":"a","refresh_token":"r"}`,
	} {
		server = tokenResponseServer(t, 200, body)
		client = &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
		_, err := client.RefreshToken(context.Background(), "supplied-refresh")
		server.Close()
		var authErr *OpenCodeAuthError
		if !errors.As(err, &authErr) || authErr.Code != "malformed_response" {
			t.Fatalf("refresh body %q: expected malformed response, got %v", body, err)
		}
	}
}

func TestOpenCodeAuthShortSecretRedaction(t *testing.T) {
	t.Run("device code", func(t *testing.T) {
		secret := "abc"
		server := tokenResponseServer(t, 500, fmt.Sprintf(`{"message":"rejected %s"}`, secret))
		defer server.Close()
		client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
		_, err := client.PollDeviceToken(context.Background(), secret)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("device error leaked short code: %v", err)
		}
	})
	t.Run("refresh token", func(t *testing.T) {
		secret := "xyz"
		server := tokenResponseServer(t, 400, fmt.Sprintf(`{"error":"invalid_grant","error_description":"rejected %s"}`, secret))
		defer server.Close()
		client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
		_, err := client.RefreshToken(context.Background(), secret)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("refresh error leaked short token: %v", err)
		}
	})
	t.Run("access token", func(t *testing.T) {
		secret := "abc"
		server := tokenResponseServer(t, 401, fmt.Sprintf(`{"message":"rejected %s"}`, secret))
		defer server.Close()
		client := &OpenCodeAuthClient{BaseURL: server.URL, HTTPClient: server.Client()}
		_, err := client.ListOrgs(context.Background(), secret)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("orgs error leaked short token: %v", err)
		}
	})
}
