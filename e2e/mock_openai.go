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
	"sync/atomic"
	"testing"
)

type MockToolCall struct {
	ID         string
	Name       string
	ArgChunks  []string
	Arguments  string
	OmitID     bool
}

type MockResponse struct {
	StatusCode         int
	ErrorBody          string
	NonStreaming       bool
	ReasoningChunks    []string
	ContentChunks      []string
	ToolCalls          []MockToolCall
	Usage              *UsageDTO
	StartedCh          chan struct{}
	ReleaseCh          <-chan struct{}
	BlockUntilCanceled bool
	Repeat             bool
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

	mu             sync.Mutex
	models         []string
	modelsStatus   int
	modelsErrBody  string
	lastModelsAuth string
	modelsCalls    atomic.Int32

	queue    []MockResponse
	onChat   func(RecordedChatRequest) MockResponse
	requests []RecordedChatRequest
}

func newMockOpenAI(t *testing.T) *MockOpenAIServer {
	t.Helper()
	m := &MockOpenAIServer{
		models: []string{"mock-primary"},
	}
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

func (m *MockOpenAIServer) SetModels(ids []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.models = append([]string(nil), ids...)
	m.modelsStatus = 0
	m.modelsErrBody = ""
}

func (m *MockOpenAIServer) SetModelsError(status int, body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.modelsStatus = status
	m.modelsErrBody = body
}

func (m *MockOpenAIServer) ModelsCalls() int {
	return int(m.modelsCalls.Load())
}

func (m *MockOpenAIServer) LastModelsAuth() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastModelsAuth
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

func (m *MockOpenAIServer) ResetRequests() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = nil
}

func writeBytes(w io.Writer, b []byte) {
	_, _ = w.Write(b)
}

func (m *MockOpenAIServer) handleModels(w http.ResponseWriter, r *http.Request) {
	m.modelsCalls.Add(1)
	m.mu.Lock()
	m.lastModelsAuth = r.Header.Get("Authorization")
	status := m.modelsStatus
	errBody := m.modelsErrBody
	ids := append([]string(nil), m.models...)
	m.mu.Unlock()

	if status != 0 && status != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		writeBytes(w, []byte(errBody))
		return
	}

	type item struct {
		ID string `json:"id"`
	}
	payload := struct {
		Object string `json:"object"`
		Data   []item `json:"data"`
	}{
		Object: "list",
		Data:   make([]item, 0, len(ids)),
	}
	for _, id := range ids {
		payload.Data = append(payload.Data, item{ID: id})
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	writeBytes(w, raw)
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
	if !resp.Repeat {
		m.queue = m.queue[1:]
	}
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

	if resp.NonStreaming {
		m.writeNonStreaming(w, resp)
		signalStarted(resp.StartedCh)
		return
	}

	m.writeStreaming(w, r, resp)
}

func (m *MockOpenAIServer) writeNonStreaming(w http.ResponseWriter, resp MockResponse) {
	type tcFunc struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	type tcObj struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function tcFunc `json:"function"`
	}
	tcs := make([]tcObj, 0, len(resp.ToolCalls))
	for i, tc := range resp.ToolCalls {
		id := tc.ID
		if id == "" && !tc.OmitID {
			id = fmt.Sprintf("call_%d", i+1)
		}
		args := tc.Arguments
		if args == "" && len(tc.ArgChunks) > 0 {
			args = strings.Join(tc.ArgChunks, "")
		}
		tcs = append(tcs, tcObj{
			ID:   id,
			Type: "function",
			Function: tcFunc{
				Name:      tc.Name,
				Arguments: args,
			},
		})
	}
	msg := map[string]any{
		"role":    "assistant",
		"content": strings.Join(resp.ContentChunks, ""),
	}
	if len(resp.ReasoningChunks) > 0 {
		msg["reasoning_content"] = strings.Join(resp.ReasoningChunks, "")
	}
	if len(tcs) > 0 {
		msg["tool_calls"] = tcs
	}
	body := map[string]any{
		"choices": []map[string]any{
			{"message": msg},
		},
	}
	if resp.Usage != nil {
		body["usage"] = resp.Usage
	}
	raw, err := json.Marshal(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	writeBytes(w, raw)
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

	for _, rc := range resp.ReasoningChunks {
		writeSSEChunk(w, flusher, map[string]any{
			"choices": []map[string]any{
				{"delta": map[string]any{"reasoning_content": rc}},
			},
		})
		markStarted()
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
		if id == "" && !tc.OmitID {
			id = fmt.Sprintf("call_%d", i+1)
		}
		chunks := tc.ArgChunks
		if len(chunks) == 0 {
			chunks = []string{tc.Arguments}
		}
		for ci, chunk := range chunks {
			fn := map[string]any{"arguments": chunk}
			deltaTC := map[string]any{"index": i, "function": fn}
			if ci == 0 {
				if id != "" {
					deltaTC["id"] = id
				}
				deltaTC["type"] = "function"
				fn["name"] = tc.Name
			}
			writeSSEChunk(w, flusher, map[string]any{
				"choices": []map[string]any{
					{"delta": map[string]any{"tool_calls": []map[string]any{deltaTC}}},
				},
			})
			markStarted()
		}
	}

	markStarted()

	if resp.BlockUntilCanceled {
		<-r.Context().Done()
		return
	}

	if resp.ReleaseCh != nil {
		select {
		case <-r.Context().Done():
			return
		case <-resp.ReleaseCh:
		}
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
