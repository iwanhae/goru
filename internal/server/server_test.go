package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"goru/internal/runtime"
)

type recordedCall struct {
	path          string
	id            string
	model         string
	patch         runtime.PatchSessionInput
	message       string
	instructions  string
	forceRefresh  bool
	contextWindow int
}

type fakeService struct {
	mu             sync.Mutex
	calls          []recordedCall
	reached        chan time.Time
	config         runtime.ConfigSnapshot
	updateModel    runtime.ModelContextUpdate
	updateModelErr error
	list           []runtime.SessionSummary
	create         runtime.SessionDetail
	createErr      error
	get            runtime.SessionDetail
	getErr         error
	patch          runtime.SessionSummary
	patchErr       error
	deleteErr      error
	cancelled      bool
	cancelErr      error
	compact        runtime.Compaction
	compactErr     error
	chatErr        error
	chatFn         func(ctx context.Context, onStart func(), onEvent func(runtime.Event)) error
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

func (f *fakeService) Config(_ context.Context, forceRefresh bool) runtime.ConfigSnapshot {
	f.record(recordedCall{path: "config", forceRefresh: forceRefresh})
	return f.config
}

func (f *fakeService) UpdateModelContextWindow(modelKey string, contextWindow int) (runtime.ModelContextUpdate, error) {
	f.record(recordedCall{path: "updateModel", model: modelKey, contextWindow: contextWindow})
	return f.updateModel, f.updateModelErr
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

func (f *fakeService) Chat(ctx context.Context, id, message string, onStart func(), onEvent func(runtime.Event)) error {
	f.record(recordedCall{path: "chat", id: id, message: message})
	if f.chatErr != nil {
		return f.chatErr
	}
	if f.chatFn != nil {
		return f.chatFn(ctx, onStart, onEvent)
	}
	return nil
}

func (f *fakeService) CompactSession(_ context.Context, id, instructions string) (runtime.Compaction, error) {
	f.record(recordedCall{path: "compact", id: id, instructions: instructions})
	return f.compact, f.compactErr
}

func (f *fakeService) CancelSession(id string) (bool, error) {
	f.record(recordedCall{path: "cancel", id: id})
	return f.cancelled, f.cancelErr
}

func decodeMessage(t *testing.T, raw string) runtime.Message {
	t.Helper()
	var msg runtime.Message
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatalf("decode message %s: %v", raw, err)
	}
	return msg
}

type testResponse struct {
	Status int
	Header http.Header
	Body   string
}

func newTestServer(t *testing.T, svc Service) *httptest.Server {
	t.Helper()
	handler, err := New(svc, "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return startHandler(t, handler)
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
	if body != "" {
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

func doChatStream(t *testing.T, ts *httptest.Server, path, body string) (testResponse, []string) {
	t.Helper()
	resp, err := ts.Client().Do(newTestRequest(t, ts, http.MethodPost, path, body))
	if err != nil {
		t.Fatalf("execute chat stream %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return testResponse{Status: resp.StatusCode, Header: resp.Header.Clone()}, sseEventTypes(t, resp.Body)
}

func sseEventTypes(t *testing.T, body io.Reader) []string {
	t.Helper()
	var types []string
	scanner := bufio.NewScanner(body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev runtime.Event
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("decode event %q: %v", line, err)
		}
		types = append(types, ev.Type)
	}
	return types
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

func TestEmbeddedIndexHTMLThemeKeyMatchesStorageThemeKey(t *testing.T) {
	storageSrc, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "state", "storage.ts"))
	if err != nil {
		t.Fatalf("read web/src/state/storage.ts: %v", err)
	}
	themeKeyDecl := regexp.MustCompile(`const THEME_KEY = ['"]([^'"]+)['"]`).FindSubmatch(storageSrc)
	if themeKeyDecl == nil {
		t.Fatalf("const THEME_KEY declaration not found in web/src/state/storage.ts")
	}

	rawHTML, err := fs.ReadFile(webDist, "web/dist/index.html")
	if err != nil {
		t.Fatalf("read embedded web/dist/index.html: %v", err)
	}
	html := string(rawHTML)

	itemCalls := regexp.MustCompile(`localStorage\.getItem\(['"]([^'"]+)['"]\)`).FindAllStringSubmatch(html, -1)
	if len(itemCalls) != 1 {
		t.Fatalf("expected exactly one localStorage.getItem call in the embedded index.html, got %d:\n%s", len(itemCalls), html)
	}
	if got, want := itemCalls[0][1], string(themeKeyDecl[1]); got != want {
		t.Fatalf("index.html theme key %q != THEME_KEY %q; update web/index.html to match web/src/state/storage.ts", got, want)
	}

	if inlineScripts := strings.Count(html, "<script>"); inlineScripts != 1 {
		t.Fatalf("expected exactly one inline <script> element in the embedded index.html, got %d:\n%s", inlineScripts, html)
	}
}

func TestConfigRoutesDelegateToService(t *testing.T) {
	svc := &fakeService{
		config: runtime.ConfigSnapshot{
			DefaultModel: "fast",
			Workdir:      "/work",
			HomeDir:      "/home",
			Tools:        []string{"read"},
			MaxSteps:     7,
			Models: []runtime.ModelOption{
				{ID: "fast", Name: "Fast", Provider: "p", Model: "m1", ContextWindow: 128000, ContextWindowDefault: true},
			},
		},
		updateModel: runtime.ModelContextUpdate{Model: "fast", ContextWindow: 4096},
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

	resp := doRequest(t, ts, http.MethodPatch, "/api/config/models", `{"model":"fast","context_window":4096}`)
	if resp.Status != http.StatusOK {
		t.Fatalf("PATCH /api/config/models status=%d body=%s", resp.Status, resp.Body)
	}
	var updated runtime.ModelContextUpdate
	if err := json.Unmarshal([]byte(resp.Body), &updated); err != nil {
		t.Fatalf("decode update response: %v", err)
	}
	if updated != svc.updateModel {
		t.Fatalf("update response mismatch: %+v", updated)
	}
	if last := svc.lastCall(); last.path != "updateModel" || last.model != "fast" || last.contextWindow != 4096 {
		t.Fatalf("unexpected update call: %+v", last)
	}

	before := svc.callCount()
	resp = doRequest(t, ts, http.MethodPatch, "/api/config/models", `{bad`)
	if resp.Status != http.StatusBadRequest || !strings.Contains(resp.Body, "invalid JSON body") {
		t.Fatalf("expected 400 for malformed JSON, got %d %q", resp.Status, resp.Body)
	}
	if got := svc.callCount(); got != before {
		t.Fatalf("service must not be called on malformed JSON, calls=%d", got)
	}

	svc.updateModelErr = fmt.Errorf("%w: unknown model", runtime.ErrInvalidModel)
	resp = doRequest(t, ts, http.MethodPatch, "/api/config/models", `{"model":"ghost","context_window":4096}`)
	if resp.Status != http.StatusBadRequest || !strings.Contains(resp.Body, "unknown model") {
		t.Fatalf("expected 400 for an invalid model update, got %d %q", resp.Status, resp.Body)
	}
}

func TestSessionRoutesDelegateToService(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeService{
		list: []runtime.SessionSummary{},
		create: runtime.SessionDetail{
			ID: "0123456789abcdef", Title: "", Model: "primary", Workdir: "/work",
			ContextWindow: 128000, ContextWindowDefault: true,
			CreatedAt: now, UpdatedAt: now, Messages: []runtime.Message{}, Compactions: []runtime.Compaction{},
		},
		get:       runtime.SessionDetail{ID: "sess1", Title: "Detail", Messages: []runtime.Message{decodeMessage(t, `{"role":"user","content":"hi"}`)}, Compactions: []runtime.Compaction{}},
		patch:     runtime.SessionSummary{ID: "sess1", Title: "Renamed", Model: "alt", CreatedAt: now, UpdatedAt: now},
		cancelled: true,
		compact:   runtime.Compaction{ID: "cmp1", Trigger: "manual", Summary: "summary", Timestamp: now},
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
	if created.ID != svc.create.ID || created.Messages == nil || created.Compactions == nil {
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
	if !strings.Contains(resp.Body, `"content":"hi"`) || !strings.Contains(resp.Body, `"compactions":[]`) {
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
	if resp.Status != http.StatusOK || !strings.Contains(resp.Body, `"trigger":"manual"`) {
		t.Fatalf("POST compact (empty body) status=%d body=%s", resp.Status, resp.Body)
	}
	if last := svc.lastCall(); last.path != "compact" || last.id != "sess1" || last.instructions != "" {
		t.Fatalf("unexpected compact call: %+v", last)
	}

	resp = doRequest(t, ts, http.MethodPost, "/api/sessions/sess1/compact", `{"instructions":"focus"}`)
	if resp.Status != http.StatusOK {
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
		{name: "running", err: fmt.Errorf("%w: %q", runtime.ErrSessionRunning, "abc"), status: http.StatusConflict},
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

func TestChatStreamsServiceEvents(t *testing.T) {
	svc := &fakeService{}
	svc.chatFn = func(ctx context.Context, onStart func(), onEvent func(runtime.Event)) error {
		if ctx == nil || ctx.Err() != nil {
			t.Errorf("expected live request context, got %v", ctx)
		}
		onStart()
		onEvent(runtime.Event{Type: "step_start", Step: 1})
		onEvent(runtime.Event{Type: "done"})
		return nil
	}
	ts := newTestServer(t, svc)

	resp, types := doChatStream(t, ts, "/api/sessions/abc/chat", `{"message":"hello"}`)
	if resp.Status != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 200 text/event-stream, got %d %q", resp.Status, resp.Header.Get("Content-Type"))
	}
	if strings.Join(types, ",") != "step_start,done" {
		t.Fatalf("unexpected SSE events: %v", types)
	}
	if resp.Header.Get("Cache-Control") != "no-cache" || resp.Header.Get("Connection") != "keep-alive" {
		t.Fatalf("expected the functional SSE headers Cache-Control: no-cache and Connection: keep-alive, got %v", resp.Header)
	}
	if last := svc.lastCall(); last.path != "chat" || last.id != "abc" || last.message != "hello" {
		t.Fatalf("unexpected chat call: %+v", last)
	}
}

func TestChatRunIsCancelledWhenTheClientDisconnects(t *testing.T) {
	const tolerance = 10 * shortReadTimeout
	entered := make(chan struct{}, 1)
	observed := make(chan error, 1)
	svc := &fakeService{}
	svc.chatFn = func(ctx context.Context, onStart func(), _ func(runtime.Event)) error {
		onStart()
		entered <- struct{}{}
		select {
		case <-ctx.Done():
		case <-t.Context().Done():
		}
		observed <- ctx.Err()
		return ctx.Err()
	}
	ts := newTestServer(t, svc)
	conn := dialTestServer(t, ts.Listener.Addr().String())

	writeRequest(t, conn, rawChatRequest(`{"message":"hello"}`))
	select {
	case <-entered:
	case <-time.After(tolerance):
		t.Fatalf("the run did not start within %v", tolerance)
	}
	_ = conn.Close()

	select {
	case err := <-observed:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the run must see the request context cancelled once the client disconnects, got %v", err)
		}
	case <-time.After(tolerance):
		t.Fatalf("the request context was not cancelled within %v after the client disconnected: the request context must reach the run", tolerance)
	}
	if last := svc.lastCall(); last.path != "chat" || last.id != "abc" {
		t.Fatalf("unexpected chat call: %+v", last)
	}
}

func TestChatReportsPreStreamErrorsAndKeepsStartedStreams(t *testing.T) {
	svc := &fakeService{}
	svc.chatFn = func(_ context.Context, onStart func(), _ func(runtime.Event)) error {
		return fmt.Errorf("%w: %q", runtime.ErrSessionRunning, "abc")
	}
	ts := newTestServer(t, svc)
	resp := doRequest(t, ts, http.MethodPost, "/api/sessions/abc/chat", `{"message":"hello"}`)
	if resp.Status != http.StatusConflict || strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 409 before stream start, got %d %q", resp.Status, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(resp.Body, "already running") {
		t.Fatalf("expected service error text, got %q", resp.Body)
	}

	svc.chatErr = nil
	svc.chatFn = func(_ context.Context, onStart func(), onEvent func(runtime.Event)) error {
		return fmt.Errorf("%w: message is required", runtime.ErrInvalidInput)
	}
	resp = doRequest(t, ts, http.MethodPost, "/api/sessions/abc/chat", `{"message":"   "}`)
	if resp.Status != http.StatusBadRequest || strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 400 plain-text error for a blank message, got %d %q", resp.Status, resp.Header.Get("Content-Type"))
	}

	svc.chatErr = nil
	svc.chatFn = func(_ context.Context, onStart func(), onEvent func(runtime.Event)) error {
		onStart()
		onEvent(runtime.Event{Type: "error", Error: "boom"})
		return errors.New("boom")
	}
	resp, types := doChatStream(t, ts, "/api/sessions/abc/chat", `{"message":"hello"}`)
	if resp.Status != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("started stream must stay 200 SSE, got %d %q", resp.Status, resp.Header.Get("Content-Type"))
	}
	if strings.Join(types, ",") != "error" {
		t.Fatalf("unexpected SSE events: %v", types)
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

func TestAPIServesAnyHostOriginAndFetchSite(t *testing.T) {
	svc := &fakeService{list: []runtime.SessionSummary{}}
	ts := newTestServer(t, svc)

	crossSiteBrowser := http.Header{}
	crossSiteBrowser.Set("Origin", "http://attacker.example")
	crossSiteBrowser.Set("Sec-Fetch-Site", "cross-site")
	probes := []struct {
		name   string
		host   string
		header http.Header
	}{
		{name: "foreign hostname", host: "attacker.example:8080"},
		{name: "lookalike hostname", host: "127.0.0.1.evil.example:8080"},
		{name: "lan address", host: "192.168.0.10:8080"},
		{name: "ipv6", host: "[fd00::1]:8080"},
		{name: "cross origin", header: http.Header{"Origin": {"http://attacker.example"}}},
		{name: "opaque origin", header: http.Header{"Origin": {"null"}}},
		{name: "cross-site", header: http.Header{"Sec-Fetch-Site": {"cross-site"}}},
		{name: "same-site", header: http.Header{"Sec-Fetch-Site": {"same-site"}}},
		{name: "everything at once", host: "attacker.example:8080", header: crossSiteBrowser},
	}
	for _, probe := range probes {
		req := newTestRequest(t, ts, http.MethodGet, "/api/sessions", "")
		req.Host = probe.host
		for key, values := range probe.header {
			req.Header[key] = values
		}
		resp := executeRequest(t, ts, req)
		if resp.Status != http.StatusOK || strings.TrimSpace(resp.Body) != "[]" {
			t.Errorf("%s: expected the request to be served normally, got %d %q", probe.name, resp.Status, resp.Body)
		}
	}
	if got := svc.callCount(); got != len(probes) {
		t.Fatalf("every probe must reach the service, got %d of %d calls", got, len(probes))
	}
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
	running := fmt.Errorf("%w: %q", runtime.ErrSessionRunning, "abc")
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
		{name: "invalid input", method: http.MethodPatch, path: "/api/config/models", body: `{"model":"fast"}`, status: http.StatusBadRequest, message: "context_window is required\n"},
		{name: "unknown session id", setup: func(svc *fakeService) { svc.getErr = notFound }, method: http.MethodGet, path: "/api/sessions/abc", status: http.StatusNotFound, message: notFound.Error() + "\n"},
		{name: "unknown api path", method: http.MethodGet, path: "/api/nonexistent", status: http.StatusNotFound, message: "404 page not found\n"},
		{name: "missing asset", method: http.MethodGet, path: "/assets/does-not-exist.js", status: http.StatusNotFound, message: "404 page not found\n"},
		{name: "method not allowed", method: http.MethodPost, path: "/", status: http.StatusMethodNotAllowed, message: "method not allowed\n"},
		{name: "session running", setup: func(svc *fakeService) { svc.chatErr = running }, method: http.MethodPost, path: "/api/sessions/abc/chat", body: `{"message":"hello"}`, status: http.StatusConflict, message: running.Error() + "\n"},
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
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/sessions/abc/chat", strings.NewReader(`{"message":"hello"}`))
		staticServer(svc, fstest.MapFS{}).routes().ServeHTTP(nonFlushingWriter{recorder}, req)
		resp := testResponse{Status: recorder.Code, Header: recorder.Header(), Body: recorder.Body.String()}
		assertPlainErrorResponse(t, resp, http.StatusInternalServerError, "streaming unsupported\n")
		if svc.callCount() != 0 {
			t.Fatalf("service must not be called without streaming support: %+v", svc.lastCall())
		}
	})
}

func TestNetHTTPWrittenStatusesAndHeaders(t *testing.T) {
	staticFS := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte(`<div id="root"></div>`)},
		"file.txt":   &fstest.MapFile{Data: []byte("hello world")},
	}
	ts := newStaticTestServer(t, &fakeService{list: []runtime.SessionSummary{}}, staticFS)
	client := *ts.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	do := func(method, path string, headers map[string]string) testResponse {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, nil)
		if err != nil {
			t.Fatalf("build request %s %s: %v", method, path, err)
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("execute %s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s %s: %v", method, path, err)
		}
		return testResponse{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: string(raw)}
	}

	cases := []struct {
		name       string
		path       string
		headers    map[string]string
		status     int
		body       string
		location   string
		contentRan string
		nosniff    bool
	}{
		{name: "206 satisfied range", path: "/file.txt", headers: map[string]string{"Range": "bytes=0-4"}, status: http.StatusPartialContent, body: "hello", contentRan: "bytes 0-4/11"},
		{name: "412 failing If-Match", path: "/file.txt", headers: map[string]string{"If-Match": `"nope"`}, status: http.StatusPreconditionFailed},
		{name: "416 unsatisfiable range", path: "/file.txt", headers: map[string]string{"Range": "bytes=99-100"}, status: http.StatusRequestedRangeNotSatisfiable, body: "invalid range: failed to overlap\n", contentRan: "bytes */11", nosniff: true},
		{name: "416 malformed range", path: "/file.txt", headers: map[string]string{"Range": "bytes=not-a-range"}, status: http.StatusRequestedRangeNotSatisfiable, body: "invalid range\n", nosniff: true},
		{name: "301 index redirect", path: "/index.html", status: http.StatusMovedPermanently, location: "./"},
		{name: "301 static file trailing slash", path: "/file.txt/", status: http.StatusMovedPermanently, location: "../file.txt"},
		{name: "304 If-None-Match star", path: "/file.txt", headers: map[string]string{"If-None-Match": "*"}, status: http.StatusNotModified},
		{name: "307 mux cleans path", path: "/api//sessions", status: http.StatusTemporaryRedirect, body: "<a href=\"/api/sessions\">Temporary Redirect</a>.\n\n", location: "/api/sessions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := do(http.MethodGet, tc.path, tc.headers)
			if resp.Status != tc.status {
				t.Fatalf("GET %s status = %d, want %d (body %q)", tc.path, resp.Status, tc.status, resp.Body)
			}
			if resp.Body != tc.body {
				t.Fatalf("GET %s body = %q, want %q", tc.path, resp.Body, tc.body)
			}
			if got := resp.Header.Get("Location"); got != tc.location {
				t.Fatalf("GET %s Location = %q, want %q", tc.path, got, tc.location)
			}
			if got := resp.Header.Get("Content-Range"); got != tc.contentRan {
				t.Fatalf("GET %s Content-Range = %q, want %q", tc.path, got, tc.contentRan)
			}
			gotNosniff := resp.Header.Get("X-Content-Type-Options") == "nosniff"
			if gotNosniff != tc.nosniff {
				t.Fatalf("GET %s X-Content-Type-Options = %q, want nosniff=%v", tc.path, resp.Header.Get("X-Content-Type-Options"), tc.nosniff)
			}
			if resp.Status == http.StatusTemporaryRedirect && !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
				t.Fatalf("GET %s mux redirect must carry an HTML body content type, got %q", tc.path, resp.Header.Get("Content-Type"))
			}
		})
	}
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
		create: runtime.SessionDetail{Messages: []runtime.Message{}, Compactions: []runtime.Compaction{}},
	}
	ts := newTestServer(t, svc)

	cases := []struct {
		name        string
		contentType string
		body        string
		status      int
	}{
		{name: "text/plain json", contentType: "text/plain", body: `{"model":"alt"}`, status: http.StatusCreated},
		{name: "form encoded json", contentType: "application/x-www-form-urlencoded", body: `{"model":"alt"}`, status: http.StatusCreated},
		{name: "charset suffix", contentType: "application/json; charset=utf-8", body: `{"model":"alt"}`, status: http.StatusCreated},
		{name: "body without content type", contentType: "", body: `{"model":"alt"}`, status: http.StatusCreated},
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
	if got := svc.callCount(); got != 4 {
		t.Fatalf("only the valid requests may reach the service, got %d calls", got)
	}

	missing := doRequest(t, ts, http.MethodPatch, "/api/config/models", `{"model":"fast"}`)
	if missing.Status != http.StatusBadRequest || !strings.Contains(missing.Body, "context_window is required") {
		t.Fatalf("expected 400 when context_window is omitted, got %d %q", missing.Status, missing.Body)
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
