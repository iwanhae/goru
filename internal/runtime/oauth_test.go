package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/llm"
	"goru/internal/record"
	"goru/internal/store"
)

type oauthTestResponse struct {
	status int
	body   string
}

type oauthTestAuth struct {
	ln net.Listener

	mu           sync.Mutex
	startResp    oauthTestResponse
	pollResp     oauthTestResponse
	refreshResp  oauthTestResponse
	orgResp      oauthTestResponse
	pollQueue    []oauthTestResponse
	refreshQueue []oauthTestResponse
	orgQueue     []oauthTestResponse
	startCalls   int
	pollCalls    int
	refreshCalls int
	orgCalls     int
	lastPollBody map[string]any
	lastRefresh  map[string]any
	lastOrgAuth  string
	refreshHook  func()
	startHook    func()
	pollHook     func()
	orgHook      func()
}

func oauthDeviceBody(deviceCode, userCode string, expiresIn, interval int) string {
	return fmt.Sprintf(`{"device_code":%q,"user_code":%q,"verification_uri":"/console/device?user_code=%s","verification_uri_complete":"/console/device?complete=1","expires_in":%d,"interval":%d}`, deviceCode, userCode, userCode, expiresIn, interval)
}

func oauthTokenBody(access, refresh string, expiresIn int64) string {
	return fmt.Sprintf(`{"access_token":%q,"refresh_token":%q,"token_type":"bearer","expires_in":%d}`, access, refresh, expiresIn)
}

func newOAuthTestAuth(t *testing.T) *oauthTestAuth {
	t.Helper()
	a := &oauthTestAuth{
		startResp:   oauthTestResponse{status: 200, body: oauthDeviceBody("device-secret", "USER-1", 600, 0)},
		pollResp:    oauthTestResponse{status: 200, body: oauthTokenBody("access-new", "refresh-new", 3600)},
		refreshResp: oauthTestResponse{status: 200, body: oauthTokenBody("access-refreshed", "refresh-refreshed", 3600)},
		orgResp:     oauthTestResponse{status: 200, body: `[{"id":"org-1","name":"Org One","blocked":false}]`},
	}
	var listenConfig net.ListenConfig
	ln, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake auth server: %v", err)
	}
	a.ln = ln
	go a.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return a
}

func (a *oauthTestAuth) baseURL() string {
	return "http://" + a.ln.Addr().String()
}

func (a *oauthTestAuth) client() *llm.OpenCodeAuthClient {
	return &llm.OpenCodeAuthClient{
		BaseURL:  a.baseURL(),
		ClientID: "test-client",
	}
}

func (a *oauthTestAuth) serve() {
	for {
		conn, err := a.ln.Accept()
		if err != nil {
			return
		}
		go a.handleConn(conn)
	}
}

func (a *oauthTestAuth) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		return
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return
	}
	path := fields[1]
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	contentLength := 0
	for {
		headerLine, readErr := reader.ReadString('\n')
		if readErr != nil {
			return
		}
		trimmed := strings.TrimSpace(headerLine)
		if trimmed == "" {
			break
		}
		if key, value, found := strings.Cut(trimmed, ":"); found && strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			if n, parseErr := strconv.Atoi(strings.TrimSpace(value)); parseErr == nil {
				contentLength = n
			}
		}
	}
	raw := make([]byte, contentLength)
	if contentLength > 0 {
		if _, readErr := io.ReadFull(reader, raw); readErr != nil {
			return
		}
	}
	status, body, hook := a.respond(path, raw)
	if hook != nil {
		hook()
	}
	reason := "OK"
	switch status {
	case 400:
		reason = "Bad Request"
	case 401:
		reason = "Unauthorized"
	case 429:
		reason = "Too Many Requests"
	case 500:
		reason = "Internal Server Error"
	}
	response := fmt.Sprintf("HTTP/1.1 %d %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", status, reason, len(body), body)
	_, _ = conn.Write([]byte(response))
}

func (a *oauthTestAuth) respond(path string, raw []byte) (int, string, func()) {
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	a.mu.Lock()
	defer a.mu.Unlock()
	var resp oauthTestResponse
	var hook func()
	switch path {
	case "/console/auth/device/code":
		a.startCalls++
		resp = a.startResp
		hook = a.startHook
	case "/console/auth/device/token":
		grant, _ := payload["grant_type"].(string)
		if grant == "refresh_token" {
			a.refreshCalls++
			a.lastRefresh = payload
			if len(a.refreshQueue) > 0 {
				resp = a.refreshQueue[0]
				a.refreshQueue = a.refreshQueue[1:]
			} else {
				resp = a.refreshResp
			}
			hook = a.refreshHook
		} else {
			a.pollCalls++
			a.lastPollBody = payload
			hook = a.pollHook
			if len(a.pollQueue) > 0 {
				resp = a.pollQueue[0]
				a.pollQueue = a.pollQueue[1:]
			} else {
				resp = a.pollResp
			}
		}
	case "/console/api/orgs":
		a.orgCalls++
		a.lastOrgAuth = "Bearer"
		hook = a.orgHook
		if len(a.orgQueue) > 0 {
			resp = a.orgQueue[0]
			a.orgQueue = a.orgQueue[1:]
		} else {
			resp = a.orgResp
		}
	default:
		return 404, `{"message":"not found"}`, nil
	}
	if resp.status == 0 {
		resp.status = 200
	}
	return resp.status, resp.body, hook
}

func (a *oauthTestAuth) setStart(expiresIn, interval int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.startResp = oauthTestResponse{status: 200, body: oauthDeviceBody("device-secret", "USER-1", expiresIn, interval)}
}

func (a *oauthTestAuth) pushPoll(status int, body string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pollQueue = append(a.pollQueue, oauthTestResponse{status: status, body: body})
}

func (a *oauthTestAuth) pushRefresh(status int, body string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.refreshQueue = append(a.refreshQueue, oauthTestResponse{status: status, body: body})
}

func (a *oauthTestAuth) pushOrgs(status int, body string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.orgQueue = append(a.orgQueue, oauthTestResponse{status: status, body: body})
}

func (a *oauthTestAuth) counts() (int, int, int, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.startCalls, a.pollCalls, a.refreshCalls, a.orgCalls
}

func (a *oauthTestAuth) setStartHook(hook func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.startHook = hook
}

func (a *oauthTestAuth) setPollHook(hook func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pollHook = hook
}

func (a *oauthTestAuth) setOrgHook(hook func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.orgHook = hook
}

