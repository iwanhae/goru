package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func writeBody(t *testing.T, w io.Writer, text string) {
	t.Helper()
	if _, err := io.WriteString(w, text); err != nil {
		t.Errorf("write mock response: %v", err)
	}
}

func TestOpenAIProviderSSEStream(t *testing.T) {
	var sawStreamTrue bool
	var sawIncludeUsage bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if s, ok := req["stream"].(bool); ok && s {
			sawStreamTrue = true
		}
		if so, ok := req["stream_options"].(map[string]any); ok {
			if inc, ok := so["include_usage"].(bool); ok && inc {
				sawIncludeUsage = true
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"delta":{"reasoning_content":"Let me "}}]}`,
			`{"choices":[{"delta":{"reasoning_content":"check."}}]}`,
			`{"choices":[{"delta":{"content":"Hello "}}]}`,
			`{"choices":[{"delta":{"content":"world!"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_abc","type":"function","function":{"name":"bash","arguments":"{\"com"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"mand\":\"ls\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_def","type":"function","function":{"name":"read","arguments":"{\"path\":\"a.go\"}"}}]}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":34,"total_tokens":154}}`,
		}
		for _, c := range chunks {
			writeBody(t, w, "data: "+c+"\n\n")
			flusher.Flush()
		}
		writeBody(t, w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{BaseURL: ts.URL})
	var gotReasoning, gotContent strings.Builder
	resp, err := p.Chat(context.Background(), ChatRequest{
		Model:    "test-model",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	}, func(d StreamDelta) {
		gotReasoning.WriteString(d.Reasoning)
		gotContent.WriteString(d.Content)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !sawStreamTrue {
		t.Fatalf("expected request body to include stream=true")
	}
	if !sawIncludeUsage {
		t.Fatalf("expected request body to include stream_options.include_usage=true")
	}
	if resp.Usage.PromptTokens != 120 || resp.Usage.CompletionTokens != 34 || resp.Usage.TotalTokens != 154 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
	if gotReasoning.String() != "Let me check." || resp.Message.Reasoning != "Let me check." {
		t.Fatalf("reasoning mismatch: delta=%q msg=%q", gotReasoning.String(), resp.Message.Reasoning)
	}
	if gotContent.String() != "Hello world!" || resp.Message.Content != "Hello world!" {
		t.Fatalf("content mismatch: delta=%q msg=%q", gotContent.String(), resp.Message.Content)
	}
	if len(resp.Message.ToolCalls) != 2 {
		t.Fatalf("expected 2 tool calls, got %+v", resp.Message.ToolCalls)
	}
	if resp.Message.ToolCalls[0].ID != "call_abc" || resp.Message.ToolCalls[0].Name != "bash" || resp.Message.ToolCalls[0].Arguments != `{"command":"ls"}` {
		t.Fatalf("unexpected first tool call: %+v", resp.Message.ToolCalls[0])
	}
	if resp.Message.ToolCalls[1].ID != "call_def" || resp.Message.ToolCalls[1].Name != "read" || resp.Message.ToolCalls[1].Arguments != `{"path":"a.go"}` {
		t.Fatalf("unexpected second tool call: %+v", resp.Message.ToolCalls[1])
	}
}

func TestOpenAIProviderReasoningField(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeBody(t, w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"thinking...\"}}]}\n\n")
		writeBody(t, w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\n")
		writeBody(t, w, "data: [DONE]\n\n")
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{BaseURL: ts.URL})
	var reasoning, content string
	resp, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, func(d StreamDelta) {
		reasoning += d.Reasoning
		content += d.Content
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reasoning != "thinking..." || resp.Message.Reasoning != "thinking..." {
		t.Fatalf("reasoning mismatch: %q / %q", reasoning, resp.Message.Reasoning)
	}
	if content != "done" || resp.Message.Content != "done" {
		t.Fatalf("content mismatch: %q / %q", content, resp.Message.Content)
	}
}

func TestOpenAIProviderJSONFallback(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, `{"choices":[{"message":{"role":"assistant","content":"fallback ok","reasoning_content":"why"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{BaseURL: ts.URL})
	var deltas []StreamDelta
	resp, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, func(d StreamDelta) {
		deltas = append(deltas, d)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Message.Content != "fallback ok" || resp.Message.Reasoning != "why" {
		t.Fatalf("unexpected message: %+v", resp.Message)
	}
	if resp.Usage.TotalTokens != 15 || resp.Usage.PromptTokens != 10 || resp.Usage.CompletionTokens != 5 {
		t.Fatalf("unexpected JSON usage: %+v", resp.Usage)
	}
	if len(deltas) != 1 || deltas[0].Content != "fallback ok" || deltas[0].Reasoning != "why" {
		t.Fatalf("unexpected deltas: %+v", deltas)
	}
}

func TestOpenAIProviderPassesToolCallIDsThroughVerbatim(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		body        string
	}{
		{
			name:        "json body",
			contentType: "application/json",
			body:        `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_2","type":"function","function":{"name":"write","arguments":"{}"}},{"type":"function","function":{"name":"read","arguments":"{}"}}]}}]}`,
		},
		{
			name:        "sse stream",
			contentType: "text/event-stream",
			body: "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_2\",\"type\":\"function\",\"function\":{\"name\":\"write\",\"arguments\":\"{}\"}}]}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":1,\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}]}\n\n" +
				"data: [DONE]\n\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewOpenAIProvider(OpenAIConfig{
				BaseURL:    "http://upstream/v1",
				HTTPClient: &http.Client{Transport: upstream(http.StatusOK, tc.contentType, servedBody(tc.body))},
			})
			resp, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
			if err != nil {
				t.Fatalf("chat: %v", err)
			}
			if got, want := toolCallIDs(resp.Message.ToolCalls), "call_2,"; got != want {
				t.Fatalf("a tool call id must reach the caller exactly as sent, an omitted id included, got %q want %q: %+v", got, want, resp.Message.ToolCalls)
			}
		})
	}
}

