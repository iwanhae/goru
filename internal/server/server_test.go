package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/tool"
)

type stubProvider struct {
	calls int
}

func (p *stubProvider) Chat(_ context.Context, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
	p.calls++
	if p.calls == 1 {
		return llm.ChatResponse{Message: llm.Message{
			Role: llm.RoleAssistant,
			ToolCalls: []llm.ToolCall{{
				ID:        "tc1",
				Name:      "write",
				Arguments: `{"path":"hi.txt","content":"hello sse"}`,
			}},
		}}, nil
	}
	if onDelta != nil {
		onDelta(llm.StreamDelta{Content: "all done"})
	}
	return llm.ChatResponse{Message: llm.Message{
		Role:    llm.RoleAssistant,
		Content: "all done",
	}}, nil
}

func TestServerEndToEndSSE(t *testing.T) {
	dir := t.TempDir()
	reg := tool.NewRegistry(tool.NewWriteTool(dir), tool.NewReadTool(dir))
	ag := agent.New(agent.Config{
		Provider: &stubProvider{},
		Registry: reg,
		Model:    "stub-model",
		Workdir:  dir,
		MaxSteps: 5,
	})
	srv := New(Config{
		Agent:    ag,
		Registry: reg,
		Model:    "stub-model",
		BaseURL:  "http://localhost:11434/v1",
		Workdir:  dir,
		MaxSteps: 5,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// GET /
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", resp.StatusCode)
	}

	// GET /api/config
	resp, err = http.Get(ts.URL + "/api/config")
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if cfg["model"] != "stub-model" {
		t.Fatalf("unexpected model in config: %v", cfg["model"])
	}

	// POST /api/sessions
	resp, err = http.Post(ts.URL+"/api/sessions", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/sessions status = %d", resp.StatusCode)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if created.ID == "" {
		t.Fatalf("expected non-empty session ID")
	}

	// POST /api/sessions/{id}/chat (SSE)
	body := bytes.NewBufferString(`{"message":"write hi.txt"}`)
	resp, err = http.Post(ts.URL+"/api/sessions/"+created.ID+"/chat", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("unexpected content-type: %q", ct)
	}

	var eventTypes []string
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			var ev agent.Event
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
				t.Fatalf("bad event JSON %q: %v", line, err)
			}
			eventTypes = append(eventTypes, ev.Type)
		}
	}
	resp.Body.Close()

	want := "step_start,tool_call,tool_result,step_start,assistant_delta,done"
	if got := strings.Join(eventTypes, ","); got != want {
		t.Fatalf("SSE events mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	// Unknown API path returns 404 rather than SPA index.html.
	resp, err = http.Get(ts.URL + "/api/does-not-exist")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /api/does-not-exist status = %d, want 404", resp.StatusCode)
	}

	// GET /api/sessions/{id} verifies persisted history.
	resp, err = http.Get(ts.URL + "/api/sessions/" + created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var sess struct {
		Messages []llm.Message `json:"messages"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sess); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(sess.Messages) != 4 {
		t.Fatalf("expected 4 persisted messages, got %d: %+v", len(sess.Messages), sess.Messages)
	}

	// DELETE /api/sessions/{id}
	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/sessions/"+created.ID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d", resp.StatusCode)
	}
}