type oauthCapturedConfig struct {
	Type                string
	BaseURL             string
	AuthMethod          string
	Key                 string
	AccessToken         string
	RefreshToken        string
	OrgID               string
	OrgName             string
	ExpiresAt           time.Time
	HeaderTimeoutSec    int
	ChunkIdleTimeoutSec int
}

type oauthFactoryCapture struct {
	mu       sync.Mutex
	names    []string
	configs  []oauthCapturedConfig
	provider provider
}

func (c *oauthFactoryCapture) factory(name string, pcfg store.ProviderConfig) (provider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.names = append(c.names, name)
	captured := oauthCapturedConfig{
		Type:                pcfg.Type,
		BaseURL:             pcfg.BaseURL,
		AuthMethod:          pcfg.AuthMethod,
		Key:                 pcfg.APIKey,
		HeaderTimeoutSec:    pcfg.HeaderTimeoutSec,
		ChunkIdleTimeoutSec: pcfg.ChunkIdleTimeoutSec,
	}
	if pcfg.OAuth != nil {
		captured.AccessToken = pcfg.OAuth.AccessToken
		captured.RefreshToken = pcfg.OAuth.RefreshToken
		captured.OrgID = pcfg.OAuth.OrgID
		captured.OrgName = pcfg.OAuth.OrgName
		captured.ExpiresAt = pcfg.OAuth.ExpiresAt
	}
	c.configs = append(c.configs, captured)
	if c.provider == nil {
		return nil, fmt.Errorf("no test provider for %q", name)
	}
	return c.provider, nil
}

func (c *oauthFactoryCapture) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.configs)
}

func (c *oauthFactoryCapture) lastConfig() oauthCapturedConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.configs) == 0 {
		return oauthCapturedConfig{}
	}
	return c.configs[len(c.configs)-1]
}

func newOAuthRuntime(t *testing.T, cfg store.Config, auth *llm.OpenCodeAuthClient, prov provider) (*harness, *oauthFactoryCapture) {
	t.Helper()
	deps := buildDependencies(t, "", "", nil)
	cap := &oauthFactoryCapture{provider: prov}
	deps.factory = cap.factory
	deps.auth = auth
	deps.writeConfig(t, cfg)
	return startHarness(t, deps, nil), cap
}

func newOAuthRuntimeWithSession(t *testing.T, cfg store.Config, auth *llm.OpenCodeAuthClient, prov provider, sessionID, model string, records ...record.Record) (*harness, *oauthFactoryCapture) {
	t.Helper()
	deps := buildDependencies(t, "", "", nil)
	cap := &oauthFactoryCapture{provider: prov}
	deps.factory = cap.factory
	deps.auth = auth
	deps.writeConfig(t, cfg)
	now := time.Now().UTC()
	if err := deps.store.CreateSession(store.SessionMeta{
		ID: sessionID, Workdir: deps.workdir, Model: model, Shell: "auto", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	for _, rec := range records {
		if _, _, err := deps.store.AppendRecord(sessionID, rec); err != nil {
			t.Fatalf("seed transcript: %v", err)
		}
	}
	return startHarness(t, deps, nil), cap
}

func oauthBaseConfig() store.Config {
	cfg := store.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:8080"
	cfg.Providers = map[string]store.ProviderConfig{}
	cfg.Models = map[string]store.ModelConfig{}
	cfg.Agent.DefaultModel = ""
	cfg.Agent.MaxSteps = 5
	return cfg
}

func signedOutOAuthConfig() store.Config {
	cfg := oauthBaseConfig()
	cfg.Providers["go"] = store.ProviderConfig{
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: store.ProviderAuthMethodOAuth,
	}
	return cfg
}

func signedInOAuthConfig(expires time.Time) store.Config {
	cfg := oauthBaseConfig()
	cfg.Providers["go"] = store.ProviderConfig{
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: store.ProviderAuthMethodOAuth,
		OAuth: &store.OAuthCredential{
			AccessToken:  "access-old",
			RefreshToken: "refresh-old",
			ExpiresAt:    expires,
			OrgID:        "org-old",
			OrgName:      "Org Old",
		},
	}
	cfg.Models["local"] = store.ModelConfig{Provider: "go", Model: "m1"}
	cfg.Agent.DefaultModel = "local"
	return cfg
}

func waitForOAuthCall(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for chat run")
		return nil
	}
}

func TestOAuthStartPollSingleOrgAutoComplete(t *testing.T) {
	auth := newOAuthTestAuth(t)
	auth.pushPoll(400, `{"error":"authorization_pending"}`)
	h, cap := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	h.rt.now = func() time.Time { return now }
	before := settingsOf(t, h)
	if p := snapshotProvider(before, "go"); p == nil || p.AuthMethod != "oauth" || p.OAuth == nil || p.OAuth.SignedIn {
		t.Fatalf("expected signed-out oauth snapshot, got %+v", p)
	}

	start, err := h.rt.StartProviderOAuth(context.Background(), "go")
	if err != nil {
		t.Fatalf("start oauth: %v", err)
	}
	if start.LoginID == "" || start.UserCode != "USER-1" || start.ExpiresIn != 600 || start.Interval != 5 || !strings.HasPrefix(start.VerificationURI, auth.baseURL()) || !strings.HasPrefix(start.VerificationURIComplete, auth.baseURL()) {
		t.Fatalf("unexpected start result: %+v", start)
	}
	if settingsOf(t, h).Revision != before.Revision {
		t.Fatal("starting oauth must not change config")
	}
	if sc, _, _, _ := auth.counts(); sc != 1 {
		t.Fatalf("start calls = %d", sc)
	}

	status, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
	if err != nil || status.Status != "pending" || status.Interval != 5 {
		t.Fatalf("first poll: status=%+v err=%v", status, err)
	}
	statusJSON, err := json.Marshal(status)
	if err != nil || !strings.Contains(string(statusJSON), `"interval":5`) {
		t.Fatalf("pending status JSON must include interval: %s err=%v", statusJSON, err)
	}
	now = now.Add(6 * time.Second)
	status, err = h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
	if err != nil || status.Status != "complete" || status.Snapshot == nil {
		t.Fatalf("second poll: status=%+v err=%v", status, err)
	}
	completeJSON, err := json.Marshal(status)
	if err != nil || !strings.Contains(string(completeJSON), `"interval":0`) {
		t.Fatalf("complete status JSON must include interval zero: %s err=%v", completeJSON, err)
	}
	if status.Snapshot.Revision != before.Revision+1 {
		t.Fatalf("completion revision = %d, want %d", status.Snapshot.Revision, before.Revision+1)
	}
	p := snapshotProvider(*status.Snapshot, "go")
	if p == nil || p.AuthMethod != "oauth" || p.OAuth == nil || !p.OAuth.SignedIn || p.OAuth.OrgID != "org-1" || p.OAuth.OrgName != "Org One" {
		t.Fatalf("unexpected completed provider settings: %+v", p)
	}
	if cap.callCount() != 0 {
		t.Fatalf("oauth persistence must not build providers, calls=%d", cap.callCount())
	}
	cfg, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cred := cfg.Providers["go"].OAuth
	if cred == nil || cred.AccessToken != "access-new" || cred.RefreshToken != "refresh-new" || cred.OrgID != "org-1" || cred.OrgName != "Org One" || cred.ExpiresAt.IsZero() || cfg.Providers["go"].APIKey != "" {
		t.Fatalf("unexpected persisted credential: %+v", cfg.Providers["go"])
	}
	if _, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID); err == nil {
		t.Fatal("completed login must be removed")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	}
	raw, err := json.Marshal(settingsOf(t, h))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "access-new") || strings.Contains(string(raw), "refresh-new") {
		t.Fatalf("settings leaked oauth tokens: %s", raw)
	}
	if !strings.Contains(string(raw), `"auth_method":"oauth"`) || !strings.Contains(string(raw), `"signed_in":true`) {
		t.Fatalf("settings missing oauth metadata: %s", raw)
	}
}

