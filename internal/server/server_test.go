package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"goru/internal/runtime"
)

func sessionDetailJSON(t *testing.T, raw string) runtime.SessionDetail {
	t.Helper()
	var detail runtime.SessionDetail
	if err := json.Unmarshal([]byte(raw), &detail); err != nil {
		t.Fatalf("decode session detail: %v", err)
	}
	return detail
}

func sessionEventJSON(t *testing.T, raw string) runtime.SessionEvent {
	t.Helper()
	var ev runtime.SessionEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("decode session event: %v", err)
	}
	return ev
}

type recordedCall struct {
	path         string
	id           string
	name         string
	model        string
	patch        runtime.PatchSessionInput
	message      string
	instructions string
	forceRefresh bool
	baseRevision uint64
	settingsReq  any
	loginID      string
	orgID        string
}

type fakeService struct {
	mu              sync.Mutex
	calls           []recordedCall
	reached         chan time.Time
	config          runtime.ConfigSnapshot
	configErr       error
	quotas          []runtime.ProviderQuota
	quotasErr       error
	settings        runtime.SettingsSnapshot
	settingsErr     error
	providerTest    runtime.ProviderTestResult
	providerTestErr error
	list            []runtime.SessionSummary
	create          runtime.SessionDetail
	createErr       error
	get             runtime.SessionDetail
	getErr          error
	patch           runtime.SessionSummary
	patchErr        error
	deleteErr       error
	cancelled       bool
	cancelErr       error
	compact         runtime.Compaction
	compactErr      error
	compactAccepted runtime.AcceptedInput
	chatErr         error
	chatAccepted    runtime.AcceptedInput
	subscribeFn     func(id string) (*runtime.SessionSubscription, error)
	oauthStart      runtime.OAuthLoginStart
	oauthStartErr   error
	oauthStatus     runtime.OAuthLoginStatus
	oauthPollErr    error
	oauthSelectErr  error
	oauthCancelErr  error
	oauthSignOutErr error
}

func (f *fakeService) record(c recordedCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	if f.reached != nil {
		select {
		case f.reached <- time.Now():
		default:
		}
	}
}

func (f *fakeService) lastCall() recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return recordedCall{}
	}
	return f.calls[len(f.calls)-1]
}

func (f *fakeService) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeService) Config(_ context.Context, forceRefresh bool) (runtime.ConfigSnapshot, error) {
	f.record(recordedCall{path: "config", forceRefresh: forceRefresh})
	return f.config, f.configErr
}

func (f *fakeService) ProviderQuotas(_ context.Context, forceRefresh bool) ([]runtime.ProviderQuota, error) {
	f.record(recordedCall{path: "quotas", forceRefresh: forceRefresh})
	return f.quotas, f.quotasErr
}

func (f *fakeService) GetSettings(context.Context) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "getSettings"})
	return f.settings, f.settingsErr
}

func (f *fakeService) CreateProvider(_ context.Context, req runtime.ProviderCreateRequest, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "createProvider", baseRevision: baseRevision, settingsReq: req})
	return f.settings, f.settingsErr
}

func (f *fakeService) UpdateProvider(_ context.Context, name string, req runtime.ProviderUpdateRequest, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "updateProvider", name: name, baseRevision: baseRevision, settingsReq: req})
	return f.settings, f.settingsErr
}

func (f *fakeService) DeleteProvider(_ context.Context, name string, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "deleteProvider", name: name, baseRevision: baseRevision})
	return f.settings, f.settingsErr
}

func (f *fakeService) TestProvider(_ context.Context, req runtime.ProviderTestRequest) (runtime.ProviderTestResult, error) {
	f.record(recordedCall{path: "testProvider", settingsReq: req})
	return f.providerTest, f.providerTestErr
}

func (f *fakeService) DiscoverProvider(_ context.Context, name string) (runtime.ProviderTestResult, error) {
	f.record(recordedCall{path: "discoverProvider", name: name})
	return f.providerTest, f.providerTestErr
}

func (f *fakeService) StartProviderOAuth(_ context.Context, name string) (runtime.OAuthLoginStart, error) {
	f.record(recordedCall{path: "startProviderOAuth", name: name})
	return f.oauthStart, f.oauthStartErr
}

func (f *fakeService) PollProviderOAuth(_ context.Context, name, loginID string) (runtime.OAuthLoginStatus, error) {
	f.record(recordedCall{path: "pollProviderOAuth", name: name, loginID: loginID})
	return f.oauthStatus, f.oauthPollErr
}

func (f *fakeService) SelectProviderOAuthOrg(_ context.Context, name, loginID, orgID string) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "selectProviderOAuthOrg", name: name, loginID: loginID, orgID: orgID})
	return f.settings, f.oauthSelectErr
}

func (f *fakeService) CancelProviderOAuth(_ context.Context, name, loginID string) error {
	f.record(recordedCall{path: "cancelProviderOAuth", name: name, loginID: loginID})
	return f.oauthCancelErr
}

func (f *fakeService) SignOutProviderOAuth(_ context.Context, name string, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "signOutProviderOAuth", name: name, baseRevision: baseRevision})
	return f.settings, f.oauthSignOutErr
}

func (f *fakeService) CreateModelAlias(_ context.Context, req runtime.ModelCreateRequest, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "createModelAlias", baseRevision: baseRevision, settingsReq: req})
	return f.settings, f.settingsErr
}

func (f *fakeService) UpdateModelAlias(_ context.Context, alias string, req runtime.ModelUpdateRequest, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "updateModelAlias", name: alias, baseRevision: baseRevision, settingsReq: req})
	return f.settings, f.settingsErr
}

func (f *fakeService) DeleteModelAlias(_ context.Context, alias string, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "deleteModelAlias", name: alias, baseRevision: baseRevision})
	return f.settings, f.settingsErr
}

func (f *fakeService) UpdateModelContextWindow(_ context.Context, req runtime.ModelContextUpdateRequest, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "updateModelContextWindow", baseRevision: baseRevision, settingsReq: req})
	return f.settings, f.settingsErr
}

func (f *fakeService) UpdateAgentSettings(_ context.Context, req runtime.AgentUpdateRequest, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "updateAgentSettings", baseRevision: baseRevision, settingsReq: req})
	return f.settings, f.settingsErr
}

func (f *fakeService) UpdateToolsSettings(_ context.Context, req runtime.ToolsUpdateRequest, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "updateToolsSettings", baseRevision: baseRevision, settingsReq: req})
	return f.settings, f.settingsErr
}

func (f *fakeService) UpdateServerSettings(_ context.Context, req runtime.ServerUpdateRequest, baseRevision uint64) (runtime.SettingsSnapshot, error) {
	f.record(recordedCall{path: "updateServerSettings", baseRevision: baseRevision, settingsReq: req})
	return f.settings, f.settingsErr
}

func (f *fakeService) ListSessions() []runtime.SessionSummary {
	f.record(recordedCall{path: "list"})
	return f.list
}

func (f *fakeService) CreateSession(_ context.Context, model string) (runtime.SessionDetail, error) {
	f.record(recordedCall{path: "create", model: model})
	return f.create, f.createErr
}

func (f *fakeService) GetSession(id string) (runtime.SessionDetail, error) {
	f.record(recordedCall{path: "get", id: id})
	return f.get, f.getErr
}

func (f *fakeService) PatchSession(_ context.Context, id string, patch runtime.PatchSessionInput) (runtime.SessionSummary, error) {
	f.record(recordedCall{path: "patch", id: id, patch: patch})
	return f.patch, f.patchErr
}

func (f *fakeService) DeleteSession(id string) error {
	f.record(recordedCall{path: "delete", id: id})
	return f.deleteErr
}

func (f *fakeService) StartChat(id, message string) (runtime.AcceptedInput, error) {
	f.record(recordedCall{path: "chat", id: id, message: message})
	if f.chatErr != nil {
		return runtime.AcceptedInput{}, f.chatErr
	}
	return f.chatAccepted, nil
}

func (f *fakeService) StartCompact(id, instructions string) (runtime.AcceptedInput, error) {
	f.record(recordedCall{path: "compact", id: id, instructions: instructions})
	if f.compactErr != nil {
		return runtime.AcceptedInput{}, f.compactErr
	}
	return f.compactAccepted, nil
}

func (f *fakeService) SubscribeSession(id string) (*runtime.SessionSubscription, error) {
	f.record(recordedCall{path: "events", id: id})
	if f.subscribeFn != nil {
		return f.subscribeFn(id)
	}
	ch := make(chan runtime.SessionEvent)
	return &runtime.SessionSubscription{Snapshot: runtime.SessionDetail{ID: id}, EventsCh: ch}, nil
}

func (f *fakeService) CancelSession(id string) (bool, error) {
	f.record(recordedCall{path: "cancel", id: id})
	return f.cancelled, f.cancelErr
}

