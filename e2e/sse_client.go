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

type UsageDTO struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type SessionDetailResponse struct {
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Status  string            `json:"status"`
	Records []json.RawMessage `json:"records"`
}

type AgentEventDTO struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type AcceptedInputDTO struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Seq   uint64 `json:"seq"`
	State string `json:"state"`
}

type RunDTO struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

type SessionEventDTO struct {
	Type   string          `json:"type"`
	Run    *RunDTO         `json:"run"`
	Event  *AgentEventDTO  `json:"event"`
	Record json.RawMessage `json:"record"`
}

type recordMarkerDTO struct {
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	Variant      string `json:"variant"`
	Instructions string `json:"instructions"`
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
	var accepted AcceptedInputDTO
	if err := json.Unmarshal(chatBody, &accepted); err != nil {
		return AsyncChatResult{Status: chatResp.StatusCode, RawBody: chatBody, Err: fmt.Errorf("decode accepted input: %w", err)}
	}

	scanner := bufio.NewScanner(streamResp.Body)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	var events []AgentEventDTO
	inputStarted := accepted.State != "queued"
	sawRunStart := false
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
		case "record":
			if !inputStarted {
				var rec recordMarkerDTO
				if len(ev.Record) > 0 && json.Unmarshal(ev.Record, &rec) == nil && matchesAcceptedInput(accepted, rec) {
					inputStarted = true
					sawRunStart = false
				}
			}
		case "run":
			if !inputStarted {
				continue
			}
			if ev.Run != nil {
				sawRunStart = true
				continue
			}
			if sawRunStart {
				return AsyncChatResult{Status: chatResp.StatusCode, ContentType: ct, Events: events, RawBody: chatBody}
			}
		}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return AsyncChatResult{Status: chatResp.StatusCode, ContentType: ct, Events: events, RawBody: chatBody, Err: fmt.Errorf("scan SSE stream: %w", scanErr)}
	}
	return AsyncChatResult{Status: chatResp.StatusCode, ContentType: ct, Events: events, RawBody: chatBody, Err: errors.New("session stream closed before the run finished")}
}

func matchesAcceptedInput(accepted AcceptedInputDTO, rec recordMarkerDTO) bool {
	switch accepted.Kind {
	case "chat":
		return rec.Kind == "user" && rec.Text == accepted.Text
	case "compact":
		return rec.Kind == "system" && rec.Variant == "compact_request" && rec.Instructions == accepted.Text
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
	if contentType == "" && isMutatingMethod(method) {
		contentType = "application/json"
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

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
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
	}
	if payload != nil || isMutatingMethod(method) {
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

func defaultMockConfig(baseURL string) map[string]any {
	return map[string]any{
		"agent": map[string]any{
			"default_model": "primary",
			"compaction": map[string]any{
				"enabled":            true,
				"reserve_tokens":     16384,
				"keep_recent_tokens": 20000,
			},
		},
		"providers": map[string]any{
			"mock": map[string]any{
				"type":     "openai",
				"base_url": baseURL,
			},
		},
		"models": map[string]any{
			"primary": map[string]any{
				"provider": "mock",
				"model":    "mock-primary",
				"name":     "Mock Primary",
			},
		},
	}
}