func TestOAuthPollMultipleOrgsChooseAndSelect(t *testing.T) {
	auth := newOAuthTestAuth(t)
	auth.pushOrgs(200, `[{"id":"blocked","name":"Blocked","blocked":true},{"id":"org-2","name":"Two","blocked":false},{"id":"org-1","name":"One"}]`)
	h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
	before := settingsOf(t, h)
	start, err := h.rt.StartProviderOAuth(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	status, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
	if err != nil || status.Status != "choose_org" || len(status.Orgs) != 2 || status.Snapshot != nil {
		t.Fatalf("expected choose_org, got %+v err=%v", status, err)
	}
	if status.Orgs[0].ID != "org-2" || status.Orgs[1].ID != "org-1" || status.Orgs[0].Name != "Two" {
		t.Fatalf("unexpected orgs: %+v", status.Orgs)
	}
	if settingsOf(t, h).Revision != before.Revision {
		t.Fatal("choose_org must not persist credentials")
	}
	if _, err := h.rt.SelectProviderOAuthOrg(context.Background(), "go", start.LoginID, "blocked"); err == nil {
		t.Fatal("blocked org must not be selectable")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "org_id")
	}
	if _, err := h.rt.SelectProviderOAuthOrg(context.Background(), "other", start.LoginID, "org-2"); err == nil {
		t.Fatal("wrong provider must not select org")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	}
	snapshot, err := h.rt.SelectProviderOAuthOrg(context.Background(), "go", start.LoginID, "org-2")
	if err != nil {
		t.Fatalf("select org: %v", err)
	}
	if snapshot.Revision != before.Revision+1 {
		t.Fatalf("revision = %d, want %d", snapshot.Revision, before.Revision+1)
	}
	p := snapshotProvider(snapshot, "go")
	if p == nil || p.OAuth == nil || !p.OAuth.SignedIn || p.OAuth.OrgID != "org-2" || p.OAuth.OrgName != "Two" {
		t.Fatalf("unexpected selected provider: %+v", p)
	}
	cfg, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["go"].OAuth.OrgID != "org-2" || cfg.Providers["go"].OAuth.OrgName != "Two" {
		t.Fatalf("persisted org = %+v", cfg.Providers["go"].OAuth)
	}
	if _, err := h.rt.SelectProviderOAuthOrg(context.Background(), "go", start.LoginID, "org-2"); err == nil {
		t.Fatal("selected login must be removed")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	}
}

func TestOAuthPollFatalErrorsRemoveLogin(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(*oauthTestAuth)
		field     string
		substring string
	}{
		{
			name: "denied",
			setup: func(a *oauthTestAuth) {
				a.pushPoll(400, `{"error":"access_denied"}`)
			},
			field: "oauth", substring: "denied",
		},
		{
			name: "expired token",
			setup: func(a *oauthTestAuth) {
				a.pushPoll(400, `{"error":"expired_token"}`)
			},
			field: "oauth", substring: "expired",
		},
		{
			name: "no workspace",
			setup: func(a *oauthTestAuth) {
				a.pushOrgs(200, `[{"id":"blocked","name":"Blocked","blocked":true}]`)
			},
			field: "oauth", substring: "workspace",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			auth := newOAuthTestAuth(t)
			tc.setup(auth)
			h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
			start, err := h.rt.StartProviderOAuth(context.Background(), "go")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID); err == nil {
				t.Fatal("expected poll validation error")
			} else {
				sErr := requireSettingsError(t, err, SettingsCodeValidationFailed, tc.field)
				if !strings.Contains(strings.ToLower(sErr.Message), tc.substring) {
					t.Fatalf("message %q missing %q", sErr.Message, tc.substring)
				}
			}
			if _, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID); err == nil {
				t.Fatal("fatal error must remove login")
			} else {
				_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
			}
		})
	}
}