type testResponse struct {
	Status int
	Header http.Header
	Body   string
}

func newTestServer(t *testing.T, svc Service) *httptest.Server {
	t.Helper()
	ts := httptest.NewUnstartedServer(nil)
	handler, err := New(svc, ts.Listener.Addr().String())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts.Config.Handler = handler
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

func newStaticTestServer(t *testing.T, svc Service, staticFS fs.FS) *httptest.Server {
	t.Helper()
	return startHandler(t, staticServer(svc, staticFS).routes())
}

func staticServer(svc Service, staticFS fs.FS) *Server {
	return &Server{svc: svc, staticFS: staticFS, fileServer: http.FileServer(http.FS(staticFS))}
}

func startHandler(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts
}

func newTestRequest(t *testing.T, ts *httptest.Server, method, path, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, path, err)
	}
	if body != "" || isStateChangingMethod(method) {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func executeRequest(t *testing.T, ts *httptest.Server, req *http.Request) testResponse {
	t.Helper()
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("execute %s %s: %v", req.Method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", req.Method, req.URL.Path, err)
	}
	return testResponse{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: string(raw)}
}

func doRequest(t *testing.T, ts *httptest.Server, method, path, body string) testResponse {
	t.Helper()
	return executeRequest(t, ts, newTestRequest(t, ts, method, path, body))
}

func TestNewRejectsNilService(t *testing.T) {
	if _, err := New(nil, "127.0.0.1:8080"); err == nil {
		t.Fatal("expected error for nil service")
	}
}

func TestEmbeddedWebUIAndSPAFallback(t *testing.T) {
	ts := newTestServer(t, &fakeService{})

	index := doRequest(t, ts, http.MethodGet, "/", "")
	if index.Status != http.StatusOK || !strings.Contains(index.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET / status=%d content-type=%q", index.Status, index.Header.Get("Content-Type"))
	}
	if !strings.Contains(index.Body, `id="root"`) {
		t.Fatalf("expected root mount in index.html, got:\n%s", index.Body)
	}

	start := strings.Index(index.Body, "/assets/")
	if start < 0 {
		t.Fatalf("expected /assets/ reference in index.html, got:\n%s", index.Body)
	}
	assetPath := index.Body[start : start+strings.IndexAny(index.Body[start:], `"'`)]
	asset := doRequest(t, ts, http.MethodGet, assetPath, "")
	if asset.Status != http.StatusOK || asset.Body == "" {
		t.Fatalf("GET %s status=%d len=%d", assetPath, asset.Status, len(asset.Body))
	}

	fallback := doRequest(t, ts, http.MethodGet, "/sessions/arbitrary-client-route", "")
	if fallback.Status != http.StatusOK || !strings.Contains(fallback.Header.Get("Content-Type"), "text/html") || fallback.Body != index.Body {
		t.Fatalf("expected SPA fallback to index.html, status=%d content-type=%q", fallback.Status, fallback.Header.Get("Content-Type"))
	}

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		resp := doRequest(t, ts, method, "/api/nonexistent", "")
		if resp.Status != http.StatusNotFound || strings.Contains(resp.Body, `id="root"`) {
			t.Fatalf("%s /api/nonexistent expected 404 plain text, got %d body=%q", method, resp.Status, resp.Body)
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		resp := doRequest(t, ts, method, "/", "")
		if resp.Status != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, HEAD" {
			t.Fatalf("%s / expected 405 with Allow header, got %d allow=%q", method, resp.Status, resp.Header.Get("Allow"))
		}
	}
	for _, path := range []string{"/../../go.mod", "/..%2F..%2Fgo.mod", "/..%2F..%2Fetc%2Fpasswd"} {
		resp := doRequest(t, ts, http.MethodGet, path, "")
		if strings.Contains(resp.Body, "module goru") || strings.Contains(resp.Body, "root:x:0:0") {
			t.Fatalf("path traversal %s leaked host file contents", path)
		}
	}
}

func TestConfigRoutesDelegateToService(t *testing.T) {
	svc := &fakeService{
		config: runtime.ConfigSnapshot{
			DefaultModel: "fast",
			Workdir:      "/work",
			HomeDir:      "/home",
			Tools:        []string{"read"},
			Shells:       []string{"bash", "sh"},
			DefaultShell: "bash",
			MaxSteps:     7,
			Models: []runtime.ModelOption{
				{ID: "fast", Name: "Fast", Provider: "p", Model: "m1", ContextWindow: 128000, ContextWindowDefault: true},
			},
		},
	}
	ts := newTestServer(t, svc)

	for _, tc := range []struct {
		query        string
		forceRefresh bool
	}{
		{query: "", forceRefresh: false},
		{query: "?refresh=1", forceRefresh: true},
		{query: "?refresh=true", forceRefresh: true},
		{query: "?refresh=TRUE", forceRefresh: true},
		{query: "?refresh=0", forceRefresh: false},
	} {
		resp := doRequest(t, ts, http.MethodGet, "/api/config"+tc.query, "")
		if resp.Status != http.StatusOK {
			t.Fatalf("GET /api/config%s status=%d body=%s", tc.query, resp.Status, resp.Body)
		}
		if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("expected JSON content type, got %q", resp.Header.Get("Content-Type"))
		}
		var got runtime.ConfigSnapshot
		if err := json.Unmarshal([]byte(resp.Body), &got); err != nil {
			t.Fatalf("decode config snapshot: %v", err)
		}
		if !reflect.DeepEqual(got, svc.config) {
			t.Fatalf("config snapshot mismatch:\ngot:  %+v\nwant: %+v", got, svc.config)
		}
		if last := svc.lastCall(); last.path != "config" || last.forceRefresh != tc.forceRefresh {
			t.Fatalf("unexpected service call for %q: %+v", tc.query, last)
		}
	}

	svc.quotas = []runtime.ProviderQuota{{Provider: "go", Windows: []runtime.QuotaWindow{{Key: "rolling", Label: "5-hour", UsedPct: 30}}}}
	for _, tc := range []struct {
		query        string
		forceRefresh bool
	}{
		{query: "", forceRefresh: false},
		{query: "?refresh=1", forceRefresh: true},
		{query: "?refresh=0", forceRefresh: false},
	} {
		resp := doRequest(t, ts, http.MethodGet, "/api/quotas"+tc.query, "")
		if resp.Status != http.StatusOK {
			t.Fatalf("GET /api/quotas%s status=%d body=%s", tc.query, resp.Status, resp.Body)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("GET /api/quotas%s Cache-Control = %q, want no-store", tc.query, resp.Header.Get("Cache-Control"))
		}
		var got []runtime.ProviderQuota
		if err := json.Unmarshal([]byte(resp.Body), &got); err != nil {
			t.Fatalf("decode quotas: %v", err)
		}
		if !reflect.DeepEqual(got, svc.quotas) {
			t.Fatalf("quotas mismatch:\ngot:  %+v\nwant: %+v", got, svc.quotas)
		}
		if last := svc.lastCall(); last.path != "quotas" || last.forceRefresh != tc.forceRefresh {
			t.Fatalf("unexpected quota service call for %q: %+v", tc.query, last)
		}
	}
	svc.quotasErr = errors.New("provider snapshot failed")
	resp := doRequest(t, ts, http.MethodGet, "/api/quotas", "")
	if resp.Status != http.StatusInternalServerError || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /api/quotas error status=%d cache-control=%q", resp.Status, resp.Header.Get("Cache-Control"))
	}
	svc.quotasErr = nil
}

func TestSessionRoutesExposeSubagentMetadata(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeService{
		list: []runtime.SessionSummary{{
			ID: "child1", Title: "Inspect code", Shell: "auto", ParentID: "parent1", Agent: "general", Status: "running",
			CreatedAt: now, UpdatedAt: now,
		}},
		get: sessionDetailJSON(t, `{"id":"child1","title":"Inspect code","shell":"auto","parent_id":"parent1","agent":"general","status":"idle","created_at":"2027-01-01T00:00:00Z","updated_at":"2027-01-01T00:00:00Z","records":[{"kind":"system","ts":"2027-01-01T00:00:00Z","variant":"subagent_result","child":"child1","result_seq":3,"agent":"general","title":"Inspect code","status":"failed","content":"done","bytes":4}],"queued_inputs":[]}`),
	}
	ts := newTestServer(t, svc)

	resp := doRequest(t, ts, http.MethodGet, "/api/sessions", "")
	if resp.Status != http.StatusOK {
		t.Fatalf("list sessions status=%d body=%s", resp.Status, resp.Body)
	}
	for _, field := range []string{`"parent_id":"parent1"`, `"agent":"general"`, `"status":"running"`} {
		if !strings.Contains(resp.Body, field) {
			t.Fatalf("session list dropped %s: %s", field, resp.Body)
		}
	}

	resp = doRequest(t, ts, http.MethodGet, "/api/sessions/child1", "")
	if resp.Status != http.StatusOK {
		t.Fatalf("get child session status=%d body=%s", resp.Status, resp.Body)
	}
	for _, field := range []string{`"parent_id":"parent1"`, `"agent":"general"`, `"status":"idle"`, `"records":[`, `"variant":"subagent_result"`, `"child":"child1"`, `"result_seq":3`, `"status":"failed"`, `"bytes":4`, `"queued_inputs":[]`} {
		if !strings.Contains(resp.Body, field) {
			t.Fatalf("session detail dropped %s: %s", field, resp.Body)
		}
	}
}

