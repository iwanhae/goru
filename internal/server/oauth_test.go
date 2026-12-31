package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"goru/internal/runtime"
)

func TestSettingsOAuthRoutes(t *testing.T) {
	svc := &fakeService{
		settings: runtime.SettingsSnapshot{Revision: 4},
		oauthStart: runtime.OAuthLoginStart{
			LoginID:                 "login-1",
			UserCode:                "CODE-1",
			VerificationURI:         "https://opencode.ai/console/device",
			VerificationURIComplete: "https://opencode.ai/console/device?complete=1",
			ExpiresIn:               600,
			Interval:                5,
		},
		oauthStatus: runtime.OAuthLoginStatus{
			Status: "choose_org",
			Orgs:   []runtime.OAuthOrg{{ID: "org-1", Name: "One"}},
		},
	}
	ts := newTestServer(t, svc)

	resp := doRequest(t, ts, http.MethodPost, "/api/settings/providers/go/oauth/device", "")
	if resp.Status != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("start status=%d headers=%v body=%s", resp.Status, resp.Header, resp.Body)
	}
	var start runtime.OAuthLoginStart
	if err := json.Unmarshal([]byte(resp.Body), &start); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	if start.LoginID != "login-1" || start.UserCode != "CODE-1" || start.ExpiresIn != 600 || start.Interval != 5 {
		t.Fatalf("unexpected start: %+v", start)
	}
	if last := svc.lastCall(); last.path != "startProviderOAuth" || last.name != "go" {
		t.Fatalf("unexpected start call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodGet, "/api/settings/providers/go/oauth/device/login-1", "")
	if resp.Status != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("poll status=%d headers=%v body=%s", resp.Status, resp.Header, resp.Body)
	}
	var status runtime.OAuthLoginStatus
	if err := json.Unmarshal([]byte(resp.Body), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.Status != "choose_org" || len(status.Orgs) != 1 || status.Orgs[0].ID != "org-1" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if last := svc.lastCall(); last.path != "pollProviderOAuth" || last.name != "go" || last.loginID != "login-1" {
		t.Fatalf("unexpected poll call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/settings/providers/go/oauth/device/login-1/org", `{"org_id":"org-1","base_revision":"bad"}`)
	if resp.Status != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("select status=%d headers=%v body=%s", resp.Status, resp.Header, resp.Body)
	}
	var snapshot runtime.SettingsSnapshot
	if err := json.Unmarshal([]byte(resp.Body), &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if snapshot.Revision != 4 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	if last := svc.lastCall(); last.path != "selectProviderOAuthOrg" || last.name != "go" || last.loginID != "login-1" || last.orgID != "org-1" {
		t.Fatalf("unexpected select call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodDelete, "/api/settings/providers/go/oauth/device/login-1", "")
	if resp.Status != http.StatusNoContent || resp.Body != "" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("cancel status=%d headers=%v body=%q", resp.Status, resp.Header, resp.Body)
	}
	if last := svc.lastCall(); last.path != "cancelProviderOAuth" || last.name != "go" || last.loginID != "login-1" {
		t.Fatalf("unexpected cancel call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodDelete, "/api/settings/providers/go/oauth?base_revision=4", "")
	if resp.Status != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("signout status=%d headers=%v body=%s", resp.Status, resp.Header, resp.Body)
	}
	if last := svc.lastCall(); last.path != "signOutProviderOAuth" || last.name != "go" || last.baseRevision != 4 {
		t.Fatalf("unexpected signout call: %+v", last)
	}
}

func TestSettingsOAuthEncodedNamesAndMethodMatching(t *testing.T) {
	svc := &fakeService{settings: runtime.SettingsSnapshot{Revision: 1}}
	ts := newTestServer(t, svc)
	encoded := "legacy%20provider%2Fdyn%25%3F%23"
	want := "legacy provider/dyn%?#"
	resp := doRequest(t, ts, http.MethodPost, "/api/settings/providers/"+encoded+"/oauth/device", "")
	if resp.Status != http.StatusOK {
		t.Fatalf("start status=%d body=%s", resp.Status, resp.Body)
	}
	if last := svc.lastCall(); last.name != want {
		t.Fatalf("decoded name = %q, want %q", last.name, want)
	}
	resp = doRequest(t, ts, http.MethodGet, "/api/settings/providers/"+encoded+"/oauth/device/l1", "")
	if resp.Status != http.StatusOK {
		t.Fatalf("poll status=%d body=%s", resp.Status, resp.Body)
	}
	if last := svc.lastCall(); last.name != want || last.loginID != "l1" {
		t.Fatalf("unexpected poll call: %+v", last)
	}
	resp = doRequest(t, ts, http.MethodPost, "/api/settings/providers/"+encoded+"/oauth/device/l1/org", `{"org_id":"o1"}`)
	if resp.Status != http.StatusOK {
		t.Fatalf("select status=%d body=%s", resp.Status, resp.Body)
	}
	if last := svc.lastCall(); last.name != want || last.loginID != "l1" || last.orgID != "o1" {
		t.Fatalf("unexpected select call: %+v", last)
	}
	resp = doRequest(t, ts, http.MethodDelete, "/api/settings/providers/"+encoded+"/oauth/device/l1", "")
	if resp.Status != http.StatusNoContent {
		t.Fatalf("cancel status=%d body=%s", resp.Status, resp.Body)
	}
	if last := svc.lastCall(); last.name != want || last.loginID != "l1" {
		t.Fatalf("unexpected cancel call: %+v", last)
	}
	resp = doRequest(t, ts, http.MethodDelete, "/api/settings/providers/"+encoded+"/oauth?base_revision=7", "")
	if resp.Status != http.StatusOK {
		t.Fatalf("signout status=%d body=%s", resp.Status, resp.Body)
	}
	if last := svc.lastCall(); last.name != want || last.baseRevision != 7 {
		t.Fatalf("unexpected signout call: %+v", last)
	}
	before := svc.callCount()
	resp = doRequest(t, ts, http.MethodGet, "/api/settings/providers/go/oauth/device", "")
	if resp.Status != http.StatusNotFound && resp.Status != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported method status=%d body=%s", resp.Status, resp.Body)
	}
	if svc.callCount() != before {
		t.Fatalf("unsupported method called service %d times", svc.callCount()-before)
	}
}

func TestSettingsOAuthErrorsAndValidation(t *testing.T) {
	svc := &fakeService{}
	ts := newTestServer(t, svc)
	authErr := &runtime.SettingsError{Code: runtime.SettingsCodeAuthFailed, Message: "OpenCode sign-in failed"}
	svc.oauthStartErr = authErr
	resp := doRequest(t, ts, http.MethodPost, "/api/settings/providers/go/oauth/device", "")
	if resp.Status != http.StatusBadGateway || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("auth failed status=%d headers=%v body=%s", resp.Status, resp.Header, resp.Body)
	}
	var body runtime.SettingsErrorBody
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil || body.Code != runtime.SettingsCodeAuthFailed {
		t.Fatalf("unexpected auth error body: %+v err=%v", body, err)
	}
	svc.oauthStartErr = nil
	svc.oauthPollErr = &runtime.SettingsError{Code: runtime.SettingsCodeNotFound, Message: "missing login"}
	resp = doRequest(t, ts, http.MethodGet, "/api/settings/providers/go/oauth/device/nope", "")
	if resp.Status != http.StatusNotFound {
		t.Fatalf("poll not found status=%d body=%s", resp.Status, resp.Body)
	}
	svc.oauthPollErr = &runtime.SettingsError{Code: runtime.SettingsCodeValidationFailed, Message: "denied", Field: "oauth"}
	resp = doRequest(t, ts, http.MethodGet, "/api/settings/providers/go/oauth/device/nope", "")
	if resp.Status != http.StatusUnprocessableEntity {
		t.Fatalf("poll validation status=%d body=%s", resp.Status, resp.Body)
	}
	_ = json.Unmarshal([]byte(resp.Body), &body)
	if body.Field != "oauth" {
		t.Fatalf("unexpected validation body: %+v", body)
	}
	svc.oauthSelectErr = &runtime.SettingsError{Code: runtime.SettingsCodeInUse, Message: "busy"}
	resp = doRequest(t, ts, http.MethodPost, "/api/settings/providers/go/oauth/device/l1/org", `{"org_id":"o1"}`)
	if resp.Status != http.StatusConflict {
		t.Fatalf("select in use status=%d body=%s", resp.Status, resp.Body)
	}
	svc.oauthSelectErr = nil
	resp = doRequest(t, ts, http.MethodPost, "/api/settings/providers/go/oauth/device/l1/org", `{bad`)
	if resp.Status != http.StatusBadRequest {
		t.Fatalf("invalid json status=%d body=%s", resp.Status, resp.Body)
	}
	_ = json.Unmarshal([]byte(resp.Body), &body)
	if body.Code != runtime.SettingsCodeValidationFailed || body.Message == "" {
		t.Fatalf("unexpected invalid json body: %+v", body)
	}
	before := svc.callCount()
	resp = doRequest(t, ts, http.MethodDelete, "/api/settings/providers/go/oauth", "")
	if resp.Status != http.StatusUnprocessableEntity {
		t.Fatalf("missing revision status=%d body=%s", resp.Status, resp.Body)
	}
	_ = json.Unmarshal([]byte(resp.Body), &body)
	if body.Field != "base_revision" || svc.callCount() != before {
		t.Fatalf("unexpected missing revision body: %+v calls=%d", body, svc.callCount())
	}
	svc.oauthCancelErr = errors.New("boom")
	resp = doRequest(t, ts, http.MethodDelete, "/api/settings/providers/go/oauth/device/l1", "")
	if resp.Status != http.StatusInternalServerError {
		t.Fatalf("cancel error status=%d body=%s", resp.Status, resp.Body)
	}
	svc.oauthCancelErr = nil
	svc.oauthSignOutErr = &runtime.SettingsError{Code: runtime.SettingsCodeRevisionConflict, Message: "conflict"}
	resp = doRequest(t, ts, http.MethodDelete, "/api/settings/providers/go/oauth?base_revision=1", "")
	if resp.Status != http.StatusConflict || !strings.Contains(resp.Body, "conflict") {
		t.Fatalf("signout conflict status=%d body=%s", resp.Status, resp.Body)
	}
}

func TestSettingsOAuthSnapshotNeverContainsSecrets(t *testing.T) {
	svc := &fakeService{
		settings: runtime.SettingsSnapshot{
			Revision: 2,
			Providers: []runtime.ProviderSettings{{
				Name:       "go",
				Type:       "opencode-go",
				BaseURL:    "https://opencode.ai/inference/go",
				AuthMethod: "oauth",
				OAuth:      &runtime.OAuthSettings{SignedIn: true, OrgID: "org-1", OrgName: "Org One"},
			}},
		},
	}
	ts := newTestServer(t, svc)
	resp := doRequest(t, ts, http.MethodGet, "/api/settings", "")
	if resp.Status != http.StatusOK {
		t.Fatalf("settings status=%d body=%s", resp.Status, resp.Body)
	}
	for _, forbidden := range []string{"access_token", "refresh_token", "expires_at", "secret"} {
		if strings.Contains(resp.Body, forbidden) {
			t.Fatalf("settings response contains %q: %s", forbidden, resp.Body)
		}
	}
	if !strings.Contains(resp.Body, `"signed_in":true`) || !strings.Contains(resp.Body, `"auth_method":"oauth"`) {
		t.Fatalf("settings response missing oauth fields: %s", resp.Body)
	}
}

func TestSettingsOAuthPollStatusAlwaysIncludesInterval(t *testing.T) {
	svc := &fakeService{oauthStatus: runtime.OAuthLoginStatus{Status: "pending", Interval: 7}}
	ts := newTestServer(t, svc)
	resp := doRequest(t, ts, http.MethodGet, "/api/settings/providers/go/oauth/device/login-1", "")
	if resp.Status != http.StatusOK || !strings.Contains(resp.Body, `"interval":7`) {
		t.Fatalf("pending poll response must include interval: status=%d body=%s", resp.Status, resp.Body)
	}
	svc.oauthStatus = runtime.OAuthLoginStatus{Status: "complete", Snapshot: &runtime.SettingsSnapshot{Revision: 1}}
	resp = doRequest(t, ts, http.MethodGet, "/api/settings/providers/go/oauth/device/login-1", "")
	if resp.Status != http.StatusOK || !strings.Contains(resp.Body, `"interval":0`) {
		t.Fatalf("complete poll response must include interval zero: status=%d body=%s", resp.Status, resp.Body)
	}
}