func TestOAuthPollThrottleSlowDownAndExpiry(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t.Run("throttle", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		auth.setStart(600, 10)
		auth.pushPoll(400, `{"error":"authorization_pending"}`)
		h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
		now := base
		h.rt.now = func() time.Time { return now }
		start, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		status, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "pending" || status.Interval != 10 {
			t.Fatalf("first poll status=%+v err=%v", status, err)
		}
		if _, poll, _, _ := auth.counts(); poll != 1 {
			t.Fatalf("poll calls = %d", poll)
		}
		status, err = h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "pending" || status.Interval != 10 {
			t.Fatalf("throttled poll status=%+v err=%v", status, err)
		}
		if _, poll, _, _ := auth.counts(); poll != 1 {
			t.Fatalf("throttled poll must not hit upstream, calls=%d", poll)
		}
		now = now.Add(11 * time.Second)
		status, err = h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "complete" {
			t.Fatalf("poll after interval status=%+v err=%v", status, err)
		}
		if _, poll, _, _ := auth.counts(); poll != 2 {
			t.Fatalf("poll calls after interval = %d", poll)
		}
	})

	t.Run("slow down increase and cap", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		auth.setStart(600, 1)
		auth.pushPoll(400, `{"error":"slow_down"}`)
		auth.pushPoll(400, `{"error":"slow_down"}`)
		h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
		now := base
		h.rt.now = func() time.Time { return now }
		start, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		status, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "pending" || status.Interval != 6 {
			t.Fatalf("slow_down status=%+v err=%v", status, err)
		}
		now = now.Add(6 * time.Second)
		status, err = h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "pending" || status.Interval != 11 {
			t.Fatalf("second slow_down status=%+v err=%v", status, err)
		}

		authCap := newOAuthTestAuth(t)
		authCap.setStart(600, 28)
		authCap.pushPoll(400, `{"error":"slow_down"}`)
		hCap, _ := newOAuthRuntime(t, signedOutOAuthConfig(), authCap.client(), nil)
		hCap.rt.now = func() time.Time { return base }
		startCap, err := hCap.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		status, err = hCap.rt.PollProviderOAuth(context.Background(), "go", startCap.LoginID)
		if err != nil || status.Interval != 30 {
			t.Fatalf("slow_down cap status=%+v err=%v", status, err)
		}
	})

	t.Run("expiry", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		auth.setStart(1, 0)
		h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
		now := base
		h.rt.now = func() time.Time { return now }
		start, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Second)
		if _, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID); err == nil {
			t.Fatal("expected expired login error")
		} else {
			_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
		}
	})
}

func TestOAuthAnyRunningGuardsAndApprovedTokenWaits(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	auth := newOAuthTestAuth(t)
	auth.pushOrgs(200, `[{"id":"org-1","name":"One"},{"id":"org-2","name":"Two"}]`)
	auth.pushOrgs(200, `[{"id":"org-1","name":"One"},{"id":"org-2","name":"Two"}]`)
	provider := &scriptedProvider{}
	cfg := signedInOAuthConfig(now.Add(time.Hour))
	h, _ := newOAuthRuntime(t, cfg, auth.client(), provider)
	h.rt.now = func() time.Time { return now }

	loginChooser, err := h.rt.StartProviderOAuth(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	status, err := h.rt.PollProviderOAuth(context.Background(), "go", loginChooser.LoginID)
	if err != nil || status.Status != "choose_org" {
		t.Fatalf("prepare choose_org status=%+v err=%v", status, err)
	}

	loginWait, err := h.rt.StartProviderOAuth(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.rt.PollProviderOAuth(context.Background(), "go", loginChooser.LoginID); err == nil {
		t.Fatal("starting a new login must replace the previous login")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	}
	if status, err := h.rt.PollProviderOAuth(context.Background(), "go", loginWait.LoginID); err != nil || status.Status != "choose_org" {
		t.Fatalf("second login choose_org status=%+v err=%v", status, err)
	}
	loginWaitID := loginWait.LoginID

	session := h.createSession(t, "local")
	started := make(chan struct{})
	provider.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		close(started)
		<-ctx.Done()
		return llm.ChatResponse{}, ctx.Err()
	})
	done := make(chan error, 1)
	go func() {
		done <- chatSession(h, session.ID, "hello", func() {}, func(Event) {})
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("chat did not start")
	}
	revision := settingsOf(t, h).Revision
	if _, err := h.rt.StartProviderOAuth(context.Background(), "go"); err == nil {
		t.Fatal("start must fail while running")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeInUse, "")
	}
	if _, err := h.rt.SignOutProviderOAuth(context.Background(), "go", revision); err == nil {
		t.Fatal("signout must fail while running")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeInUse, "")
	}
	if _, err := h.rt.SelectProviderOAuthOrg(context.Background(), "go", loginWaitID, "org-1"); err == nil {
		t.Fatal("org selection must fail while running")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeInUse, "")
	}
	selectProviderStatus, err := h.rt.PollProviderOAuth(context.Background(), "go", loginWaitID)
	if err != nil || selectProviderStatus.Status != "pending" {
		t.Fatalf("approved token while running must return pending: %+v err=%v", selectProviderStatus, err)
	}
	if _, poll, _, _ := auth.counts(); poll != 2 {
		t.Fatalf("approved token should not re-poll upstream, poll calls=%d", poll)
	}
	_, err = h.rt.CancelSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if runErr := waitForOAuthCall(t, done); runErr == nil {
		t.Fatal("held chat should end with cancel error")
	}

	snapshot, err := h.rt.SelectProviderOAuthOrg(context.Background(), "go", loginWaitID, "org-1")
	if err != nil {
		t.Fatalf("select after run stopped: %v", err)
	}
	if p := snapshotProvider(snapshot, "go"); p == nil || p.OAuth == nil || p.OAuth.OrgID != "org-1" {
		t.Fatalf("unexpected selected provider: %+v", p)
	}
}

func TestOAuthApprovedTokenWaitsForRunningTurnThenPersists(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	auth := newOAuthTestAuth(t)
	provider := &scriptedProvider{}
	cfg := signedInOAuthConfig(now.Add(time.Hour))
	h, _ := newOAuthRuntime(t, cfg, auth.client(), provider)
	h.rt.now = func() time.Time { return now }
	before := settingsOf(t, h)

	start, err := h.rt.StartProviderOAuth(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	session := h.createSession(t, "local")
	started := make(chan struct{})
	provider.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		close(started)
		<-ctx.Done()
		return llm.ChatResponse{}, ctx.Err()
	})
	done := make(chan error, 1)
	go func() {
		done <- chatSession(h, session.ID, "hello", func() {}, func(Event) {})
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("chat did not start")
	}
	if _, err := h.rt.StartProviderOAuth(context.Background(), "go"); err == nil {
		t.Fatal("start must fail while chat is running")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeInUse, "")
	}
	status, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
	if err != nil || status.Status != "pending" || status.Snapshot != nil {
		t.Fatalf("approved token while running status=%+v err=%v", status, err)
	}
	if _, poll, _, _ := auth.counts(); poll != 1 {
		t.Fatalf("token poll calls = %d, want 1", poll)
	}
	if settingsOf(t, h).Revision != before.Revision {
		t.Fatal("must not persist oauth token while running")
	}
	status, err = h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
	if err != nil || status.Status != "pending" {
		t.Fatalf("pending retry status=%+v err=%v", status, err)
	}
	if _, poll, _, _ := auth.counts(); poll != 1 {
		t.Fatalf("pending retry must not re-poll upstream, calls=%d", poll)
	}
	cfgDuring, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfgDuring.Providers["go"].OAuth.AccessToken != "access-old" || cfgDuring.Providers["go"].OAuth.OrgID != "org-old" {
		t.Fatalf("token persisted while running: %+v", cfgDuring.Providers["go"].OAuth)
	}
	if _, err := h.rt.CancelSession(session.ID); err != nil {
		t.Fatal(err)
	}
	if runErr := waitForOAuthCall(t, done); runErr == nil {
		t.Fatal("held chat should end with cancel error")
	}
	status, err = h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
	if err != nil || status.Status != "complete" || status.Snapshot == nil {
		t.Fatalf("completion after run status=%+v err=%v", status, err)
	}
	if _, poll, _, _ := auth.counts(); poll != 1 {
		t.Fatalf("completion re-polled upstream, calls=%d", poll)
	}
	if status.Snapshot.Revision != before.Revision+1 {
		t.Fatalf("completion revision = %d, want %d", status.Snapshot.Revision, before.Revision+1)
	}
	cfgAfter, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfgAfter.Providers["go"].OAuth.AccessToken != "access-new" || cfgAfter.Providers["go"].OAuth.OrgID != "org-1" {
		t.Fatalf("unexpected persisted credential: %+v", cfgAfter.Providers["go"].OAuth)
	}
}