func TestSessionRoutesDelegateToService(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeService{
		list:            []runtime.SessionSummary{},
		create:          sessionDetailJSON(t, `{"id":"0123456789abcdef","title":"","model":"primary","workdir":"/work","shell":"auto","status":"idle","context_window":128000,"context_window_default":true,"created_at":"2027-01-01T00:00:00Z","updated_at":"2027-01-01T00:00:00Z","records":[],"queued_inputs":[]}`),
		get:             sessionDetailJSON(t, `{"id":"sess1","title":"Detail","shell":"auto","status":"idle","created_at":"2027-01-01T00:00:00Z","updated_at":"2027-01-01T00:00:00Z","records":[{"kind":"user","ts":"2027-01-01T00:00:00Z","text":"hi"}],"queued_inputs":[]}`),
		patch:           runtime.SessionSummary{ID: "sess1", Title: "Renamed", Model: "alt", Shell: "sh", Status: "idle", CreatedAt: now, UpdatedAt: now},
		cancelled:       true,
		compact:         runtime.Compaction{ID: "cmp1", Trigger: "manual", Summary: "summary"},
		compactAccepted: runtime.AcceptedInput{ID: "in-compact", Kind: "compact", Text: "", Seq: 2, State: "queued"},
	}
	ts := newTestServer(t, svc)

	resp := doRequest(t, ts, http.MethodGet, "/api/sessions", "")
	if resp.Status != http.StatusOK || strings.TrimSpace(resp.Body) != "[]" {
		t.Fatalf("expected empty JSON array, got %d %q", resp.Status, resp.Body)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/sessions", "")
	if resp.Status != http.StatusCreated {
		t.Fatalf("POST /api/sessions (empty body) status=%d body=%s", resp.Status, resp.Body)
	}
	var created runtime.SessionDetail
	if err := json.Unmarshal([]byte(resp.Body), &created); err != nil {
		t.Fatalf("decode created session: %v", err)
	}
	if created.ID != svc.create.ID || created.Records == nil || created.QueuedInputs == nil || created.Status != "idle" {
		t.Fatalf("unexpected created session payload: %s", resp.Body)
	}
	if last := svc.lastCall(); last.path != "create" || last.model != "" {
		t.Fatalf("unexpected create call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/sessions", `{"model":"alt"}`)
	if resp.Status != http.StatusCreated {
		t.Fatalf("POST /api/sessions status=%d", resp.Status)
	}
	if last := svc.lastCall(); last.path != "create" || last.model != "alt" {
		t.Fatalf("unexpected create call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/sessions", `{bad`)
	if resp.Status != http.StatusBadRequest || !strings.Contains(resp.Body, "invalid JSON body") {
		t.Fatalf("expected 400 for malformed JSON, got %d %q", resp.Status, resp.Body)
	}

	resp = doRequest(t, ts, http.MethodGet, "/api/sessions/sess1", "")
	if resp.Status != http.StatusOK {
		t.Fatalf("GET session status=%d body=%s", resp.Status, resp.Body)
	}
	if !strings.Contains(resp.Body, `"text":"hi"`) || !strings.Contains(resp.Body, `"queued_inputs":[]`) || !strings.Contains(resp.Body, `"status":"idle"`) {
		t.Fatalf("unexpected session detail body: %s", resp.Body)
	}
	if last := svc.lastCall(); last.path != "get" || last.id != "sess1" {
		t.Fatalf("unexpected get call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPatch, "/api/sessions/sess1", `{"title":"  Renamed ","model":"alt"}`)
	if resp.Status != http.StatusOK || !strings.Contains(resp.Body, `"title":"Renamed"`) {
		t.Fatalf("PATCH session status=%d body=%s", resp.Status, resp.Body)
	}
	last := svc.lastCall()
	if last.path != "patch" || last.id != "sess1" || last.patch.Title == nil || *last.patch.Title != "  Renamed " || last.patch.Model == nil || *last.patch.Model != "alt" {
		t.Fatalf("unexpected patch call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPatch, "/api/sessions/sess1", `{"shell":" sh "}`)
	if resp.Status != http.StatusOK || !strings.Contains(resp.Body, `"shell":"sh"`) {
		t.Fatalf("PATCH shell session status=%d body=%s", resp.Status, resp.Body)
	}
	last = svc.lastCall()
	if last.path != "patch" || last.id != "sess1" || last.patch.Shell == nil || *last.patch.Shell != " sh " {
		t.Fatalf("unexpected shell patch call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPatch, "/api/sessions/sess1", ``)
	if resp.Status != http.StatusBadRequest || !strings.Contains(resp.Body, "invalid JSON body") {
		t.Fatalf("expected 400 for empty PATCH body, got %d %q", resp.Status, resp.Body)
	}

	resp = doRequest(t, ts, http.MethodDelete, "/api/sessions/sess1", "")
	if resp.Status != http.StatusNoContent {
		t.Fatalf("DELETE session status=%d", resp.Status)
	}
	if last := svc.lastCall(); last.path != "delete" || last.id != "sess1" {
		t.Fatalf("unexpected delete call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/sessions/sess1/compact", "")
	if resp.Status != http.StatusAccepted || !strings.Contains(resp.Body, `"id":"in-compact"`) || !strings.Contains(resp.Body, `"kind":"compact"`) || !strings.Contains(resp.Body, `"state":"queued"`) {
		t.Fatalf("POST compact (empty body) status=%d body=%s", resp.Status, resp.Body)
	}
	if last := svc.lastCall(); last.path != "compact" || last.id != "sess1" || last.instructions != "" {
		t.Fatalf("unexpected compact call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/sessions/sess1/compact", `{"instructions":"focus"}`)
	if resp.Status != http.StatusAccepted {
		t.Fatalf("POST compact status=%d", resp.Status)
	}
	if last := svc.lastCall(); last.instructions != "focus" {
		t.Fatalf("expected instructions forwarded, got %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/sessions/sess1/compact", `{bad`)
	if resp.Status != http.StatusBadRequest || !strings.Contains(resp.Body, "invalid JSON body") {
		t.Fatalf("expected 400 for malformed compact body, got %d %q", resp.Status, resp.Body)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/sessions/sess1/cancel", "")
	if resp.Status != http.StatusOK || strings.TrimSpace(resp.Body) != `{"cancelled":true}` {
		t.Fatalf("POST cancel status=%d body=%q", resp.Status, resp.Body)
	}
	if last := svc.lastCall(); last.path != "cancel" || last.id != "sess1" {
		t.Fatalf("unexpected cancel call: %+v", last)
	}
}

func TestErrorStatusMapping(t *testing.T) {
	routes := []struct {
		method string
		path   string
		body   string
		inject func(svc *fakeService, err error)
	}{
		{method: http.MethodGet, path: "/api/sessions/abc", inject: func(svc *fakeService, err error) { svc.getErr = err }},
		{method: http.MethodPost, path: "/api/sessions", inject: func(svc *fakeService, err error) { svc.createErr = err }},
		{method: http.MethodPatch, path: "/api/sessions/abc", body: `{}`, inject: func(svc *fakeService, err error) { svc.patchErr = err }},
		{method: http.MethodPost, path: "/api/sessions/abc/compact", inject: func(svc *fakeService, err error) { svc.compactErr = err }},
		{method: http.MethodPost, path: "/api/sessions/abc/cancel", inject: func(svc *fakeService, err error) { svc.cancelErr = err }},
		{method: http.MethodDelete, path: "/api/sessions/abc", inject: func(svc *fakeService, err error) { svc.deleteErr = err }},
		{method: http.MethodPost, path: "/api/sessions/abc/chat", body: `{"message":"hi"}`, inject: func(svc *fakeService, err error) { svc.chatErr = err }},
	}
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "not found", err: fmt.Errorf("%w: %q", runtime.ErrSessionNotFound, "abc"), status: http.StatusNotFound},
		{name: "invalid model", err: fmt.Errorf("%w: unknown model", runtime.ErrInvalidModel), status: http.StatusBadRequest},
		{name: "invalid input", err: fmt.Errorf("%w: message is required", runtime.ErrInvalidInput), status: http.StatusBadRequest},
		{name: "nothing to compact", err: fmt.Errorf("%w", runtime.ErrNothingToCompact), status: http.StatusBadRequest},
		{name: "internal", err: errors.New("boom"), status: http.StatusInternalServerError},
		{name: "cancelled", err: fmt.Errorf("run: %w", context.Canceled), status: statusCancelled},
	} {
		for _, route := range routes {
			svc := &fakeService{}
			route.inject(svc, tc.err)
			ts := newTestServer(t, svc)
			resp := doRequest(t, ts, route.method, route.path, route.body)
			if resp.Status != tc.status {
				t.Errorf("%s %s: %s expected status %d, got %d body=%q", route.method, route.path, tc.name, tc.status, resp.Status, resp.Body)
			}
			if !strings.Contains(strings.ToLower(resp.Body), strings.ToLower(tc.err.Error())) {
				t.Errorf("%s %s: %s expected body to contain %q, got %q", route.method, route.path, tc.name, tc.err.Error(), resp.Body)
			}
		}
	}
}

func sseSessionEvents(t *testing.T, body io.Reader) []runtime.SessionEvent {
	t.Helper()
	var events []runtime.SessionEvent
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev runtime.SessionEvent
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("decode session event %q: %v", line, err)
		}
		events = append(events, ev)
	}
	return events
}

func TestChatSubmitReturnsAcceptedInput(t *testing.T) {
	svc := &fakeService{chatAccepted: runtime.AcceptedInput{ID: "in-1", Kind: "chat", Text: "hello", Seq: 7, State: "queued"}}
	ts := newTestServer(t, svc)
	resp := doRequest(t, ts, http.MethodPost, "/api/sessions/abc/chat", `{"message":"hello"}`)
	if resp.Status != http.StatusAccepted {
		t.Fatalf("expected 202 accepted input, got %d %q", resp.Status, resp.Body)
	}
	for _, field := range []string{`"id":"in-1"`, `"kind":"chat"`, `"text":"hello"`, `"seq":7`, `"state":"queued"`} {
		if !strings.Contains(resp.Body, field) {
			t.Fatalf("accepted input dropped %s: %s", field, resp.Body)
		}
	}
	if last := svc.lastCall(); last.path != "chat" || last.id != "abc" || last.message != "hello" {
		t.Fatalf("unexpected chat call: %+v", last)
	}
}

func TestChatSubmitErrorsUseNormalStatusMapping(t *testing.T) {
	svc := &fakeService{chatErr: fmt.Errorf("%w: message is required", runtime.ErrInvalidInput)}
	ts := newTestServer(t, svc)
	resp := doRequest(t, ts, http.MethodPost, "/api/sessions/abc/chat", `{"message":"   "}`)
	if resp.Status != http.StatusBadRequest || strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 400 plain error, got %d %q", resp.Status, resp.Header.Get("Content-Type"))
	}
	svc.chatErr = fmt.Errorf("%w: %q", runtime.ErrSessionNotFound, "abc")
	resp = doRequest(t, ts, http.MethodPost, "/api/sessions/abc/chat", `{"message":"hello"}`)
	if resp.Status != http.StatusNotFound || strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 404 plain error, got %d %q", resp.Status, resp.Header.Get("Content-Type"))
	}
}

func TestSessionEventsStreamSnapshotThenLiveEvents(t *testing.T) {
	events := make(chan runtime.SessionEvent, 4)
	closed := make(chan struct{}, 1)
	svc := &fakeService{}
	svc.subscribeFn = func(id string) (*runtime.SessionSubscription, error) {
		return &runtime.SessionSubscription{
			Snapshot: sessionDetailJSON(t, `{"id":"abc","title":"","shell":"auto","status":"running","records":[],"queued_inputs":[]}`),
			EventsCh: events,
			OnClose:  func() { closed <- struct{}{} },
		}, nil
	}
	empty := []runtime.QueuedInput{}
	events <- runtime.SessionEvent{Type: "agent", Run: &runtime.RunView{ID: "run-1", Kind: "chat"}, Event: &runtime.Event{Type: "step_start", Step: 1}}
	events <- runtime.SessionEvent{Type: "mailbox", QueuedInputs: &empty}
	recEvent := sessionEventJSON(t, `{"type":"record","record":{"kind":"user","ts":"2027-01-01T00:00:00Z","text":"hi"}}`)
	events <- recEvent
	close(events)
	ts := newTestServer(t, svc)
	resp := doRequest(t, ts, http.MethodGet, "/api/sessions/abc/events", "")
	if resp.Status != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 200 text/event-stream, got %d %q", resp.Status, resp.Header.Get("Content-Type"))
	}
	if resp.Header.Get("Cache-Control") != "no-cache" || resp.Header.Get("Connection") != "keep-alive" {
		t.Fatalf("expected SSE headers, got %v", resp.Header)
	}
	parsed := sseSessionEvents(t, strings.NewReader(resp.Body))
	if len(parsed) != 4 || parsed[0].Type != "snapshot" || parsed[0].Session == nil || parsed[0].Session.ID != "abc" {
		t.Fatalf("first event must be the session snapshot, got %+v", parsed)
	}
	if parsed[1].Type != "agent" || parsed[1].Event == nil || parsed[1].Event.Type != "step_start" || parsed[1].Run == nil || parsed[1].Run.ID != "run-1" {
		t.Fatalf("unexpected agent event: %+v", parsed[1])
	}
	if parsed[2].Type != "mailbox" || parsed[2].QueuedInputs == nil || len(*parsed[2].QueuedInputs) != 0 {
		t.Fatalf("mailbox event must carry empty queued_inputs: %+v", parsed[2])
	}
	if !strings.Contains(resp.Body, `"queued_inputs":[]`) {
		t.Fatalf("empty mailbox event must serialize queued_inputs: %s", resp.Body)
	}
	if parsed[3].Type != "record" || parsed[3].Record == nil || string(parsed[3].Record.Kind) != "user" || parsed[3].Record.User == nil || parsed[3].Record.User.Text != "hi" {
		t.Fatalf("unexpected record event: %+v", parsed[3])
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("subscription must be closed when the handler returns")
	}
	if last := svc.lastCall(); last.path != "events" || last.id != "abc" {
		t.Fatalf("unexpected events call: %+v", last)
	}
}

func TestSessionEventsDisconnectOnlyClosesSubscription(t *testing.T) {
	const tolerance = 10 * shortReadTimeout
	closed := make(chan struct{}, 1)
	svc := &fakeService{}
	svc.subscribeFn = func(id string) (*runtime.SessionSubscription, error) {
		return &runtime.SessionSubscription{
			Snapshot: runtime.SessionDetail{ID: id},
			EventsCh: make(chan runtime.SessionEvent),
			OnClose:  func() { closed <- struct{}{} },
		}, nil
	}
	ts := newTestServer(t, svc)
	conn := dialTestServer(t, ts.Listener.Addr().String())
	reader := bufio.NewReader(conn)
	writeRequest(t, conn, "GET /api/sessions/abc/events HTTP/1.1\r\nHost: "+ts.Listener.Addr().String()+"\r\n\r\n")
	head := readResponseHead(t, conn, reader, tolerance)
	if head.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 stream, got %d", head.StatusCode)
	}
	_ = head.Body.Close()
	_ = conn.Close()
	select {
	case <-closed:
	case <-time.After(tolerance):
		t.Fatal("closing the client stream must close the runtime subscription")
	}
	for _, call := range func() []recordedCall {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return append([]recordedCall(nil), svc.calls...)
	}() {
		if call.path == "cancel" || call.path == "chat" {
			t.Fatalf("disconnect must not cancel or start a run: %+v", call)
		}
	}
}

func TestChatRejectsMalformedBodyBeforeService(t *testing.T) {
	svc := &fakeService{}
	ts := newTestServer(t, svc)
	for _, requestBody := range []string{"", `{bad`} {
		resp := doRequest(t, ts, http.MethodPost, "/api/sessions/abc/chat", requestBody)
		if resp.Status != http.StatusBadRequest || !strings.Contains(resp.Body, "invalid JSON body") {
			t.Fatalf("expected 400 for body %q, got %d %q", requestBody, resp.Status, resp.Body)
		}
	}
	if svc.callCount() != 0 {
		t.Fatalf("service must not be called for malformed chat bodies: %+v", svc.lastCall())
	}
}

var securityHeaders = []string{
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

func TestAPIRejectsForeignHostAndCrossOriginRequests(t *testing.T) {
	svc := &fakeService{list: []runtime.SessionSummary{}}
	ts := newTestServer(t, svc)

	crossSiteBrowser := http.Header{}
	crossSiteBrowser.Set("Origin", "http://attacker.example")
	crossSiteBrowser.Set("Sec-Fetch-Site", "cross-site")
	rejected := []struct {
		name   string
		host   string
		header http.Header
		status int
	}{
		{name: "foreign hostname", host: "attacker.example:8080", status: http.StatusMisdirectedRequest},
		{name: "loopback wrong port", host: "127.0.0.1:9999", status: http.StatusMisdirectedRequest},
		{name: "lookalike hostname", host: "127.0.0.1.evil.example:8080", status: http.StatusMisdirectedRequest},
		{name: "lan address on loopback bind", host: "192.168.0.10:8080", status: http.StatusMisdirectedRequest},
		{name: "non-loopback ipv6", host: "[fd00::1]:8080", status: http.StatusMisdirectedRequest},
		{name: "cross origin", header: http.Header{"Origin": {"http://attacker.example"}}, status: http.StatusForbidden},
		{name: "opaque origin", header: http.Header{"Origin": {"null"}}, status: http.StatusForbidden},
		{name: "cross-site", header: http.Header{"Sec-Fetch-Site": {"cross-site"}}, status: http.StatusForbidden},
		{name: "everything at once", host: "attacker.example:8080", header: crossSiteBrowser, status: http.StatusMisdirectedRequest},
	}
	for _, probe := range rejected {
		req := newTestRequest(t, ts, http.MethodGet, "/api/sessions", "")
		if probe.host != "" {
			req.Host = probe.host
		}
		for key, values := range probe.header {
			req.Header[key] = values
		}
		resp := executeRequest(t, ts, req)
		if resp.Status != probe.status {
			t.Errorf("%s: expected %d, got %d %q", probe.name, probe.status, resp.Status, resp.Body)
		}
	}
	if got := svc.callCount(); got != 0 {
		t.Fatalf("rejected probes must not reach the service, got %d calls", got)
	}

	accepted := []struct {
		name   string
		host   string
		header http.Header
	}{
		{name: "cli request without browser headers"},
		{name: "same origin header", header: http.Header{"Origin": {ts.URL}}},
		{name: "same-origin fetch site", header: http.Header{"Sec-Fetch-Site": {"same-origin"}}},
		{name: "same-site fetch site", header: http.Header{"Sec-Fetch-Site": {"same-site"}}},
		{name: "none fetch site", header: http.Header{"Sec-Fetch-Site": {"none"}}},
		{name: "localhost with matching port", host: "localhost:" + portOf(ts)},
		{name: "loopback ipv6 with matching port", host: "[::1]:" + portOf(ts)},
		{name: "loopback 127.0.0.2 with matching port", host: "127.0.0.2:" + portOf(ts)},
	}
	for _, probe := range accepted {
		req := newTestRequest(t, ts, http.MethodGet, "/api/sessions", "")
		if probe.host != "" {
			req.Host = probe.host
		}
		for key, values := range probe.header {
			req.Header[key] = values
		}
		resp := executeRequest(t, ts, req)
		if resp.Status != http.StatusOK || strings.TrimSpace(resp.Body) != "[]" {
			t.Errorf("%s: expected the request to be served normally, got %d %q", probe.name, resp.Status, resp.Body)
		}
	}
	if got := svc.callCount(); got != len(accepted) {
		t.Fatalf("every accepted probe must reach the service, got %d of %d calls", got, len(accepted))
	}
}

func portOf(ts *httptest.Server) string {
	_, port, err := net.SplitHostPort(ts.Listener.Addr().String())
	if err != nil {
		panic(err)
	}
	return port
}

func TestResponsesCarryNoSecurityHeaders(t *testing.T) {
	ts := newTestServer(t, &fakeService{list: []runtime.SessionSummary{}})

	for _, path := range []string{"/", "/api/config", "/api/sessions"} {
		resp := doRequest(t, ts, http.MethodGet, path, "")
		if resp.Status != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, resp.Status, resp.Body)
		}
		assertNoSecurityHeaders(t, resp, "GET "+path)
		if strings.HasPrefix(path, "/api/") && resp.Header.Get("Cache-Control") != "" {
			t.Errorf("GET %s must not set Cache-Control, got %q", path, resp.Header.Get("Cache-Control"))
		}
	}
}

type nonFlushingWriter struct {
	http.ResponseWriter
}

func TestErrorResponsesCarryNoSecurityHeaders(t *testing.T) {
	notFound := fmt.Errorf("%w: %q", runtime.ErrSessionNotFound, "abc")
	invalidInput := fmt.Errorf("%w: message is required", runtime.ErrInvalidInput)
	cancelled := fmt.Errorf("run: %w", context.Canceled)
	probes := []struct {
		name    string
		setup   func(svc *fakeService)
		method  string
		path    string
		body    string
		status  int
		message string
	}{
		{name: "malformed json", method: http.MethodPost, path: "/api/sessions", body: `{bad`, status: http.StatusBadRequest, message: "invalid JSON body\n"},
		{name: "trailing data", method: http.MethodPost, path: "/api/sessions", body: `{} {}`, status: http.StatusBadRequest, message: "unexpected data after the JSON body\n"},
		{name: "unknown session id", setup: func(svc *fakeService) { svc.getErr = notFound }, method: http.MethodGet, path: "/api/sessions/abc", status: http.StatusNotFound, message: notFound.Error() + "\n"},
		{name: "unknown api path", method: http.MethodGet, path: "/api/nonexistent", status: http.StatusNotFound, message: "404 page not found\n"},
		{name: "missing asset", method: http.MethodGet, path: "/assets/does-not-exist.js", status: http.StatusNotFound, message: "404 page not found\n"},
		{name: "method not allowed", method: http.MethodPost, path: "/", status: http.StatusMethodNotAllowed, message: "method not allowed\n"},
		{name: "invalid chat input", setup: func(svc *fakeService) { svc.chatErr = invalidInput }, method: http.MethodPost, path: "/api/sessions/abc/chat", body: `{"message":"hello"}`, status: http.StatusBadRequest, message: invalidInput.Error() + "\n"},
		{name: "oversized body", method: http.MethodPost, path: "/api/sessions", body: `{"model":"` + strings.Repeat("x", maxBodyBytes) + `"}`, status: http.StatusRequestEntityTooLarge, message: "request body exceeds 1 MiB\n"},
		{name: "cancelled chat", setup: func(svc *fakeService) { svc.chatErr = cancelled }, method: http.MethodPost, path: "/api/sessions/abc/chat", body: `{"message":"hello"}`, status: statusCancelled, message: cancelled.Error() + "\n"},
		{name: "internal error", setup: func(svc *fakeService) { svc.getErr = errors.New("boom") }, method: http.MethodGet, path: "/api/sessions/abc", status: http.StatusInternalServerError, message: "boom\n"},
	}
	for _, tc := range probes {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeService{}
			if tc.setup != nil {
				tc.setup(svc)
			}
			resp := doRequest(t, newTestServer(t, svc), tc.method, tc.path, tc.body)
			assertPlainErrorResponse(t, resp, tc.status, tc.message)
		})
	}

	t.Run("missing frontend", func(t *testing.T) {
		resp := doRequest(t, newStaticTestServer(t, &fakeService{}, fstest.MapFS{}), http.MethodGet, "/", "")
		assertPlainErrorResponse(t, resp, http.StatusInternalServerError, "frontend assets not found\n")
	})

	t.Run("streaming unsupported", func(t *testing.T) {
		svc := &fakeService{}
		recorder := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/sessions/abc/events", nil)
		staticServer(svc, fstest.MapFS{}).routes().ServeHTTP(nonFlushingWriter{recorder}, req)
		resp := testResponse{Status: recorder.Code, Header: recorder.Header(), Body: recorder.Body.String()}
		assertPlainErrorResponse(t, resp, http.StatusInternalServerError, "streaming unsupported\n")
		if svc.callCount() != 0 {
			t.Fatalf("service must not be called without streaming support: %+v", svc.lastCall())
		}
	})
}

func assertNoSecurityHeaders(t *testing.T, resp testResponse, label string) {
	t.Helper()
	for _, header := range securityHeaders {
		if got := resp.Header.Values(header); len(got) > 0 {
			t.Errorf("%s must not set %s, got %q", label, header, got)
		}
	}
}

func assertPlainErrorResponse(t *testing.T, resp testResponse, status int, message string) {
	t.Helper()
	if resp.Status != status || resp.Body != message {
		t.Errorf("expected %d with body %q, got %d %q", status, message, resp.Status, resp.Body)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("expected Content-Type text/plain; charset=utf-8, got %q", got)
	}
	assertNoSecurityHeaders(t, resp, fmt.Sprintf("%d response", status))
}

func TestJSONBodyValidation(t *testing.T) {
	svc := &fakeService{
		create: sessionDetailJSON(t, `{"id":"","title":"","shell":"","status":"idle","records":[],"queued_inputs":[]}`),
	}
	ts := newTestServer(t, svc)

	cases := []struct {
		name        string
		contentType string
		body        string
		status      int
	}{
		{name: "text/plain json", contentType: "text/plain", body: `{"model":"alt"}`, status: http.StatusUnsupportedMediaType},
		{name: "form encoded json", contentType: "application/x-www-form-urlencoded", body: `{"model":"alt"}`, status: http.StatusUnsupportedMediaType},
		{name: "charset suffix", contentType: "application/json; charset=utf-8", body: `{"model":"alt"}`, status: http.StatusCreated},
		{name: "body without content type", contentType: "", body: `{"model":"alt"}`, status: http.StatusUnsupportedMediaType},
		{name: "trailing data", contentType: "application/json", body: `{} {}`, status: http.StatusBadRequest},
		{name: "trailing garbage", contentType: "application/json", body: `{"model":"x"} and more`, status: http.StatusBadRequest},
		{name: "trailing whitespace over cap", contentType: "application/json", body: `{}` + strings.Repeat(" ", maxBodyBytes+1), status: http.StatusRequestEntityTooLarge},
		{name: "oversized body", contentType: "application/json", body: `{"model":"` + strings.Repeat("x", maxBodyBytes) + `"}`, status: http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		req := newTestRequest(t, ts, http.MethodPost, "/api/sessions", tc.body)
		if tc.contentType == "" {
			req.Header.Del("Content-Type")
		} else {
			req.Header.Set("Content-Type", tc.contentType)
		}
		resp := executeRequest(t, ts, req)
		if resp.Status != tc.status {
			t.Errorf("%s: expected %d, got %d %q", tc.name, tc.status, resp.Status, resp.Body)
		}
	}
	if got := svc.callCount(); got != 1 {
		t.Fatalf("only the valid requests may reach the service, got %d calls", got)
	}
}

func TestMissingAssetsReturn404InsteadOfSPAShell(t *testing.T) {
	ts := newTestServer(t, &fakeService{})

	missing := doRequest(t, ts, http.MethodGet, "/assets/does-not-exist.js", "")
	if missing.Status != http.StatusNotFound || strings.Contains(missing.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("expected 404 for missing assets instead of the SPA shell, got %d %q", missing.Status, missing.Header.Get("Content-Type"))
	}
	spa := doRequest(t, ts, http.MethodGet, "/sessions/abc", "")
	if spa.Status != http.StatusOK || !strings.Contains(spa.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("expected client routes to keep serving the SPA shell, got %d", spa.Status)
	}
}

func TestSettingsRoutesDelegateToService(t *testing.T) {
	svc := &fakeService{
		settings: runtime.SettingsSnapshot{
			Revision: 7,
			Server:   runtime.ServerSettings{Addr: ":8080", ActiveAddr: "127.0.0.1:8080", RestartRequired: true},
			Providers: []runtime.ProviderSettings{
				{Name: "p", Type: "openai", BaseURL: "http://p/v1", ModelAliases: []string{}, ReferencedBy: []string{}},
			},
			Models: []runtime.ModelAliasSettings{
				{Alias: "fast", Provider: "p", Model: "m", Name: "Fast", EffectiveContextWindow: 128000, ReferencedBy: []string{}},
			},
			Agent: runtime.AgentSettings{
				DefaultModel: "fast",
				MaxSteps:     5,
				Compaction:   runtime.CompactionSettings{Enabled: true, ReserveTokens: 10, KeepRecentTokens: 20},
				Subagents:    runtime.SubagentsSettings{MaxDepth: 2},
			},
			Tools: runtime.ToolsSettings{Shell: runtime.ShellSettings{DefaultTimeoutSec: 1, MaxTimeoutSec: 2, SpillRetentionDays: 3}},
		},
	}
	ts := newTestServer(t, svc)

	type routeCase struct {
		name   string
		method string
		path   string
		body   string
		call   string
		verify func(t *testing.T, call recordedCall)
	}
	routes := []routeCase{
		{name: "get settings", method: http.MethodGet, path: "/api/settings", call: "getSettings"},
		{
			name: "create provider", method: http.MethodPost, path: "/api/settings/providers?base_revision=7", call: "createProvider",
			body: `{"name":"p","type":"openai","base_url":"http://p/v1","auto_discover":true,"header_timeout_sec":1,"chunk_idle_timeout_sec":2,"api_key":{"action":"set","value":"secret"}}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.ProviderCreateRequest)
				if !ok || call.baseRevision != 7 || req.Name != "p" || req.Type != "openai" || req.BaseURL != "http://p/v1" || !req.AutoDiscover || req.HeaderTimeoutSec != 1 || req.ChunkIdleTimeoutSec != 2 || req.APIKey == nil {
					t.Fatalf("unexpected create provider request: %+v", call)
				}
			},
		},
		{
			name: "update provider", method: http.MethodPatch, path: "/api/settings/providers/p?base_revision=7", call: "updateProvider",
			body: `{"type":"openai","base_url":"http://p2/v1","auto_discover":false,"header_timeout_sec":3,"chunk_idle_timeout_sec":4,"api_key":{"action":"keep"}}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.ProviderUpdateRequest)
				if !ok || call.name != "p" || call.baseRevision != 7 || req.BaseURL != "http://p2/v1" || req.HeaderTimeoutSec != 3 || req.ChunkIdleTimeoutSec != 4 || req.APIKey == nil {
					t.Fatalf("unexpected update provider request: %+v", call)
				}
			},
		},
		{
			name: "delete provider", method: http.MethodDelete, path: "/api/settings/providers/p?base_revision=7", call: "deleteProvider",
			verify: func(t *testing.T, call recordedCall) {
				if call.name != "p" || call.baseRevision != 7 {
					t.Fatalf("unexpected delete provider request: %+v", call)
				}
			},
		},
		{
			name: "create model alias", method: http.MethodPost, path: "/api/settings/models?base_revision=7", call: "createModelAlias",
			body: `{"alias":"fast","provider":"p","model":"m","name":"Fast","context_window":1000}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.ModelCreateRequest)
				if !ok || call.baseRevision != 7 || req.Alias != "fast" || req.Provider != "p" || req.Model != "m" || req.Name != "Fast" || req.ContextWindow != 1000 {
					t.Fatalf("unexpected create alias request: %+v", call)
				}
			},
		},
		{
			name: "update model alias", method: http.MethodPatch, path: "/api/settings/models/fast?base_revision=7", call: "updateModelAlias",
			body: `{"provider":"p","model":"m2","name":"","context_window":0}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.ModelUpdateRequest)
				if !ok || call.name != "fast" || call.baseRevision != 7 || req.Provider != "p" || req.Model != "m2" || req.ContextWindow != 0 {
					t.Fatalf("unexpected update alias request: %+v", call)
				}
			},
		},
		{
			name: "delete model alias", method: http.MethodDelete, path: "/api/settings/models/fast?base_revision=7", call: "deleteModelAlias",
			verify: func(t *testing.T, call recordedCall) {
				if call.name != "fast" || call.baseRevision != 7 {
					t.Fatalf("unexpected delete alias request: %+v", call)
				}
			},
		},
		{
			name: "update model context", method: http.MethodPatch, path: "/api/settings/model-context?base_revision=7", call: "updateModelContextWindow",
			body: `{"model":"p/dynamic","context_window":4096}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.ModelContextUpdateRequest)
				if !ok || call.baseRevision != 7 || req.Model != "p/dynamic" || req.ContextWindow != 4096 {
					t.Fatalf("unexpected model context request: %+v", call)
				}
			},
		},
		{
			name: "update agent", method: http.MethodPatch, path: "/api/settings/agent?base_revision=7", call: "updateAgentSettings",
			body: `{"default_model":"fast","max_steps":5,"system_prompt":"s","append_system_prompt":"a","compaction":{"enabled":true,"reserve_tokens":10,"keep_recent_tokens":20,"model":""},"subagents":{"max_depth":2}}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.AgentUpdateRequest)
				if !ok || call.baseRevision != 7 || req.DefaultModel != "fast" || req.MaxSteps != 5 || req.SystemPrompt != "s" || req.AppendSystemPrompt != "a" || req.Compaction.Enabled == nil || !*req.Compaction.Enabled || req.Compaction.ReserveTokens != 10 || req.Compaction.KeepRecentTokens != 20 || req.Subagents.MaxDepth != 2 {
					t.Fatalf("unexpected update agent request: %+v", call)
				}
			},
		},
		{
			name: "update tools", method: http.MethodPatch, path: "/api/settings/tools?base_revision=7", call: "updateToolsSettings",
			body: `{"shell":{"default_timeout_sec":1,"max_timeout_sec":2,"spill_retention_days":3}}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.ToolsUpdateRequest)
				if !ok || call.baseRevision != 7 || req.Shell.DefaultTimeoutSec != 1 || req.Shell.MaxTimeoutSec != 2 || req.Shell.SpillRetentionDays != 3 {
					t.Fatalf("unexpected update tools request: %+v", call)
				}
			},
		},
		{
			name: "update server", method: http.MethodPatch, path: "/api/settings/server?base_revision=7", call: "updateServerSettings",
			body: `{"addr":":8080"}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.ServerUpdateRequest)
				if !ok || call.baseRevision != 7 || req.Addr != ":8080" {
					t.Fatalf("unexpected update server request: %+v", call)
				}
			},
		},
	}
	for _, tc := range routes {
		t.Run(tc.name, func(t *testing.T) {
			resp := doRequest(t, ts, tc.method, tc.path, tc.body)
			if resp.Status != http.StatusOK {
				t.Fatalf("%s %s status=%d body=%s", tc.method, tc.path, resp.Status, resp.Body)
			}
			if resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
			}
			if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
				t.Fatalf("Content-Type = %q, want JSON", resp.Header.Get("Content-Type"))
			}
			var got runtime.SettingsSnapshot
			if err := json.Unmarshal([]byte(resp.Body), &got); err != nil {
				t.Fatalf("decode snapshot: %v", err)
			}
			if !reflect.DeepEqual(got, svc.settings) {
				t.Fatalf("snapshot mismatch:\ngot:  %+v\nwant: %+v", got, svc.settings)
			}
			last := svc.lastCall()
			if last.path != tc.call {
				t.Fatalf("service call = %q, want %q", last.path, tc.call)
			}
			if tc.verify != nil {
				tc.verify(t, last)
			}
		})
	}

	svc.providerTest = runtime.ProviderTestResult{OK: true, Models: []runtime.DiscoveredModel{{ID: "m1", Name: "Model One", ContextWindow: 2000}}}
	testRoutes := []routeCase{
		{
			name: "test provider", method: http.MethodPost, path: "/api/settings/providers/test", call: "testProvider",
			body: `{"name":"p","type":"openai","base_url":"http://draft/v1","auto_discover":false,"header_timeout_sec":1,"chunk_idle_timeout_sec":2,"api_key":{"action":"keep"}}`,
			verify: func(t *testing.T, call recordedCall) {
				req, ok := call.settingsReq.(runtime.ProviderTestRequest)
				if !ok || req.Name != "p" || req.Type != "openai" || req.BaseURL != "http://draft/v1" || req.HeaderTimeoutSec != 1 || req.ChunkIdleTimeoutSec != 2 || req.APIKey == nil {
					t.Fatalf("unexpected test provider request: %+v", call.settingsReq)
				}
			},
		},
		{
			name: "discover provider", method: http.MethodPost, path: "/api/settings/providers/p/discover", call: "discoverProvider",
			verify: func(t *testing.T, call recordedCall) {
				if call.name != "p" {
					t.Fatalf("unexpected discover provider request: %+v", call)
				}
			},
		},
	}
	for _, tc := range testRoutes {
		t.Run(tc.name, func(t *testing.T) {
			resp := doRequest(t, ts, tc.method, tc.path, tc.body)
			if resp.Status != http.StatusOK {
				t.Fatalf("%s %s status=%d body=%s", tc.method, tc.path, resp.Status, resp.Body)
			}
			if resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
			}
			var got struct {
				OK     bool                      `json:"ok"`
				Models []runtime.DiscoveredModel `json:"models"`
				Error  string                    `json:"error"`
			}
			if err := json.Unmarshal([]byte(resp.Body), &got); err != nil {
				t.Fatalf("decode provider test result: %v", err)
			}
			if !got.OK || len(got.Models) != 1 || got.Models[0].ID != "m1" || got.Models[0].ContextWindow != 2000 || got.Error != "" {
				t.Fatalf("unexpected provider test result: %+v", got)
			}
			last := svc.lastCall()
			if last.path != tc.call {
				t.Fatalf("service call = %q, want %q", last.path, tc.call)
			}
			if tc.verify != nil {
				tc.verify(t, last)
			}
		})
	}
}

