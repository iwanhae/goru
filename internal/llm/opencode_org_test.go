package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type capturedHeaderRequest struct {
	method        string
	path          string
	authorization string
	contentType   string
	accept        string
	orgID         []string
	extra         []string
}

func TestOpenCodeGoProviderSendsOrgHeaderForChatModelsAndQuota(t *testing.T) {
	var mu sync.Mutex
	var requests []capturedHeaderRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, capturedHeaderRequest{
			method:        r.Method,
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			contentType:   r.Header.Get("Content-Type"),
			accept:        r.Header.Get("Accept"),
			orgID:         r.Header.Values("x-opencode-org-id"),
		})
		mu.Unlock()
		switch r.URL.Path {
		case "/openai/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "model-1", "name": "Model One", "type": "chat", "limit": map[string]any{"context": 1000}}},
			})
		case "/v1/usage":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"usage": map[string]any{
					"rolling": map[string]any{"status": "ok", "percent": 10},
					"weekly":  map[string]any{"status": "ok", "percent": 20},
					"monthly": map[string]any{"status": "rate-limited", "percent": 100},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	p, err := NewOpenCodeGoProvider(OpenCodeGoConfig{
		BaseURL:    server.URL,
		APIKey:     "bearer-secret",
		OrgID:      "org-123",
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	if _, err := p.Chat(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: RoleUser, Content: "hi"}}}, nil); err != nil {
		t.Fatalf("chat: %v", err)
	}
	models, err := p.ListModels(context.Background())
	if err != nil || len(models) != 1 || models[0].ID != "model-1" {
		t.Fatalf("list models: %+v err=%v", models, err)
	}
	if _, err := p.Quota(context.Background()); err != nil {
		t.Fatalf("quota: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("expected 3 requests, got %+v", requests)
	}
	seen := map[string]bool{}
	for _, req := range requests {
		seen[req.path] = true
		if len(req.orgID) != 1 || req.orgID[0] != "org-123" {
			t.Fatalf("request %s org headers = %v", req.path, req.orgID)
		}
		if req.authorization != "Bearer bearer-secret" {
			t.Fatalf("request %s authorization = %q", req.path, req.authorization)
		}
	}
	for _, path := range []string{"/openai/v1/chat/completions", "/v1/models", "/v1/usage"} {
		if !seen[path] {
			t.Fatalf("missing request path %s", path)
		}
	}
	requests = nil
}

func TestOpenCodeGoProviderAPIKeyModeSendsNoOrgHeader(t *testing.T) {
	var mu sync.Mutex
	var requests []capturedHeaderRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, capturedHeaderRequest{
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			orgID:         r.Header.Values("x-opencode-org-id"),
		})
		mu.Unlock()
		switch r.URL.Path {
		case "/openai/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"m","type":"chat"}]}`))
		case "/v1/usage":
			_, _ = w.Write([]byte(`{"usage":{"rolling":{"status":"ok","percent":1},"weekly":{"status":"ok","percent":2},"monthly":{"status":"ok","percent":3}}}`))
		}
	}))
	defer server.Close()
	p, err := NewOpenCodeGoProvider(OpenCodeGoConfig{
		BaseURL:    server.URL + "/",
		APIKey:     "key-123",
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Quota(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, req := range requests {
		if len(req.orgID) != 0 {
			t.Fatalf("api key mode sent org header on %s: %v", req.path, req.orgID)
		}
		if req.authorization != "Bearer key-123" {
			t.Fatalf("unexpected authorization on %s: %q", req.path, req.authorization)
		}
	}
}

func TestOpenAIProviderExtraHeadersDoNotOverrideProtectedHeaders(t *testing.T) {
	var mu sync.Mutex
	var requests []capturedHeaderRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, capturedHeaderRequest{
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			contentType:   r.Header.Get("Content-Type"),
			accept:        r.Header.Get("Accept"),
			extra:         r.Header.Values("X-Custom-Header"),
		})
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
		}
	}))
	defer server.Close()
	headers := map[string]string{
		"X-Custom-Header": "custom",
		"Authorization":   "Bearer wrong",
		"Content-Type":    "text/plain",
	}
	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:      server.URL + "/v1",
		APIKey:       "real-key",
		HTTPClient:   server.Client(),
		ExtraHeaders: headers,
	})
	headers["X-Custom-Header"] = "mutated"
	if _, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("unexpected requests: %+v", requests)
	}
	for _, req := range requests {
		if req.authorization != "Bearer real-key" {
			t.Fatalf("authorization overridden on %s: %q", req.path, req.authorization)
		}
		if len(req.extra) != 1 || req.extra[0] != "custom" {
			t.Fatalf("extra header missing on %s: %v", req.path, req.extra)
		}
		if req.path == "/v1/chat/completions" && req.contentType != "application/json" {
			t.Fatalf("content-type overridden: %q", req.contentType)
		}
	}
}

func TestOpenCodeGoProviderRedactsBearerTokenInErrors(t *testing.T) {
	secret := "oauth" + "-" + "access" + "-token-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("rejected bearer " + secret))
	}))
	defer server.Close()
	p, err := NewOpenCodeGoProvider(OpenCodeGoConfig{
		BaseURL:       server.URL,
		APIKey:        secret,
		OrgID:         "org-1",
		HTTPClient:    server.Client(),
		HeaderTimeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.ListModels(context.Background())
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("list models error leaked token: %v", err)
	}
	_, err = p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("chat error leaked token: %v", err)
	}
	_, err = p.Quota(context.Background())
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("quota error leaked token: %v", err)
	}
}