func TestOAuthSignOutCancelDeleteAndRevisionConflict(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	auth := newOAuthTestAuth(t)
	cfg := signedInOAuthConfig(now.Add(time.Hour))
	cfg.Providers["p"] = store.ProviderConfig{Type: store.ProviderTypeOpenAI, BaseURL: "http://p/v1", AuthMethod: store.ProviderAuthMethodAPIKey, APIKey: "key"}
	h, _ := newOAuthRuntime(t, cfg, auth.client(), &scriptedProvider{})
	h.rt.now = func() time.Time { return now }
	rev := settingsOf(t, h).Revision
	start, err := h.rt.StartProviderOAuth(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.rt.SignOutProviderOAuth(context.Background(), "go", rev+1); err == nil {
		t.Fatal("expected revision conflict")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeRevisionConflict, "")
	}
	cfgStill, err := h.st.LoadConfig()
	if err != nil || cfgStill.Providers["go"].OAuth == nil {
		t.Fatalf("conflicting signout must not clear oauth: %+v err=%v", cfgStill.Providers["go"].OAuth, err)
	}
	snapshot, err := h.rt.SignOutProviderOAuth(context.Background(), "go", rev)
	if err != nil {
		t.Fatalf("signout: %v", err)
	}
	p := snapshotProvider(snapshot, "go")
	if p == nil || p.AuthMethod != "oauth" || p.OAuth == nil || p.OAuth.SignedIn {
		t.Fatalf("unexpected signed-out provider: %+v", p)
	}
	cfgAfter, err := h.st.LoadConfig()
	if err != nil || cfgAfter.Providers["go"].OAuth != nil {
		t.Fatalf("signout did not clear oauth: %+v err=%v", cfgAfter.Providers["go"].OAuth, err)
	}
	if _, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID); err == nil {
		t.Fatal("signout must cancel pending logins")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	}
	rev = snapshot.Revision
	if _, err := h.rt.SignOutProviderOAuth(context.Background(), "p", rev); err == nil {
		t.Fatal("signout must reject api_key provider")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "auth_method")
	}
	if _, err := h.rt.SignOutProviderOAuth(context.Background(), "missing", rev); err == nil {
		t.Fatal("signout must reject unknown provider")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	}
	if err := h.rt.CancelProviderOAuth(context.Background(), "go", start.LoginID); err != nil {
		t.Fatalf("cancel must be idempotent: %v", err)
	}

	deleteCfg := oauthBaseConfig()
	deleteCfg.Providers["go"] = store.ProviderConfig{Type: store.ProviderTypeOpenCodeGo, BaseURL: store.DefaultOpenCodeGoBaseURL, AuthMethod: store.ProviderAuthMethodOAuth}
	deleteCfg.Providers["p"] = store.ProviderConfig{Type: store.ProviderTypeOpenAI, BaseURL: "http://p/v1", AuthMethod: store.ProviderAuthMethodAPIKey, APIKey: "key"}
	deleteCfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1"}
	deleteCfg.Agent.DefaultModel = "local"
	hDelete, _ := newOAuthRuntime(t, deleteCfg, auth.client(), &scriptedProvider{})
	deleteRev := settingsOf(t, hDelete).Revision
	startDelete, err := hDelete.rt.StartProviderOAuth(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hDelete.rt.DeleteProvider(context.Background(), "go", deleteRev); err != nil {
		t.Fatalf("delete provider: %v", err)
	}
	if _, err := hDelete.rt.PollProviderOAuth(context.Background(), "go", startDelete.LoginID); err == nil {
		t.Fatal("delete provider must cancel pending login")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
	}
}