func TestSettingsMutationBaseRevisionValidation(t *testing.T) {
	svc := &fakeService{}
	ts := newTestServer(t, svc)
	invalidQueries := []struct {
		name  string
		query string
	}{
		{name: "missing", query: ""},
		{name: "empty", query: "?base_revision="},
		{name: "zero", query: "?base_revision=0"},
		{name: "duplicate", query: "?base_revision=1&base_revision=2"},
		{name: "duplicate same", query: "?base_revision=1&base_revision=1"},
		{name: "non-numeric", query: "?base_revision=abc"},
		{name: "negative", query: "?base_revision=-1"},
		{name: "decimal", query: "?base_revision=1.5"},
		{name: "overflow", query: "?base_revision=18446744073709551616"},
	}
	for _, tc := range invalidQueries {
		t.Run("parser/"+tc.name, func(t *testing.T) {
			before := svc.callCount()
			resp := doRequest(t, ts, http.MethodPost, "/api/settings/providers"+tc.query,
				`{"name":"p","type":"openai","base_url":"http://p/v1","api_key":{"action":"clear"}}`)
			if resp.Status != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d body=%s", resp.Status, resp.Body)
			}
			if resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
				t.Fatalf("unexpected headers: %v", resp.Header)
			}
			var body runtime.SettingsErrorBody
			if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
				t.Fatalf("decode error body: %v", err)
			}
			if body.Code != runtime.SettingsCodeValidationFailed || body.Field != "base_revision" || body.Message == "" {
				t.Fatalf("unexpected error body: %+v", body)
			}
			if got := svc.callCount(); got != before {
				t.Fatalf("service must not be called for invalid base_revision, calls=%d", got-before)
			}
		})
	}

	routes := []struct {
		name     string
		method   string
		basePath string
		body     string
	}{
		{name: "create provider", method: http.MethodPost, basePath: "/api/settings/providers", body: `{"name":"p","type":"openai","base_url":"http://p/v1","api_key":{"action":"clear"}}`},
		{name: "update provider", method: http.MethodPatch, basePath: "/api/settings/providers/p", body: `{"type":"openai","base_url":"http://p/v1","api_key":{"action":"keep"}}`},
		{name: "delete provider", method: http.MethodDelete, basePath: "/api/settings/providers/p"},
		{name: "sign out oauth", method: http.MethodDelete, basePath: "/api/settings/providers/p/oauth"},
		{name: "create model alias", method: http.MethodPost, basePath: "/api/settings/models", body: `{"alias":"fast","provider":"p","model":"m"}`},
		{name: "update model alias", method: http.MethodPatch, basePath: "/api/settings/models/fast", body: `{"provider":"p","model":"m"}`},
		{name: "delete model alias", method: http.MethodDelete, basePath: "/api/settings/models/fast"},
		{name: "update model context", method: http.MethodPatch, basePath: "/api/settings/model-context", body: `{"model":"p/dynamic","context_window":4096}`},
		{name: "update agent", method: http.MethodPatch, basePath: "/api/settings/agent", body: `{"default_model":"","max_steps":1,"compaction":{"enabled":true,"reserve_tokens":1,"keep_recent_tokens":2,"model":""},"subagents":{"max_depth":1}}`},
		{name: "update tools", method: http.MethodPatch, basePath: "/api/settings/tools", body: `{"shell":{"default_timeout_sec":1,"max_timeout_sec":2,"spill_retention_days":3}}`},
		{name: "update server", method: http.MethodPatch, basePath: "/api/settings/server", body: `{"addr":":8080"}`},
	}
	for _, route := range routes {
		t.Run(route.name+"/valid", func(t *testing.T) {
			resp := doRequest(t, ts, route.method, route.basePath+"?base_revision=12", route.body)
			if resp.Status != http.StatusOK {
				t.Fatalf("valid base_revision status=%d body=%s", resp.Status, resp.Body)
			}
			if last := svc.lastCall(); last.baseRevision != 12 {
				t.Fatalf("service did not receive base_revision: %+v", last)
			}
		})
	}
}

