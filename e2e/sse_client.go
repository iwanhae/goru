//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type ServerConfigSpec struct {
	Addr string `json:"addr"`
}

type CompactionConfigSpec struct {
	Enabled          *bool  `json:"enabled,omitempty"`
	ReserveTokens    int    `json:"reserve_tokens,omitempty"`
	KeepRecentTokens int    `json:"keep_recent_tokens,omitempty"`
	Model            string `json:"model,omitempty"`
}

type AgentConfigSpec struct {
	DefaultModel       string                `json:"default_model"`
	MaxSteps           int                   `json:"max_steps,omitempty"`
	SystemPrompt       string                `json:"system_prompt,omitempty"`
	AppendSystemPrompt string                `json:"append_system_prompt,omitempty"`
	Compaction         *CompactionConfigSpec `json:"compaction,omitempty"`
}

type ProviderConfigSpec struct {
	Type                string `json:"type"`
	BaseURL             string `json:"base_url"`
	APIKey              string `json:"api_key,omitempty"`
	AutoDiscover        bool   `json:"auto_discover,omitempty"`
	HeaderTimeoutSec    int    `json:"header_timeout_sec,omitempty"`
	ChunkIdleTimeoutSec int    `json:"chunk_idle_timeout_sec,omitempty"`
}

type ModelConfigSpec struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
}

type ConfigSpec struct {
	Version   int                           `json:"version"`
	Server    ServerConfigSpec              `json:"server"`
	Agent     AgentConfigSpec               `json:"agent"`
	Providers map[string]ProviderConfigSpec `json:"providers"`
	Models    map[string]ModelConfigSpec    `json:"models"`
}

type UsageDTO struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type StoredToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type StoredMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	Reasoning  string           `json:"reasoning"`
	ToolCalls  []StoredToolCall `json:"tool_calls"`
	ToolCallID string           `json:"tool_call_id"`
	ToolName   string           `json:"tool_name"`
	IsError    bool             `json:"is_error"`
	DurationMS int64            `json:"duration_ms"`
	Usage      *UsageDTO        `json:"usage"`
	TS         string           `json:"ts"`
}

type CompactionEntryResponse struct {
	ID             string   `json:"id"`
	Trigger        string   `json:"trigger"`
	FirstKeptIndex int      `json:"first_kept_index"`
	AtMessageIndex int      `json:"at_message_index"`
	TokensBefore   int      `json:"tokens_before"`
	Summary        string   `json:"summary"`
	ReadFiles      []string `json:"read_files"`
	ModifiedFiles  []string `json:"modified_files"`
	TS             string   `json:"ts"`
}

type SessionDetailResponse struct {
	ID                   string                    `json:"id"`
	Title                string                    `json:"title"`
	Workdir              string                    `json:"workdir"`
	Shell                string                    `json:"shell"`
	Model                string                    `json:"model"`
	ContextWindow        int                       `json:"context_window"`
	ContextWindowDefault bool                      `json:"context_window_default"`
	CreatedAt            string                    `json:"created_at"`
	UpdatedAt            string                    `json:"updated_at"`
	Messages             []StoredMessage           `json:"messages"`
	Compactions          []CompactionEntryResponse `json:"compactions"`
}

type AgentEventDTO struct {
	Type                 string                   `json:"type"`
	Step                 int                      `json:"step"`
	MaxSteps             int                      `json:"max_steps"`
	Text                 string                   `json:"text"`
	ToolCallID           string                   `json:"tool_call_id"`
	ToolName             string                   `json:"tool_name"`
	Arguments            string                   `json:"arguments"`
	Output               string                   `json:"output"`
	IsError              bool                     `json:"is_error"`
	DurationMS           int64                    `json:"duration_ms"`
	Usage                *UsageDTO                `json:"usage"`
	ContextTokens        int                      `json:"context_tokens"`
	ContextWindow        int                      `json:"context_window"`
	ContextWindowDefault bool                     `json:"context_window_default"`
	Trigger              string                   `json:"trigger"`
	Compaction           *CompactionEntryResponse `json:"compaction"`
	Error                string                   `json:"error"`
}

type TurnDTO struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	Error string `json:"error"`
}

type SessionEventDTO struct {
	Type    string                 `json:"type"`
	Session *SessionDetailResponse `json:"session"`
	Event   *AgentEventDTO         `json:"event"`
	Turn    *TurnDTO               `json:"turn"`
}

type AsyncChatResult struct {
	Status      int
	ContentType string
	Events      []AgentEventDTO
	RawBody     []byte
	Err         error
}

type AsyncChatStream struct {
	Done <-chan AsyncChatResult
}