func TestOAuthProviderCreateUpdateAuthTransitions(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.APIKey = "old-key"
	pcfg.AuthMethod = store.ProviderAuthMethodAPIKey
	cfg.Providers["p"] = pcfg
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})

	rev := settingsOf(t, h).Revision
	if _, err := h.rt.CreateProvider(context.Background(), ProviderCreateRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
		APIKey:     secretWrite("set", "should-not-set"),
	}, rev); err == nil {
		t.Fatal("oauth create with api key must fail")
	} else {
		sErr := requireSettingsError(t, err, SettingsCodeValidationFailed, "api_key")
		if sErr.Message != "api_key cannot be set when auth_method is oauth" {
			t.Fatalf("unexpected api key message: %q", sErr.Message)
		}
	}
	if _, err := h.rt.CreateProvider(context.Background(), ProviderCreateRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenAI,
		BaseURL:    "http://p/v1",
		AuthMethod: "oauth",
	}, rev); err == nil {
		t.Fatal("oauth create on openai must fail")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "auth_method")
	}
	snapshot, err := h.rt.CreateProvider(context.Background(), ProviderCreateRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
	}, rev)
	if err != nil {
		t.Fatalf("create oauth provider: %v", err)
	}
	if p := snapshotProvider(snapshot, "go"); p == nil || p.AuthMethod != "oauth" || p.OAuth == nil || p.OAuth.SignedIn {
		t.Fatalf("unexpected created oauth provider: %+v", p)
	}
	rev = snapshot.Revision
	if _, err := h.rt.UpdateProvider(context.Background(), "go", ProviderUpdateRequest{
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
		APIKey:     secretWrite("keep", ""),
	}, rev); err == nil {
		t.Fatal("oauth update with keep api key must fail")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "api_key")
	}
	snapshot, err = h.rt.UpdateProvider(context.Background(), "p", ProviderUpdateRequest{
		Type:       store.ProviderTypeOpenAI,
		BaseURL:    "http://p/v1",
		AuthMethod: "oauth",
		APIKey:     secretWrite("clear", ""),
	}, rev)
	if err == nil {
		t.Fatalf("switching openai provider to oauth should fail type validation: %+v", snapshot)
	} else {
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "auth_method")
	}

	signedInCfg := signedInOAuthConfig(now.Add(time.Hour))
	hSigned, _ := newOAuthRuntime(t, signedInCfg, newOAuthTestAuth(t).client(), &scriptedProvider{})
	signedRev := settingsOf(t, hSigned).Revision
	snapshot, err = hSigned.rt.UpdateProvider(context.Background(), "go", ProviderUpdateRequest{
		Type:                store.ProviderTypeOpenCodeGo,
		BaseURL:             store.DefaultOpenCodeGoBaseURL,
		AuthMethod:          "oauth",
		HeaderTimeoutSec:    12,
		ChunkIdleTimeoutSec: 13,
	}, signedRev)
	if err != nil {
		t.Fatalf("preserve oauth update: %v", err)
	}
	p := snapshotProvider(snapshot, "go")
	if p == nil || p.OAuth == nil || !p.OAuth.SignedIn || p.OAuth.OrgID != "org-old" || p.HeaderTimeoutSec != 12 || p.ChunkIdleTimeoutSec != 13 {
		t.Fatalf("oauth update did not preserve credentials: %+v", p)
	}
	signedRev = snapshot.Revision
	if _, err := hSigned.rt.UpdateProvider(context.Background(), "go", ProviderUpdateRequest{
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
		APIKey:     secretWrite("keep", ""),
	}, signedRev); err == nil {
		t.Fatal("oauth update with keep must fail")
	} else {
		_ = requireSettingsError(t, err, SettingsCodeValidationFailed, "api_key")
	}
	snapshot, err = hSigned.rt.UpdateProvider(context.Background(), "go", ProviderUpdateRequest{
		Type:       store.ProviderTypeOpenAI,
		BaseURL:    "http://p/v1",
		AuthMethod: "api_key",
		APIKey:     secretWrite("set", "new-key"),
	}, signedRev)
	if err != nil {
		t.Fatalf("switch oauth to api_key: %v", err)
	}
	p = snapshotProvider(snapshot, "go")
	if p == nil || p.AuthMethod != "api_key" || p.OAuth != nil || !p.APIKey.Configured || p.APIKey.Source != "inline" {
		t.Fatalf("unexpected switched provider: %+v", p)
	}
	rawCfg, err := hSigned.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if rawCfg.Providers["go"].OAuth != nil || rawCfg.Providers["go"].APIKey != "new-key" {
		t.Fatalf("switch did not clear oauth/persist key: %+v", rawCfg.Providers["go"])
	}
}

func TestOAuthTestProviderSignedInSignedOutRefreshAndRedaction(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	auth := newOAuthTestAuth(t)
	provider := &scriptedProvider{models: infos("m1", "m2")}
	cfg := signedInOAuthConfig(now.Add(time.Hour))
	h, cap := newOAuthRuntime(t, cfg, auth.client(), provider)
	h.rt.now = func() time.Time { return now }
	before := settingsOf(t, h)
	result, err := h.rt.TestProvider(context.Background(), ProviderTestRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
	})
	if err != nil || !result.OK || len(result.Models) != 2 {
		t.Fatalf("test oauth provider: result=%+v err=%v", result, err)
	}
	last := cap.lastConfig()
	if last.AuthMethod != "oauth" || last.Key != "" || last.AccessToken != "access-old" || last.OrgID != "org-old" {
		t.Fatalf("unexpected provider config used for test: %+v", last)
	}
	if settingsOf(t, h).Revision != before.Revision {
		t.Fatal("testing provider must not change config revision without refresh")
	}
	if _, err := h.rt.TestProvider(context.Background(), ProviderTestRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
		APIKey:     secretWrite("keep", ""),
	}); err == nil {
		t.Fatal("oauth test with api key keep must fail")
	} else {
		sErr := requireSettingsError(t, err, SettingsCodeValidationFailed, "api_key")
		if sErr.Message != "api_key cannot be set when auth_method is oauth" {
			t.Fatalf("unexpected message: %q", sErr.Message)
		}
	}
	if cap.callCount() != 1 {
		t.Fatalf("rejected oauth test must not build provider, calls=%d", cap.callCount())
	}

	provider.listErr = fmt.Errorf("echo access-old refresh-old failed")
	result, err = h.rt.TestProvider(context.Background(), ProviderTestRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
	})
	if err != nil || result.OK || strings.Contains(result.Error, "access-old") || strings.Contains(result.Error, "refresh-old") || !strings.Contains(result.Error, "***") {
		t.Fatalf("test provider error redaction failed: result=%+v err=%v", result, err)
	}
	provider.listErr = nil

	outCfg := signedOutOAuthConfig()
	hOut, _ := newOAuthRuntime(t, outCfg, auth.client(), provider)
	if _, err := hOut.rt.TestProvider(context.Background(), ProviderTestRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
	}); err == nil {
		t.Fatal("signed-out oauth test must fail")
	} else {
		sErr := requireSettingsError(t, err, SettingsCodeValidationFailed, "oauth")
		if sErr.Message != oauthTestSignedOutMessage {
			t.Fatalf("unexpected signed-out message: %q", sErr.Message)
		}
	}
	if _, err := hOut.rt.TestProvider(context.Background(), ProviderTestRequest{
		Name:       "draft",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
	}); err == nil {
		t.Fatal("unsaved oauth test must fail")
	} else {
		sErr := requireSettingsError(t, err, SettingsCodeValidationFailed, "oauth")
		if sErr.Message != oauthTestSignedOutMessage {
			t.Fatalf("unexpected draft message: %q", sErr.Message)
		}
	}

	refreshCfg := signedInOAuthConfig(now.Add(2 * time.Minute))
	provider2 := &scriptedProvider{models: infos("m1")}
	hRefresh, capRefresh := newOAuthRuntime(t, refreshCfg, auth.client(), provider2)
	hRefresh.rt.now = func() time.Time { return now }
	refreshBefore := settingsOf(t, hRefresh)
	result, err = hRefresh.rt.TestProvider(context.Background(), ProviderTestRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: "oauth",
	})
	if err != nil || !result.OK {
		t.Fatalf("refreshing oauth test: result=%+v err=%v", result, err)
	}
	if _, _, refreshCalls, _ := auth.counts(); refreshCalls == 0 {
		t.Fatal("near-expiry test provider must refresh token")
	}
	if got := capRefresh.lastConfig().AccessToken; got != "access-refreshed" {
		t.Fatalf("factory received token %q", got)
	}
	if settingsOf(t, hRefresh).Revision != refreshBefore.Revision+1 {
		t.Fatalf("refresh must persist and bump revision, before=%d after=%d", refreshBefore.Revision, settingsOf(t, hRefresh).Revision)
	}
}