func TestSettingsEncodedLegacyPathNames(t *testing.T) {
	svc := &fakeService{providerTest: runtime.ProviderTestResult{OK: true, Models: []runtime.DiscoveredModel{}}}
	ts := newTestServer(t, svc)
	encoded := "legacy%20provider%2Fdyn%25%3F%23"
	want := "legacy provider/dyn%?#"
	cases := []struct {
		name    string
		method  string
		path    string
		body    string
		call    string
		baseRev uint64
	}{
		{
			name: "update provider", method: http.MethodPatch, path: "/api/settings/providers/" + encoded + "?base_revision=1", call: "updateProvider",
			body: `{"type":"openai","base_url":"http://p/v1","api_key":{"action":"keep"}}`, baseRev: 1,
		},
		{
			name: "delete provider", method: http.MethodDelete, path: "/api/settings/providers/" + encoded + "?base_revision=2", call: "deleteProvider", baseRev: 2,
		},
		{
			name: "discover provider", method: http.MethodPost, path: "/api/settings/providers/" + encoded + "/discover", call: "discoverProvider",
		},
		{
			name: "update model", method: http.MethodPatch, path: "/api/settings/models/" + encoded + "?base_revision=1", call: "updateModelAlias",
			body: `{"provider":"p","model":"m"}`, baseRev: 1,
		},
		{
			name: "delete model", method: http.MethodDelete, path: "/api/settings/models/" + encoded + "?base_revision=3", call: "deleteModelAlias", baseRev: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := doRequest(t, ts, tc.method, tc.path, tc.body)
			if resp.Status != http.StatusOK {
				t.Fatalf("%s %s status=%d body=%s", tc.method, tc.path, resp.Status, resp.Body)
			}
			last := svc.lastCall()
			if last.path != tc.call || last.name != want || last.baseRevision != tc.baseRev {
				t.Fatalf("decoded call mismatch: got %+v want path=%q name=%q baseRevision=%d", last, tc.call, want, tc.baseRev)
			}
		})
	}
}