func doChatStreamRaw(ctx context.Context, ts *TestServer, sessionID string, rawBody []byte) AsyncChatResult {
	eventsCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	streamReq, err := http.NewRequestWithContext(eventsCtx, http.MethodGet, ts.BaseURL+"/api/sessions/"+sessionID+"/events", nil)
	if err != nil {
		return AsyncChatResult{Err: fmt.Errorf("create events request: %w", err)}
	}
	client := &http.Client{}
	streamResp, err := client.Do(streamReq)
	if err != nil {
		return AsyncChatResult{Err: fmt.Errorf("open session events: %w", err)}
	}
	defer closeQuietly(streamResp.Body)
	ct := streamResp.Header.Get("Content-Type")
	if streamResp.StatusCode != http.StatusOK || !strings.Contains(ct, "text/event-stream") {
		body, _ := io.ReadAll(streamResp.Body)
		return AsyncChatResult{Status: streamResp.StatusCode, ContentType: ct, RawBody: body}
	}

	chatReq, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.BaseURL+"/api/sessions/"+sessionID+"/chat", bytes.NewReader(rawBody))
	if err != nil {
		return AsyncChatResult{Err: fmt.Errorf("create chat request: %w", err)}
	}
	chatReq.Header.Set("Content-Type", "application/json")
	chatResp, err := client.Do(chatReq)
	if err != nil {
		return AsyncChatResult{Err: fmt.Errorf("submit chat request: %w", err)}
	}
	chatBody, readErr := io.ReadAll(chatResp.Body)
	_ = chatResp.Body.Close()
	if readErr != nil {
		return AsyncChatResult{Status: chatResp.StatusCode, Err: readErr}
	}
	if chatResp.StatusCode != http.StatusAccepted {
		return AsyncChatResult{Status: chatResp.StatusCode, ContentType: chatResp.Header.Get("Content-Type"), RawBody: chatBody}
	}
	var accepted TurnDTO
	if err := json.Unmarshal(chatBody, &accepted); err != nil {
		return AsyncChatResult{Status: chatResp.StatusCode, RawBody: chatBody, Err: fmt.Errorf("decode accepted turn: %w", err)}
	}

	scanner := bufio.NewScanner(streamResp.Body)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	var events []AgentEventDTO
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		var ev SessionEventDTO
		if unmarshalErr := json.Unmarshal([]byte(data), &ev); unmarshalErr != nil {
			return AsyncChatResult{Status: chatResp.StatusCode, ContentType: ct, Events: events, RawBody: chatBody, Err: fmt.Errorf("decode session event %q: %w", data, unmarshalErr)}
		}
		switch ev.Type {
		case "agent":
			if ev.Event != nil {
				events = append(events, *ev.Event)
			}
		case "turn":
			if ev.Turn != nil && ev.Turn.ID == accepted.ID && isTerminalTurnState(ev.Turn.State) {
				return AsyncChatResult{Status: chatResp.StatusCode, ContentType: ct, Events: events, RawBody: chatBody}
			}
		}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return AsyncChatResult{Status: chatResp.StatusCode, ContentType: ct, Events: events, RawBody: chatBody, Err: fmt.Errorf("scan SSE stream: %w", scanErr)}
	}
	return AsyncChatResult{Status: chatResp.StatusCode, ContentType: ct, Events: events, RawBody: chatBody, Err: errors.New("session stream closed before the turn finished")}
}

func isTerminalTurnState(state string) bool {
	switch state {
	case "completed", "failed", "canceled", "interrupted":
		return true
	default:
		return false
	}
}

func ChatStream(t *testing.T, ts *TestServer, sessionID string, message string) (int, string, []AgentEventDTO, []byte) {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"message": message})
	if err != nil {
		t.Fatalf("marshal chat payload: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res := doChatStreamRaw(ctx, ts, sessionID, payload)
	if res.Err != nil {
		t.Fatalf("chat stream error: %v", res.Err)
	}
	return res.Status, res.ContentType, res.Events, res.RawBody
}

func ChatStreamMustSucceed(t *testing.T, ts *TestServer, sessionID string, message string) []AgentEventDTO {
	t.Helper()
	status, ct, events, raw := ChatStream(t, ts, sessionID, message)
	if status != http.StatusAccepted {
		t.Fatalf("expected 202 accepted chat, got %d body=%s", status, string(raw))
	}
	if !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream content type, got %q", ct)
	}
	if !hasEventType(events, "done") {
		t.Fatalf("expected done event in stream, got events=%+v", events)
	}
	return events
}