func TestOAuthWrapperRefreshesBeforeChatListModelsAndQuota(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t.Run("chat", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		provider := &scriptedProvider{}
		provider.setQueue(textReply("hi", llm.Usage{}))
		h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		before := settingsOf(t, h)
		session := h.createSession(t, "local")
		h.chat(t, session.ID, "hello")
		if _, _, refreshCalls, _ := auth.counts(); refreshCalls != 1 {
			t.Fatalf("refresh calls = %d", refreshCalls)
		}
		if cap.callCount() == 0 || cap.lastConfig().AccessToken != "access-refreshed" {
			t.Fatalf("factory did not receive refreshed token: %+v", cap.lastConfig())
		}
		cfg, err := h.st.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		cred := cfg.Providers["go"].OAuth
		if cred.AccessToken != "access-refreshed" || cred.RefreshToken != "refresh-refreshed" || cred.OrgID != "org-old" || cred.OrgName != "Org Old" || !cred.ExpiresAt.Equal(now.Add(3600*time.Second)) {
			t.Fatalf("unexpected refreshed credential: %+v", cred)
		}
		if settingsOf(t, h).Revision != before.Revision+1 {
			t.Fatalf("refresh revision = %d, want %d", settingsOf(t, h).Revision, before.Revision+1)
		}
	})

	t.Run("list models", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		provider := &scriptedProvider{models: infos("m1", "m2")}
		cfg := signedInOAuthConfig(now.Add(2 * time.Minute))
		p := cfg.Providers["go"]
		p.AutoDiscover = true
		cfg.Providers["go"] = p
		h, cap := newOAuthRuntime(t, cfg, auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		before := settingsOf(t, h)
		snapshot, err := h.rt.Config(context.Background(), false)
		if err != nil {
			t.Fatalf("config: %v", err)
		}
		if _, _, refreshCalls, _ := auth.counts(); refreshCalls != 1 {
			t.Fatalf("refresh calls = %d", refreshCalls)
		}
		if cap.callCount() == 0 || cap.lastConfig().AccessToken != "access-refreshed" {
			t.Fatalf("factory did not receive refreshed token: %+v", cap.lastConfig())
		}
		foundModels := map[string]bool{}
		for _, model := range snapshot.Models {
			foundModels[model.ID] = true
		}
		if !foundModels["go/m1"] || !foundModels["go/m2"] {
			t.Fatalf("unexpected discovered models: %+v", snapshot.Models)
		}
		cfgAfter, err := h.st.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfgAfter.Providers["go"].OAuth.AccessToken != "access-refreshed" || cfgAfter.Providers["go"].OAuth.OrgID != "org-old" {
			t.Fatalf("refreshed token not persisted: %+v", cfgAfter.Providers["go"].OAuth)
		}
		if settingsOf(t, h).Revision != before.Revision+1 {
			t.Fatalf("refresh revision = %d, want %d", settingsOf(t, h).Revision, before.Revision+1)
		}
	})

	t.Run("quota invalidates cache", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		quotaCalls := 0
		provider := &quotaScriptedProvider{
			scriptedProvider: &scriptedProvider{},
			quotaFn: func(context.Context) (llm.Quota, error) {
				quotaCalls++
				return llm.Quota{Windows: []llm.QuotaWindow{{Key: "rolling", Label: "5-hour", UsedPct: 10}}}, nil
			},
		}
		h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		before := settingsOf(t, h)
		quotas, err := h.rt.ProviderQuotas(context.Background(), false)
		if err != nil || len(quotas) != 1 || quotas[0].Error != nil || len(quotas[0].Windows) != 1 {
			t.Fatalf("first quotas: %+v err=%v", quotas, err)
		}
		if _, _, refreshCalls, _ := auth.counts(); refreshCalls != 1 {
			t.Fatalf("refresh calls = %d", refreshCalls)
		}
		if cap.callCount() == 0 || cap.lastConfig().AccessToken != "access-refreshed" {
			t.Fatalf("factory did not receive refreshed token: %+v", cap.lastConfig())
		}
		if quotaCalls != 1 {
			t.Fatalf("quota calls = %d", quotaCalls)
		}
		quotas, err = h.rt.ProviderQuotas(context.Background(), false)
		if err != nil || len(quotas) != 1 || quotas[0].Error != nil {
			t.Fatalf("second quotas: %+v err=%v", quotas, err)
		}
		if quotaCalls != 2 {
			t.Fatalf("refresh must invalidate quota cache, quota calls=%d", quotaCalls)
		}
		if settingsOf(t, h).Revision != before.Revision+1 {
			t.Fatalf("quota refresh revision = %d, want %d", settingsOf(t, h).Revision, before.Revision+1)
		}
	})
}