func TestSettingsErrorsAndMalformedJSON(t *testing.T) {
	t.Run("malformed JSON is a JSON validation error", func(t *testing.T) {
		svc := &fakeService{}
		ts := newTestServer(t, svc)
		for _, tc := range []struct {
			name string
			body string
		}{
			{name: "malformed", body: `{bad`},
			{name: "trailing data", body: `{} {}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				resp := doRequest(t, ts, http.MethodPost, "/api/settings/providers?base_revision=1", tc.body)
				if resp.Status != http.StatusBadRequest {
					t.Fatalf("status=%d body=%s", resp.Status, resp.Body)
				}
				if resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
					t.Fatalf("unexpected headers: %v", resp.Header)
				}
				var body runtime.SettingsErrorBody
				if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
					t.Fatalf("decode error body: %v", err)
				}
				if body.Code != runtime.SettingsCodeValidationFailed || body.Message == "" || body.Field != "" {
					t.Fatalf("unexpected error body: %+v", body)
				}
			})
		}
		if svc.callCount() != 0 {
			t.Fatalf("malformed JSON must not reach the service, calls=%d", svc.callCount())
		}
	})

	t.Run("body base_revision fields are ignored", func(t *testing.T) {
		svc := &fakeService{}
		ts := newTestServer(t, svc)
		resp := doRequest(t, ts, http.MethodPost, "/api/settings/providers?base_revision=7",
			`{"base_revision":"bad","BASE_REVISION":-1,"name":"p","type":"openai","base_url":"http://p/v1","api_key":{"action":"clear"}}`)
		if resp.Status != http.StatusOK {
			t.Fatalf("body base_revision must not be scanned, status=%d body=%s", resp.Status, resp.Body)
		}
		if last := svc.lastCall(); last.path != "createProvider" || last.baseRevision != 7 {
			t.Fatalf("unexpected create provider call: %+v", last)
		}

		svc = &fakeService{providerTest: runtime.ProviderTestResult{OK: true, Models: []runtime.DiscoveredModel{}}}
		ts = newTestServer(t, svc)
		resp = doRequest(t, ts, http.MethodPost, "/api/settings/providers/test",
			`{"name":"p","type":"openai","base_url":"http://p/v1","api_key":{"action":"clear"},"base_revision":-1}`)
		if resp.Status != http.StatusOK {
			t.Fatalf("provider test must not require base_revision, status=%d body=%s", resp.Status, resp.Body)
		}
		if last := svc.lastCall(); last.path != "testProvider" {
			t.Fatalf("unexpected provider test call: %+v", last)
		}
	})

	t.Run("subagent validation errors map to field 422", func(t *testing.T) {
		svc := &fakeService{settingsErr: &runtime.SettingsError{
			Code:    runtime.SettingsCodeValidationFailed,
			Message: "agent.subagents.agents.reviewer.description is required",
			Field:   "agent.subagents.agents.reviewer.description",
		}}
		ts := newTestServer(t, svc)
		resp := doRequest(t, ts, http.MethodPatch, "/api/settings/agent?base_revision=3",
			`{"default_model":"","max_steps":1,"compaction":{"enabled":true,"reserve_tokens":1,"keep_recent_tokens":2,"model":""},"subagents":{"max_depth":0}}`)
		if resp.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status=%d body=%s", resp.Status, resp.Body)
		}
		var body runtime.SettingsErrorBody
		if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
			t.Fatalf("decode error body: %v", err)
		}
		if body.Code != runtime.SettingsCodeValidationFailed || body.Field != "agent.subagents.agents.reviewer.description" {
			t.Fatalf("unexpected subagent error body: %+v", body)
		}
	})

	t.Run("service error mapping", func(t *testing.T) {
		cases := []struct {
			name   string
			err    error
			status int
			want   runtime.SettingsErrorBody
			plain  string
		}{
			{
				name:   "revision conflict",
				err:    &runtime.SettingsError{Code: runtime.SettingsCodeRevisionConflict, Message: "config revision conflict"},
				status: http.StatusConflict,
				want:   runtime.SettingsErrorBody{Code: runtime.SettingsCodeRevisionConflict, Message: "config revision conflict"},
			},
			{
				name:   "in use",
				err:    &runtime.SettingsError{Code: runtime.SettingsCodeInUse, Message: "used", UsedBy: []string{"models.fast"}},
				status: http.StatusConflict,
				want:   runtime.SettingsErrorBody{Code: runtime.SettingsCodeInUse, Message: "used", UsedBy: []string{"models.fast"}},
			},
			{
				name:   "validation failed",
				err:    &runtime.SettingsError{Code: runtime.SettingsCodeValidationFailed, Message: "bad name", Field: "name"},
				status: http.StatusUnprocessableEntity,
				want:   runtime.SettingsErrorBody{Code: runtime.SettingsCodeValidationFailed, Message: "bad name", Field: "name"},
			},
			{
				name:   "not found",
				err:    &runtime.SettingsError{Code: runtime.SettingsCodeNotFound, Message: "missing"},
				status: http.StatusNotFound,
				want:   runtime.SettingsErrorBody{Code: runtime.SettingsCodeNotFound, Message: "missing"},
			},
			{
				name:   "internal",
				err:    errors.New("boom"),
				status: http.StatusInternalServerError,
				plain:  "boom\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				svc := &fakeService{settingsErr: tc.err}
				resp := doRequest(t, newTestServer(t, svc), http.MethodGet, "/api/settings", "")
				if resp.Status != tc.status {
					t.Fatalf("status=%d body=%s", resp.Status, resp.Body)
				}
				if resp.Header.Get("Cache-Control") != "no-store" {
					t.Fatalf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
				}
				if tc.plain != "" {
					if resp.Body != tc.plain || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
						t.Fatalf("expected plain internal error, got %q %q", resp.Header.Get("Content-Type"), resp.Body)
					}
					return
				}
				if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
					t.Fatalf("Content-Type = %q, want JSON", resp.Header.Get("Content-Type"))
				}
				var got runtime.SettingsErrorBody
				if err := json.Unmarshal([]byte(resp.Body), &got); err != nil {
					t.Fatalf("decode error body: %v", err)
				}
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("error body = %+v, want %+v", got, tc.want)
				}
			})
		}
	})

	t.Run("provider test route maps settings errors", func(t *testing.T) {
		svc := &fakeService{providerTestErr: &runtime.SettingsError{Code: runtime.SettingsCodeNotFound, Message: "provider not found"}}
		resp := doRequest(t, newTestServer(t, svc), http.MethodPost, "/api/settings/providers/ghost/discover", "")
		if resp.Status != http.StatusNotFound || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("status=%d headers=%v body=%s", resp.Status, resp.Header, resp.Body)
		}
		var body runtime.SettingsErrorBody
		if err := json.Unmarshal([]byte(resp.Body), &body); err != nil || body.Code != runtime.SettingsCodeNotFound || body.Message != "provider not found" {
			t.Fatalf("unexpected body: %s err=%v", resp.Body, err)
		}
	})

	t.Run("old model config route is gone", func(t *testing.T) {
		resp := doRequest(t, newTestServer(t, &fakeService{}), http.MethodPatch, "/api/config/models", `{"model":"fast","context_window":4096}`)
		if resp.Status != http.StatusNotFound || resp.Body != "404 page not found\n" || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatalf("unexpected old route response: %d %q %q", resp.Status, resp.Header.Get("Content-Type"), resp.Body)
		}
	})
}
