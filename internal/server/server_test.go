package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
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

func TestServerPersistenceAcrossRestart(t *testing.T) {
	home := t.TempDir()
	workdir := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}

	reg := tool.NewRegistry(tool.NewWriteTool(workdir), tool.NewReadTool(workdir))
	ag := agent.New(agent.Config{
		Provider: &stubProvider{},
		Registry: reg,
		Model:    "stub-model",
		Workdir:  workdir,
		MaxSteps: 5,
	})
	srv1 := New(Config{
		Agent:    ag,
		Registry: reg,
		Store:    st,
		HomeDir:  home,
		Model:    "stub-model",
		Workdir:  workdir,
		MaxSteps: 5,
	})
	ts1 := httptest.NewServer(srv1)

	resp, err := http.Post(ts1.URL+"/api/sessions", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	resp, err = http.Post(ts1.URL+"/api/sessions/"+created.ID+"/chat", "application/json", bytes.NewBufferString(`{"message":"hello persist"}`))
	if err != nil {
		t.Fatal(err)
	}
	// Drain SSE stream until done.
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
	}
	resp.Body.Close()
	ts1.Close()

	// Simulate server restart with a brand new Server instance pointing to the same Store.
	st2, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := New(Config{
		Agent:    ag,
		Registry: reg,
		Store:    st2,
		HomeDir:  home,
		Model:    "stub-model",
		Workdir:  workdir,
		MaxSteps: 5,
	})
	ts2 := httptest.NewServer(srv2)
	defer ts2.Close()

	resp, err = http.Get(ts2.URL + "/api/sessions")
	if err != nil {
		t.Fatal(err)
	}
	var list []store.SessionMeta
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(list) != 1 || list[0].ID != created.ID || list[0].Title != "hello persist" || list[0].MessageCount != 4 {
		t.Fatalf("unexpected restored session list: %+v", list)
	}

	resp, err = http.Get(ts2.URL + "/api/sessions/" + created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Title    string               `json:"title"`
		Messages []store.MessageEntry `json:"messages"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if detail.Title != "hello persist" || len(detail.Messages) != 4 {
		t.Fatalf("unexpected restored session detail: %+v", detail)
	}
	if detail.Messages[2].Role != llm.RoleTool || detail.Messages[2].IsError {
		t.Fatalf("expected successful tool entry at index 2, got %+v", detail.Messages[2])
	}
}

func TestServerModelSwitchAndHotReload(t *testing.T) {
	mockOpenAI := func(reply string, models []string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				w.Header().Set("Content-Type", "application/json")
				data := make([]map[string]string, 0, len(models))
				for _, m := range models {
					data = append(data, map[string]string{"id": m})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt := `data: {"choices":[{"delta":{"content":"` + reply + `"}}]}` + "\n\n"
			_, _ = w.Write([]byte(fmt))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		}))
	}
	p1 := mockOpenAI("from-p1", []string{"auto-a"})
	defer p1.Close()
	p2 := mockOpenAI("from-p2", []string{"auto-b"})
	defer p2.Close()

	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	initialCfg := `{
  "version": 1,
  "server": {"addr": ":8080"},
  "agent": {"default_model": "fast", "max_steps": 5},
  "providers": {
    "one": {"type": "openai", "base_url": "` + p1.URL + `/v1", "auto_discover": true},
    "two": {"type": "openai", "base_url": "` + p2.URL + `/v1", "auto_discover": false}
  },
  "models": {
    "fast": {"provider": "one", "model": "m1", "name": "Fast One"},
    "alt": {"provider": "two", "model": "m2", "name": "Alt Two"}
  }
}`
	if err := os.WriteFile(st.ConfigPath(), []byte(initialCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := store.NewConfigManager(st.ConfigPath(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	reg := tool.NewRegistry()
	ag := agent.New(agent.Config{Registry: reg, Workdir: t.TempDir()})
	srv := New(Config{
		Agent:         ag,
		Registry:      reg,
		Store:         st,
		ConfigManager: mgr,
		HomeDir:       home,
		Workdir:       t.TempDir(),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// GET /api/config includes explicit + discovered models.
	resp, err := http.Get(ts.URL + "/api/config")
	if err != nil {
		t.Fatal(err)
	}
	var cfgResp struct {
		DefaultModel string        `json:"default_model"`
		Models       []ModelOption `json:"models"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&cfgResp)
	resp.Body.Close()
	if cfgResp.DefaultModel != "fast" {
		t.Fatalf("default_model = %q, want fast", cfgResp.DefaultModel)
	}
	var sawDiscovered bool
	for _, m := range cfgResp.Models {
		if m.ID == "one/auto-a" && m.Discovered {
			sawDiscovered = true
		}
	}
	if !sawDiscovered {
		t.Fatalf("expected discovered model one/auto-a in %+v", cfgResp.Models)
	}

	// Create session and switch model to "alt" (routes to p2).
	resp, _ = http.Post(ts.URL+"/api/sessions", "application/json", nil)
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/sessions/"+created.ID, bytes.NewBufferString(`{"model":"alt"}`))
	patchReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH status = %d", resp.StatusCode)
	}

	resp, err = http.Post(ts.URL+"/api/sessions/"+created.ID+"/chat", "application/json", bytes.NewBufferString(`{"message":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	var gotText string
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			var ev agent.Event
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev)
			if ev.Type == agent.EventAssistantDelta {
				gotText += ev.Text
			}
		}
	}
	resp.Body.Close()
	if gotText != "from-p2" {
		t.Fatalf("expected response from p2, got %q", gotText)
	}

	// Hot reload config.json to switch default_model to "alt" and enable auto_discover on "two".
	reloadedCfg := strings.Replace(initialCfg, `"default_model": "fast"`, `"default_model": "alt"`, 1)
	reloadedCfg = strings.Replace(reloadedCfg, `"auto_discover": false`, `"auto_discover": true`, 1)
	if err := os.WriteFile(st.ConfigPath(), []byte(reloadedCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(st.ConfigPath(), future, future)

	resp, err = http.Get(ts.URL + "/api/config?refresh=1")
	if err != nil {
		t.Fatal(err)
	}
	var cfgResp2 struct {
		DefaultModel string        `json:"default_model"`
		Models       []ModelOption `json:"models"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&cfgResp2)
	resp.Body.Close()
	if cfgResp2.DefaultModel != "alt" {
		t.Fatalf("expected hot-reloaded default_model=alt, got %q", cfgResp2.DefaultModel)
	}
	var sawTwo bool
	for _, m := range cfgResp2.Models {
		if m.ID == "two/auto-b" && m.Discovered {
			sawTwo = true
		}
	}
	if !sawTwo {
		t.Fatalf("expected hot-reloaded discovered model two/auto-b in %+v", cfgResp2.Models)
	}
}