func TestOAuthRefreshSingleFlightAndFailureNoFallback(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t.Run("single flight", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		auth.mu.Lock()
		auth.refreshHook = func() {
			once.Do(func() {
				close(started)
				<-release
			})
		}
		auth.mu.Unlock()
		provider := &scriptedProvider{}
		provider.setHandler(func(_ context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if onDelta != nil {
				onDelta(llm.StreamDelta{Content: "ok"})
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}, nil
		})
		h, _ := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		one := h.createSession(t, "local")
		two := h.createSession(t, "local")
		done := make(chan error, 2)
		go func() { done <- chatSession(h, one.ID, "one", func() {}, func(Event) {}) }()
		go func() { done <- chatSession(h, two.ID, "two", func() {}, func(Event) {}) }()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("refresh did not start")
		}
		close(release)
		for range 2 {
			if err := waitForOAuthCall(t, done); err != nil {
				t.Fatalf("concurrent chat failed: %v", err)
			}
		}
		if _, _, refreshCalls, _ := auth.counts(); refreshCalls != 1 {
			t.Fatalf("single flight refresh calls = %d", refreshCalls)
		}
	})

	t.Run("failure no fallback", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		auth.pushRefresh(401, `{"error":"invalid_grant","error_description":"bad refresh-old access-old"}`)
		provider := &scriptedProvider{}
		h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		before := settingsOf(t, h)
		session := h.createSession(t, "local")
		eventErr := ""
		err := chatSession(h, session.ID, "hello", func() {}, func(ev Event) {
			if ev.Error != "" {
				eventErr = ev.Error
			}
		})
		if err == nil {
			t.Fatal("chat must fail when refresh fails")
		}
		if !strings.Contains(err.Error(), "refresh OpenCode account token failed") || strings.Contains(err.Error(), "refresh-old") || strings.Contains(err.Error(), "access-old") {
			t.Fatalf("unexpected refresh error: %v", err)
		}
		if eventErr != "" && (strings.Contains(eventErr, "refresh-old") || strings.Contains(eventErr, "access-old")) {
			t.Fatalf("event leaked tokens: %q", eventErr)
		}
		if cap.callCount() != 0 {
			t.Fatalf("factory must not be called on refresh failure, calls=%d", cap.callCount())
		}
		cfg, loadErr := h.st.LoadConfig()
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if cfg.Providers["go"].OAuth.AccessToken != "access-old" || cfg.Providers["go"].OAuth.RefreshToken != "refresh-old" {
			t.Fatalf("failed refresh changed credentials: %+v", cfg.Providers["go"].OAuth)
		}
		if settingsOf(t, h).Revision != before.Revision {
			t.Fatal("failed refresh must not bump revision")
		}
	})
}

func TestOAuthSignedOutSnapshotAndChatErrors(t *testing.T) {
	cfg := signedOutOAuthConfig()
	p := cfg.Providers["go"]
	p.AutoDiscover = true
	cfg.Providers["go"] = p
	cfg.Models["local"] = store.ModelConfig{Provider: "go", Model: "m1"}
	cfg.Agent.DefaultModel = "local"
	h, cap := newOAuthRuntime(t, cfg, newOAuthTestAuth(t).client(), &scriptedProvider{models: infos("m1")})
	if _, err := h.rt.Config(context.Background(), false); err != nil {
		t.Fatalf("config snapshot must not fail for signed-out oauth provider: %v", err)
	}
	snapshot, err := h.rt.Config(context.Background(), true)
	if err != nil {
		t.Fatalf("config snapshot discovery: %v", err)
	}
	if len(snapshot.DiscoveryErrors) != 1 || !strings.Contains(snapshot.DiscoveryErrors[0].Error, "OpenCode account is not signed in") {
		t.Fatalf("expected signed-out discovery error, got %+v", snapshot.DiscoveryErrors)
	}
	if cap.callCount() != 0 {
		t.Fatalf("signed-out provider factory must not be called, calls=%d", cap.callCount())
	}
	session := h.createSession(t, "local")
	err = chatSession(h, session.ID, "hello", func() {}, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), `provider "go": OpenCode account is not signed in`) {
		t.Fatalf("unexpected signed-out chat error: %v", err)
	}
	if _, err := DefaultProviderFactory("go", store.ProviderConfig{Type: store.ProviderTypeOpenCodeGo, BaseURL: store.DefaultOpenCodeGoBaseURL, AuthMethod: store.ProviderAuthMethodOAuth}); err == nil || err.Error() != `provider "go": OpenCode account is not signed in` {
		t.Fatalf("unexpected default factory error: %v", err)
	}
}

func TestOAuthRedactionInChatDiscoveryAndQuota(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	access := "access-secret-token-1234"
	refresh := "refresh-secret-token-5678"
	cfg := signedInOAuthConfig(now.Add(time.Hour))
	p := cfg.Providers["go"]
	p.OAuth.AccessToken = access
	p.OAuth.RefreshToken = refresh
	p.AutoDiscover = true
	cfg.Providers["go"] = p
	sentinel := errors.New("provider sentinel")
	quotaProvider := &quotaScriptedProvider{
		scriptedProvider: &scriptedProvider{},
		quotaFn: func(context.Context) (llm.Quota, error) {
			return llm.Quota{}, &llm.QuotaError{Code: llm.QuotaErrorUnauthorized, Message: "quota failed " + access + " " + refresh}
		},
	}
	quotaProvider.setHandler(func(context.Context, int, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return llm.ChatResponse{}, fmt.Errorf("provider rejected %s %s: %w", access, refresh, sentinel)
	})
	h, _ := newOAuthRuntime(t, cfg, newOAuthTestAuth(t).client(), quotaProvider)
	h.rt.now = func() time.Time { return now }
	session := h.createSession(t, "local")
	var events []Event
	err := chatSession(h, session.ID, "hello", func() {}, func(ev Event) {
		events = append(events, ev)
	})
	if err == nil || strings.Contains(err.Error(), access) || strings.Contains(err.Error(), refresh) || !strings.Contains(err.Error(), "***") || !strings.Contains(err.Error(), sentinel.Error()) {
		t.Fatalf("chat error redaction failed: %v", err)
	}
	foundError := false
	for _, ev := range events {
		if ev.Error != "" {
			foundError = true
			if strings.Contains(ev.Error, access) || strings.Contains(ev.Error, refresh) {
				t.Fatalf("chat event leaked oauth token: %+v", ev)
			}
		}
	}
	if !foundError {
		t.Fatalf("expected error event, got %+v", events)
	}

	quotaProvider.listErr = fmt.Errorf("discover failed %s %s", access, refresh)
	configSnapshot, err := h.rt.Config(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(configSnapshot.DiscoveryErrors) == 0 || strings.Contains(configSnapshot.DiscoveryErrors[0].Error, access) || strings.Contains(configSnapshot.DiscoveryErrors[0].Error, refresh) {
		t.Fatalf("discovery error leaked tokens: %+v", configSnapshot.DiscoveryErrors)
	}

	quotas, err := h.rt.ProviderQuotas(context.Background(), true)
	if err != nil || len(quotas) != 1 || quotas[0].Error == nil {
		t.Fatalf("unexpected quotas: %+v err=%v", quotas, err)
	}
	if strings.Contains(quotas[0].Error.Message, access) || strings.Contains(quotas[0].Error.Message, refresh) || !strings.Contains(quotas[0].Error.Message, "***") {
		t.Fatalf("quota error leaked oauth token: %+v", quotas[0].Error)
	}
}