func StartChatStreamAsync(ctx context.Context, ts *TestServer, sessionID string, message string) *AsyncChatStream {
	ch := make(chan AsyncChatResult, 1)
	payload, err := json.Marshal(map[string]string{"message": message})
	if err != nil {
		ch <- AsyncChatResult{Err: err}
		return &AsyncChatStream{Done: ch}
	}
	go func() {
		ch <- doChatStreamRaw(ctx, ts, sessionID, payload)
	}()
	return &AsyncChatStream{Done: ch}
}

func hasEventType(events []AgentEventDTO, typ string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func findEventsByType(events []AgentEventDTO, typ string) []AgentEventDTO {
	var out []AgentEventDTO
	for _, ev := range events {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func collectEventText(events []AgentEventDTO, typ string) string {
	var b strings.Builder
	for _, ev := range events {
		if ev.Type == typ {
			b.WriteString(ev.Text)
		}
	}
	return b.String()
}

func (ts *TestServer) DoRequest(t *testing.T, method, path string, body io.Reader, contentType string) (int, http.Header, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, ts.BaseURL+path, body)
	if err != nil {
		t.Fatalf("create request %s %s: %v", method, path, err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := ts.Client.Do(req)
	if err != nil {
		t.Fatalf("execute request %s %s: %v", method, path, err)
	}
	defer closeQuietly(resp.Body)
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response %s %s: %v", method, path, err)
	}
	return resp.StatusCode, resp.Header.Clone(), data
}

func (ts *TestServer) DoJSON(t *testing.T, method, path string, payload any) (int, http.Header, []byte) {
	t.Helper()
	var body io.Reader
	ct := ""
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload for %s %s: %v", method, path, err)
		}
		body = bytes.NewReader(raw)
		ct = "application/json"
	}
	return ts.DoRequest(t, method, path, body, ct)
}

func (ts *TestServer) CreateSession(t *testing.T, model string) (SessionDetailResponse, []byte) {
	t.Helper()
	var payload any
	if model != "" {
		payload = map[string]string{"model": model}
	}
	status, _, raw := ts.DoJSON(t, http.MethodPost, "/api/sessions", payload)
	if status != http.StatusCreated {
		t.Fatalf("POST /api/sessions status=%d body=%s", status, string(raw))
	}
	var sess SessionDetailResponse
	if err := json.Unmarshal(raw, &sess); err != nil {
		t.Fatalf("unmarshal create session: %v\nbody=%s", err, string(raw))
	}
	return sess, raw
}

func (ts *TestServer) requirePOSIXSessionShell(t *testing.T, sessionID string) string {
	t.Helper()
	status, _, raw := ts.DoRequest(t, http.MethodGet, "/api/config", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET /api/config status=%d body=%s", status, string(raw))
	}
	var cfg struct {
		Shells []string `json:"shells"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	shell := ""
	for _, candidate := range []string{"bash", "sh"} {
		if slices.Contains(cfg.Shells, candidate) {
			shell = candidate
			break
		}
	}
	if shell == "" {
		t.Fatalf("no POSIX shell available in config shells=%v", cfg.Shells)
	}
	status, _, raw = ts.DoJSON(t, http.MethodPatch, "/api/sessions/"+sessionID, map[string]string{"shell": shell})
	if status != http.StatusOK {
		t.Fatalf("PATCH /api/sessions/%s shell=%q status=%d body=%s", sessionID, shell, status, string(raw))
	}
	return shell
}

func (ts *TestServer) GetSession(t *testing.T, id string) (SessionDetailResponse, []byte) {
	t.Helper()
	status, _, raw := ts.DoRequest(t, http.MethodGet, "/api/sessions/"+id, nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET /api/sessions/%s status=%d body=%s", id, status, string(raw))
	}
	var sess SessionDetailResponse
	if err := json.Unmarshal(raw, &sess); err != nil {
		t.Fatalf("unmarshal get session: %v\nbody=%s", err, string(raw))
	}
	return sess, raw
}

func defaultMockConfig(baseURL string) *ConfigSpec {
	enabled := true
	return &ConfigSpec{
		Version: 1,
		Agent: AgentConfigSpec{
			DefaultModel: "primary",
			Compaction: &CompactionConfigSpec{
				Enabled:          &enabled,
				ReserveTokens:    16384,
				KeepRecentTokens: 20000,
			},
		},
		Providers: map[string]ProviderConfigSpec{
			"mock": {
				Type:    "openai",
				BaseURL: baseURL,
			},
		},
		Models: map[string]ModelConfigSpec{
			"primary": {
				Provider: "mock",
				Model:    "mock-primary",
				Name:     "Mock Primary",
			},
		},
	}
}