func TestServerCompactAndUpdateModelContextWindow(t *testing.T) {
	var seenMessages []string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "text/event-stream")
		if len(req.Messages) > 0 && strings.Contains(req.Messages[0].Content, "context compaction assistant") {
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"## Goal\\nKeep this summary\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		var joined []string
		for _, m := range req.Messages {
			joined = append(joined, m.Role+":"+m.Content)
		}
		seenMessages = append(seenMessages, strings.Join(joined, "|"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"reply\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":10,\"total_tokens\":60}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer mockLLM.Close()

	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	cfgJSON := `{
  "version": 1,
  "server": {"addr": ":8080"},
  "agent": {"default_model": "local", "max_steps": 5},
  "providers": {"p": {"type": "openai", "base_url": "` + mockLLM.URL + `/v1"}},
  "models": {"local": {"provider": "p", "model": "m1"}}
}`
	if err := os.WriteFile(st.ConfigPath(), []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := store.NewConfigManager(st.ConfigPath(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	reg := tool.NewRegistry()
	ag := agent.New(agent.Config{Registry: reg, Workdir: t.TempDir()})
	srv := New(Config{
		Agent:         ag,
		Registry:      reg,
		Store:         st,
		ConfigManager: mgr,
		HomeDir:       home,
		Workdir:       t.TempDir(),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// PATCH /api/config/models sets context_window explicitly.
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/config/models", bytes.NewBufferString(`{"model":"local","context_window":64000}`))
	patchReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	var patchResp struct {
		ContextWindow        int  `json:"context_window"`
		ContextWindowDefault bool `json:"context_window_default"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&patchResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || patchResp.ContextWindow != 64000 || patchResp.ContextWindowDefault {
		t.Fatalf("unexpected PATCH /api/config/models response: status=%d body=%+v", resp.StatusCode, patchResp)
	}

	// Create session and send two chat turns.
	resp, _ = http.Post(ts.URL+"/api/sessions", "application/json", nil)
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	for _, msg := range []string{"turn one", "turn two"} {
		resp, err = http.Post(ts.URL+"/api/sessions/"+created.ID+"/chat", "application/json", bytes.NewBufferString(`{"message":"`+msg+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
		}
		resp.Body.Close()
	}

	// Manual compact.
	resp, err = http.Post(ts.URL+"/api/sessions/"+created.ID+"/compact", "application/json", bytes.NewBufferString(`{"instructions":"focus on goal"}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST compact status = %d", resp.StatusCode)
	}
	var cmp store.CompactionEntry
	if err := json.NewDecoder(resp.Body).Decode(&cmp); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if cmp.Trigger != "manual" || !strings.Contains(cmp.Summary, "Keep this summary") {
		t.Fatalf("unexpected compaction entry: %+v", cmp)
	}

	// GET session includes compactions and explicit context_window.
	resp, err = http.Get(ts.URL + "/api/sessions/" + created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var detail struct {
		ContextWindow        int                     `json:"context_window"`
		ContextWindowDefault bool                    `json:"context_window_default"`
		Compactions          []store.CompactionEntry `json:"compactions"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&detail)
	resp.Body.Close()
	if detail.ContextWindow != 64000 || detail.ContextWindowDefault || len(detail.Compactions) != 1 {
		t.Fatalf("unexpected session detail: %+v", detail)
	}

	// Subsequent chat sends the compaction summary instead of raw turn one.
	resp, err = http.Post(ts.URL+"/api/sessions/"+created.ID+"/chat", "application/json", bytes.NewBufferString(`{"message":"turn three"}`))
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
	}
	resp.Body.Close()
	lastReq := seenMessages[len(seenMessages)-1]
	if !strings.Contains(lastReq, "Keep this summary") {
		t.Fatalf("expected compacted summary in next request, got: %s", lastReq)
	}
}
