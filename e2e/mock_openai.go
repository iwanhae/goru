//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type MockToolCall struct {
	ID        string
	Name      string
	Arguments string
}

type MockResponse struct {
	StatusCode         int
	ErrorBody          string
	ContentChunks      []string
	ToolCalls          []MockToolCall
	Usage              *UsageDTO
	StartedCh          chan struct{}
	BlockUntilCanceled bool
}

type RecordedChatMessage struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	Name       string `json:"name,omitempty"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls,omitempty"`
}

type RecordedChatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}

type RecordedChatRequest struct {
	AuthHeader string
	Model      string
	Messages   []RecordedChatMessage
	Tools      []RecordedChatTool
	Stream     bool
	RawBody    string
}

func (r RecordedChatRequest) SystemPrompt() string {
	for _, m := range r.Messages {
		if m.Role == "system" {
			return m.Content
		}
	}
	return ""
}

func (r RecordedChatRequest) IsCompactionRequest() bool {
	return strings.Contains(strings.ToLower(r.SystemPrompt()), "context compaction assistant")
}

type MockOpenAIServer struct {
	srv *httptest.Server

	mu       sync.Mutex
	queue    []MockResponse
	onChat   func(RecordedChatRequest) MockResponse
	requests []RecordedChatRequest
}

func newMockOpenAI(t *testing.T) *MockOpenAIServer {
	t.Helper()
	m := &MockOpenAIServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/models", m.handleModels)
	mux.HandleFunc("/v1/models", m.handleModels)
	mux.HandleFunc("/chat/completions", m.handleChat)
	mux.HandleFunc("/v1/chat/completions", m.handleChat)
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *MockOpenAIServer) BaseURL() string {
	return m.srv.URL + "/v1"
}

func (m *MockOpenAIServer) Enqueue(responses ...MockResponse) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queue = append(m.queue, responses...)
}

func (m *MockOpenAIServer) SetHandler(fn func(RecordedChatRequest) MockResponse) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onChat = fn
}

func (m *MockOpenAIServer) Requests() []RecordedChatRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]RecordedChatRequest, len(m.requests))
	copy(out, m.requests)
	return out
}

func writeBytes(w io.Writer, b []byte) {
	_, _ = w.Write(b)
}

func (m *MockOpenAIServer) handleModels(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	writeBytes(w, []byte(`{"object":"list","data":[{"id":"mock-primary"}]}`))
}

func (m *MockOpenAIServer) nextResponse(rec RecordedChatRequest) MockResponse {
	m.mu.Lock()
	m.requests = append(m.requests, rec)
	handler := m.onChat
	if handler != nil {
		m.mu.Unlock()
		return handler(rec)
	}
	if len(m.queue) == 0 {
		m.mu.Unlock()
		return MockResponse{
			StatusCode: http.StatusInternalServerError,
			ErrorBody:  `{"error":{"message":"unexpected extra chat call"}}`,
		}
	}
	resp := m.queue[0]
	m.queue = m.queue[1:]
	m.mu.Unlock()
	return resp
}

func signalStarted(ch chan struct{}) {
	if ch == nil {
		return
	}
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (m *MockOpenAIServer) handleChat(w http.ResponseWriter, r *http.Request) {
	bodyBytes, err := io.ReadAll(r.Body)
	closeQuietly(r.Body)
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}

	var decoded struct {
		Model    string                `json:"model"`
		Messages []RecordedChatMessage `json:"messages"`
		Tools    []RecordedChatTool    `json:"tools"`
		Stream   bool                  `json:"stream"`
	}
	_ = json.Unmarshal(bodyBytes, &decoded)

	rec := RecordedChatRequest{
		AuthHeader: r.Header.Get("Authorization"),
		Model:      decoded.Model,
		Messages:   decoded.Messages,
		Tools:      decoded.Tools,
		Stream:     decoded.Stream,
		RawBody:    string(bodyBytes),
	}

	resp := m.nextResponse(rec)
	if resp.StatusCode != 0 && resp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		writeBytes(w, []byte(resp.ErrorBody))
		signalStarted(resp.StartedCh)
		return
	}

	m.writeStreaming(w, r, resp)
}

func writeSSEChunk(w http.ResponseWriter, flusher http.Flusher, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	writeBytes(w, []byte("data: "))
	writeBytes(w, raw)
	writeBytes(w, []byte("\n\n"))
	if flusher != nil {
		flusher.Flush()
	}
}

func (m *MockOpenAIServer) writeStreaming(w http.ResponseWriter, r *http.Request, resp MockResponse) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	startedSent := false
	markStarted := func() {
		if !startedSent {
			startedSent = true
			if flusher != nil {
				flusher.Flush()
			}
			signalStarted(resp.StartedCh)
		}
	}

	for _, cc := range resp.ContentChunks {
		writeSSEChunk(w, flusher, map[string]any{
			"choices": []map[string]any{
				{"delta": map[string]any{"content": cc}},
			},
		})
		markStarted()
	}

	for i, tc := range resp.ToolCalls {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", i+1)
		}
		fn := map[string]any{"name": tc.Name, "arguments": tc.Arguments}
		deltaTC := map[string]any{"index": i, "id": id, "type": "function", "function": fn}
		writeSSEChunk(w, flusher, map[string]any{
			"choices": []map[string]any{
				{"delta": map[string]any{"tool_calls": []map[string]any{deltaTC}}},
			},
		})
		markStarted()
	}

	markStarted()

	if resp.BlockUntilCanceled {
		<-r.Context().Done()
		return
	}

	if resp.Usage != nil {
		writeSSEChunk(w, flusher, map[string]any{
			"choices": []any{},
			"usage":   resp.Usage,
		})
	}

	writeBytes(w, []byte("data: [DONE]\n\n"))
	if flusher != nil {
		flusher.Flush()
	}
}

func mockTextResp(text string, usage *UsageDTO) MockResponse {
	return MockResponse{
		ContentChunks: []string{text},
		Usage:         usage,
	}
}

func mockToolResp(id, name, argsJSON string, usage *UsageDTO) MockResponse {
	return MockResponse{
		ToolCalls: []MockToolCall{
			{ID: id, Name: name, Arguments: argsJSON},
		},
		Usage: usage,
	}
}