func toolCallIDs(calls []ToolCall) string {
	ids := make([]string, len(calls))
	for i, call := range calls {
		ids[i] = call.ID
	}
	return strings.Join(ids, ",")
}

func TestOpenAIProviderStreamCancel(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		writeBody(t, w, "data: {\"choices\":[{\"delta\":{\"content\":\"part1\"}}]}\n\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	p := NewOpenAIProvider(OpenAIConfig{BaseURL: ts.URL})
	_, err := p.Chat(ctx, ChatRequest{Model: "m"}, func(d StreamDelta) {
		if d.Content == "part1" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}

func TestOpenAIProviderHeaderTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(250 * time.Millisecond):
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"choices":[{"message":{"role":"assistant","content":"late"}}]}`)
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:       ts.URL,
		HeaderTimeout: 50 * time.Millisecond,
	})
	_, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "timeout") {
		t.Fatalf("expected header timeout error, got: %v", err)
	}
}

func TestOpenAIProviderChunkIdleTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		writeBody(t, w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
		flusher.Flush()
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:          ts.URL,
		ChunkIdleTimeout: 60 * time.Millisecond,
	})
	_, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
	if err == nil || !strings.Contains(err.Error(), "idle timeout") {
		t.Fatalf("expected stream idle timeout error, got: %v", err)
	}
}

func TestOpenAIProviderChunkIdleTimeoutResetsOnActivity(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		parts := []string{"a", "b", "c", "d"}
		for i, part := range parts {
			if i > 0 {
				time.Sleep(30 * time.Millisecond)
			}
			writeBody(t, w, fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", part))
			flusher.Flush()
		}
		writeBody(t, w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:          ts.URL,
		ChunkIdleTimeout: 80 * time.Millisecond,
	})
	resp, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
	if err != nil {
		t.Fatalf("expected stream to succeed with active chunks, got: %v", err)
	}
	if resp.Message.Content != "abcd" {
		t.Fatalf("unexpected content: %q", resp.Message.Content)
	}
}

func TestOpenAIProviderListModels(t *testing.T) {
	var gotPath, gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, `{"object":"list","data":[{"id":"gemma4:cloud"},{"id":"deepseek-v4.1-flash:cloud"},{"id":"gemma4:cloud"},{"id":""}]}`)
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{BaseURL: ts.URL + "/v1", APIKey: "tok"})
	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if gotPath != "/v1/models" {
		t.Fatalf("path = %q, want /v1/models", gotPath)
	}
	if gotAuth != "Bearer tok" {
		t.Fatalf("auth = %q, want Bearer tok", gotAuth)
	}
	want := "deepseek-v4.1-flash:cloud,gemma4:cloud"
	gotIDs := make([]string, len(models))
	for i, model := range models {
		gotIDs[i] = model.ID
	}
	if got := strings.Join(gotIDs, ","); got != want {
		t.Fatalf("models = %q, want %q", got, want)
	}
}

func TestIsContextOverflowError(t *testing.T) {
	cases := []struct {
		err  string
		want bool
	}{
		{"openai provider: HTTP 400: This model's maximum context length is 8192 tokens", true},
		{"openai provider: HTTP 400: context_length_exceeded", true},
		{"openai provider: HTTP 400: prompt is too long: 150000 tokens > 128000", true},
		{"openai provider: HTTP 413: request too large", true},
		{"openai provider: HTTP 429: rate limit exceeded", false},
		{"openai provider: HTTP 429: rate limit exceeded: context length quota", false},
		{"openai provider: HTTP 429: too many requests", false},
		{"openai provider: HTTP 500: internal server error", false},
	}
	for _, tc := range cases {
		if got := IsContextOverflowError(errors.New(tc.err)); got != tc.want {
			t.Errorf("IsContextOverflowError(%q) = %v, want %v", tc.err, got, tc.want)
		}
	}
	if IsContextOverflowError(nil) {
		t.Errorf("expected false for nil error")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type errReader struct {
	err error
}

func (r errReader) Read([]byte) (int, error) {
	return 0, r.err
}

func servedBody(text string) io.ReadCloser {
	return io.NopCloser(strings.NewReader(text))
}

func failingBody(text string, err error) io.ReadCloser {
	return io.NopCloser(io.MultiReader(strings.NewReader(text), errReader{err}))
}

func upstream(status int, contentType string, body io.ReadCloser) roundTripFunc {
	return func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {contentType}},
			Body:       body,
		}, nil
	}
}

func failingTransport(err error) roundTripFunc {
	return func(*http.Request) (*http.Response, error) {
		return nil, err
	}
}

func TestOpenAIProviderRedactsAPIKeyInUpstreamErrors(t *testing.T) {
	const secret = "sk-test-SECRETVALUE123"
	bodyReadErr := errors.New("upstream body read failed for " + secret)
	transportErr := errors.New("dial refused, credential " + secret + " unknown")
	chat := func(p *OpenAIProvider) error {
		_, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
		return err
	}
	listModels := func(p *OpenAIProvider) error {
		_, err := p.ListModels(context.Background())
		return err
	}
	unauthorized := `{"error":{"message":"Incorrect API key provided: ` + secret + `"}}`

	cases := []struct {
		name          string
		call          func(*OpenAIProvider) error
		roundTrip     roundTripFunc
		wantMarker    string
		wantRedacted  bool
		wantErrIs     error
		wantSyntaxErr bool
	}{
		{
			name:         "request failed",
			call:         chat,
			roundTrip:    failingTransport(transportErr),
			wantMarker:   "request failed",
			wantRedacted: true,
			wantErrIs:    transportErr,
		},
		{
			name:         "http status snippet",
			call:         chat,
			roundTrip:    upstream(http.StatusUnauthorized, "application/json", servedBody(unauthorized)),
			wantMarker:   "HTTP 401",
			wantRedacted: true,
		},
		{
			name:         "http status body read failure",
			call:         chat,
			roundTrip:    upstream(http.StatusBadGateway, "text/plain", failingBody("upstream ", bodyReadErr)),
			wantMarker:   "read body failed",
			wantRedacted: true,
			wantErrIs:    bodyReadErr,
		},
		{
			name:         "sse api error",
			call:         chat,
			roundTrip:    upstream(http.StatusOK, "text/event-stream", servedBody("data: {\"error\":{\"message\":\"token "+secret+" rejected\"}}\n\n")),
			wantMarker:   "API error",
			wantRedacted: true,
		},
		{
			name:          "sse chunk decode failure",
			call:          chat,
			roundTrip:     upstream(http.StatusOK, "text/event-stream", servedBody("data: {\"error\":{\"message\":"+secret+"}}\n\n")),
			wantMarker:    "decode stream chunk",
			wantSyntaxErr: true,
		},
		{
			name:         "sse read failure",
			call:         chat,
			roundTrip:    upstream(http.StatusOK, "text/event-stream", failingBody("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n", bodyReadErr)),
			wantMarker:   "read stream",
			wantRedacted: true,
			wantErrIs:    bodyReadErr,
		},
		{
			name:         "json body read failure",
			call:         chat,
			roundTrip:    upstream(http.StatusOK, "application/json", failingBody(`{"choices":[`, bodyReadErr)),
			wantMarker:   "read response",
			wantRedacted: true,
			wantErrIs:    bodyReadErr,
		},
		{
			name:          "json decode failure",
			call:          chat,
			roundTrip:     upstream(http.StatusOK, "application/json", servedBody(`{"choices":[{"message":{"content":`+secret+`}}]}`)),
			wantMarker:    "decode response",
			wantSyntaxErr: true,
		},
		{
			name:         "unexpected content type",
			call:         chat,
			roundTrip:    upstream(http.StatusOK, "text/html; key="+secret, servedBody("<html>Sign in</html>")),
			wantMarker:   "unexpected response",
			wantRedacted: true,
		},
		{
			name:         "models request failed",
			call:         listModels,
			roundTrip:    failingTransport(transportErr),
			wantMarker:   "list models failed",
			wantRedacted: true,
			wantErrIs:    transportErr,
		},
		{
			name:         "models http status snippet",
			call:         listModels,
			roundTrip:    upstream(http.StatusUnauthorized, "application/json", servedBody(unauthorized)),
			wantMarker:   "list models HTTP 401",
			wantRedacted: true,
		},
		{
			name:         "models 200 with api error",
			call:         listModels,
			roundTrip:    upstream(http.StatusOK, "application/json", servedBody(`{"error":{"message":"models token `+secret+` rejected"}}`)),
			wantMarker:   "API error",
			wantRedacted: true,
		},
		{
			name:         "models http status body read failure",
			call:         listModels,
			roundTrip:    upstream(http.StatusBadGateway, "text/plain", failingBody("upstream ", bodyReadErr)),
			wantMarker:   "read body failed",
			wantRedacted: true,
			wantErrIs:    bodyReadErr,
		},
		{
			name:          "models decode failure",
			call:          listModels,
			roundTrip:     upstream(http.StatusOK, "application/json", servedBody(`{"data":[{"id":"gemma4:cloud"},{"id":`+secret+`}]}`)),
			wantMarker:    "decode models response",
			wantSyntaxErr: true,
		},
		{
			name:         "models body read failure",
			call:         listModels,
			roundTrip:    upstream(http.StatusOK, "application/json", failingBody(`{"data":[{"id":"gemma4:cloud"},`, bodyReadErr)),
			wantMarker:   "decode models response",
			wantRedacted: true,
			wantErrIs:    bodyReadErr,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewOpenAIProvider(OpenAIConfig{
				BaseURL:    "https://upstream.invalid/v1",
				APIKey:     secret,
				HTTPClient: &http.Client{Transport: tc.roundTrip},
			})
			err := tc.call(p)
			if err == nil {
				t.Fatal("expected an upstream error")
			}
			if !strings.Contains(err.Error(), tc.wantMarker) {
				t.Fatalf("expected the %q error path, got %v", tc.wantMarker, err)
			}
			if strings.Contains(strings.ToLower(err.Error()), strings.ToLower(secret)) {
				t.Fatalf("error leaks the API key: %v", err)
			}
			if tc.wantRedacted && !strings.Contains(err.Error(), "***") {
				t.Fatalf("expected the API key to be replaced, got %v", err)
			}
			if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("redaction must preserve error unwrapping, got %v", err)
			}
			if tc.wantSyntaxErr {
				var syntaxErr *json.SyntaxError
				if !errors.As(err, &syntaxErr) {
					t.Fatalf("a malformed payload must surface as a wrapped *json.SyntaxError, got %T: %v", err, err)
				}
			}
		})
	}
}

func TestOpenAIProviderContentTypeDispatchWithShortSecretKey(t *testing.T) {
	t.Run("json content type", func(t *testing.T) {
		p := NewOpenAIProvider(OpenAIConfig{
			BaseURL: "https://upstream.invalid/v1",
			APIKey:  "json",
			HTTPClient: &http.Client{Transport: upstream(http.StatusOK, "application/json", servedBody(
				`{"choices":[{"message":{"role":"assistant","content":"fallback ok"}}]}`,
			))},
		})
		resp, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
		if err != nil || resp.Message.Content != "fallback ok" {
			t.Fatalf("json content type must decode JSON despite short key redaction, got response=%+v err=%v", resp, err)
		}
	})

	t.Run("sse event stream content type", func(t *testing.T) {
		p := NewOpenAIProvider(OpenAIConfig{
			BaseURL: "https://upstream.invalid/v1",
			APIKey:  "event",
			HTTPClient: &http.Client{Transport: upstream(http.StatusOK, "text/event-stream", servedBody(
				"data: {\"choices\":[{\"delta\":{\"content\":\"stream ok\"}}]}\n\ndata: [DONE]\n\n",
			))},
		})
		resp, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
		if err != nil || resp.Message.Content != "stream ok" {
			t.Fatalf("event-stream content type must decode SSE despite short key redaction, got response=%+v err=%v", resp, err)
		}
	})

	t.Run("unsupported content type diagnostic", func(t *testing.T) {
		p := NewOpenAIProvider(OpenAIConfig{
			BaseURL: "https://upstream.invalid/v1",
			APIKey:  "text",
			HTTPClient: &http.Client{Transport: upstream(http.StatusOK, "text/html", servedBody(
				"<html>Sign in</html>",
			))},
		})
		_, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
		if err == nil || !strings.Contains(err.Error(), "unexpected response") || !strings.Contains(err.Error(), "***/html") || strings.Contains(err.Error(), "text") {
			t.Fatalf("unsupported content type diagnostic must redact short key, got %v", err)
		}
	})
}

func TestOpenAIProviderRedactsShortKeys(t *testing.T) {
	readErr := errors.New("token rejected for abc")
	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:    "https://upstream.invalid/v1",
		APIKey:     "abc",
		HTTPClient: &http.Client{Transport: upstream(http.StatusOK, "application/json", failingBody(`{"choices":[`, readErr))},
	})
	_, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
	if !errors.Is(err, readErr) || strings.Contains(err.Error(), "abc") || !strings.Contains(err.Error(), "token rejected for ***") {
		t.Fatalf("short API keys must be redacted, got %v", err)
	}
}

func TestOpenAIProviderRejectsNonSSESuccessResponse(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		writeBody(t, w, "<html><body>Sign in to the network</body></html>")
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{BaseURL: ts.URL})
	_, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
	if err == nil || !strings.Contains(err.Error(), "unexpected response") || !strings.Contains(err.Error(), "text/html") {
		t.Fatalf("expected a non-SSE 200 response to fail explicitly, got %v", err)
	}
}

func TestOpenAIProviderAcceptsVeryLargeStreamLines(t *testing.T) {
	big := strings.Repeat("x", 3<<20)
	payload, err := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]any{"content": big}}}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeBody(t, w, "data: "+string(payload)+"\n\n")
		writeBody(t, w, "data: [DONE]\n\n")
	}))
	defer ts.Close()

	p := NewOpenAIProvider(OpenAIConfig{BaseURL: ts.URL})
	resp, err := p.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
	if err != nil {
		t.Fatalf("expected a large single chunk to decode, got %v", err)
	}
	if resp.Message.Content != big {
		t.Fatalf("expected the full %d byte chunk, got %d bytes", len(big), len(resp.Message.Content))
	}
}
