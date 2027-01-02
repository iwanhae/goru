package opencode

import (
	"context"
	"errors"
	"goru/core/llm"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type openCodeGoRequest struct {
	method string
	path   string
	auth   string
	agent  string
	sess   string
}

func TestProviderPathsHeadersModelsAndQuota(t *testing.T) {
	const apiKey = "sk-test-SECRETVALUE123"
	var requests []openCodeGoRequest
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, openCodeGoRequest{
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
			agent:  r.Header.Get("User-Agent"),
			sess:   r.Header.Get("x-opencode-session"),
		})
		switch r.URL.Path {
		case "/gateway/go/openai/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			writeBody(t, w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
			writeBody(t, w, "data: [DONE]\n\n")
		case "/gateway/go/v1/models":
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"data":[
				{"id":"zeta","name":"Zeta","type":"chat","limit":{"context":1000000}},
				{"id":"alpha","type":"chat"},
				{"id":"no-type"},
				{"id":"decision","type":"decision"},
				{"id":"embed","type":"embedding"}
			]}`)
		case "/gateway/go/v1/usage":
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"usage":{
				"rolling":{"status":"ok","percent":130,"resetsAt":"2026-11-21T15:00:00.000Z"},
				"weekly":{"status":"rate-limited","percent":100,"resetsAt":"2026-11-23T00:00:00.000Z"},
				"monthly":{"status":"ok","percent":-4}
			}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	p, err := NewProvider(Config{
		BaseURL:   ts.URL + "/gateway/go/",
		APIKey:    apiKey,
		UserAgent: "goru/1.0",
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}

	resp, err := p.Chat(context.Background(), llm.ChatRequest{
		Model:     "deepseek-v4.1-flash",
		SessionID: "0123456789abcdef",
		Messages:  []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
	}, nil)
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if resp.Message.Content != "ok" {
		t.Fatalf("unexpected chat content: %q", resp.Message.Content)
	}

	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if len(models) != 2 || models[0].ID != "alpha" || models[1].ID != "zeta" {
		t.Fatalf("unexpected filtered models: %+v", models)
	}
	if models[0].Name != "" || models[0].ContextWindow != 0 || models[1].Name != "Zeta" || models[1].ContextWindow != 1000000 {
		t.Fatalf("unexpected model metadata: %+v", models)
	}

	quota, err := p.Quota(context.Background())
	if err != nil {
		t.Fatalf("quota: %v", err)
	}
	if len(quota.Windows) != 3 {
		t.Fatalf("expected 3 quota windows, got %+v", quota.Windows)
	}
	if quota.Windows[0].Key != "rolling" || quota.Windows[0].Label != "5-hour" || quota.Windows[0].UsedPct != 100 || quota.Windows[0].Limited {
		t.Fatalf("unexpected rolling window: %+v", quota.Windows[0])
	}
	if quota.Windows[0].ResetsAt == nil || !quota.Windows[0].ResetsAt.Equal(time.Date(2026, 11, 21, 15, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected rolling reset: %v", quota.Windows[0].ResetsAt)
	}
	if quota.Windows[1].Key != "weekly" || quota.Windows[1].UsedPct != 100 || !quota.Windows[1].Limited {
		t.Fatalf("unexpected weekly window: %+v", quota.Windows[1])
	}
	if quota.Windows[2].Key != "monthly" || quota.Windows[2].UsedPct != 0 || quota.Windows[2].ResetsAt != nil {
		t.Fatalf("unexpected monthly window: %+v", quota.Windows[2])
	}

	if len(requests) != 3 {
		t.Fatalf("expected 3 requests, got %+v", requests)
	}
	wantPaths := []string{"/gateway/go/openai/v1/chat/completions", "/gateway/go/v1/models", "/gateway/go/v1/usage"}
	for i, req := range requests {
		if req.path != wantPaths[i] {
			t.Errorf("request %d path = %q, want %q", i, req.path, wantPaths[i])
		}
		if req.auth != "Bearer "+apiKey {
			t.Errorf("request %d auth = %q", i, req.auth)
		}
		if req.agent != "goru/1.0" {
			t.Errorf("request %d User-Agent = %q, want goru/1.0", i, req.agent)
		}
	}
	if requests[0].sess != "0123456789abcdef" {
		t.Fatalf("chat session header = %q", requests[0].sess)
	}
	if requests[1].sess != "" || requests[2].sess != "" {
		t.Fatalf("models and usage requests must not send a session header: %+v", requests[1:])
	}
}

func TestProviderQuotaFailures(t *testing.T) {
	const secret = "sk-test-SECRETVALUE123"
	cases := []struct {
		name     string
		status   int
		body     string
		wantCode string
		wantText string
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, body: `{"error":{"message":"bad key ` + secret + `"}}`, wantCode: llm.QuotaErrorUnauthorized, wantText: "bad key ***"},
		{name: "forbidden", status: http.StatusForbidden, body: `{"error":{"message":"OpenCode Go subscription required."}}`, wantCode: llm.QuotaErrorUnauthorized, wantText: "OpenCode Go subscription required."},
		{name: "unavailable", status: http.StatusServiceUnavailable, body: "upstream down", wantCode: llm.QuotaErrorUnavailable, wantText: "HTTP 503"},
		{name: "invalid json", status: http.StatusOK, body: `{broken`, wantCode: llm.QuotaErrorInvalidResponse, wantText: "decode quota response"},
		{name: "unexpected status", status: http.StatusOK, body: `{"usage":{"rolling":{"status":"paused","percent":1},"weekly":{"status":"ok","percent":0},"monthly":{"status":"ok","percent":0}}}`, wantCode: llm.QuotaErrorInvalidResponse, wantText: "unexpected status"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				writeBody(t, w, tc.body)
			}))
			defer ts.Close()
			p, err := NewProvider(Config{BaseURL: ts.URL, APIKey: secret, UserAgent: "goru/1.0"})
			if err != nil {
				t.Fatalf("new provider: %v", err)
			}
			_, err = p.Quota(context.Background())
			var quotaErr *llm.QuotaError
			if !errors.As(err, &quotaErr) {
				t.Fatalf("expected *llm.QuotaError, got %T %v", err, err)
			}
			if quotaErr.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q", quotaErr.Code, tc.wantCode)
			}
			if !strings.Contains(quotaErr.Message, tc.wantText) {
				t.Fatalf("message %q must contain %q", quotaErr.Message, tc.wantText)
			}
			if strings.Contains(quotaErr.Message, secret) {
				t.Fatalf("message leaked the API key: %q", quotaErr.Message)
			}
		})
	}
}

func TestOpenAIProviderSessionHeaderDefaultsToAbsent(t *testing.T) {
	var gotSession string
	var gotAgent string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSession = r.Header.Get("x-opencode-session")
		gotAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer ts.Close()
	p := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: ts.URL})
	if _, err := p.Chat(context.Background(), llm.ChatRequest{Model: "m", SessionID: "s1"}, nil); err != nil {
		t.Fatalf("chat: %v", err)
	}
	if gotSession != "" {
		t.Fatalf("generic openai provider must not send a session header, got %q", gotSession)
	}
	if gotAgent == "" {
		t.Fatal("expected the default HTTP client User-Agent when none is configured")
	}
}

func writeBody(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatalf("write response body: %v", err)
	}
}
