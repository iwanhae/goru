package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goru/internal/llm"
)

func TestStoreOpenAndEnsureConfig(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "goru-home")
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, sub := range []string{st.HomeDir(), st.SessionsDir(), st.BashSpillDir()} {
		info, err := os.Stat(sub)
		if err != nil || !info.IsDir() {
			t.Fatalf("expected dir %s to exist: %v", sub, err)
		}
	}

	cfg, created, err := st.EnsureConfig()
	if err != nil {
		t.Fatalf("EnsureConfig (first): %v", err)
	}
	if !created {
		t.Fatalf("expected created=true on first EnsureConfig")
	}
	if cfg.Server.Addr != ":8080" || cfg.Providers["ollama"].BaseURL != "http://localhost:11434/v1" {
		t.Fatalf("unexpected default config: %+v", cfg)
	}
	if !cfg.Providers["ollama"].AutoDiscover {
		t.Fatalf("expected ollama auto_discover=true")
	}

	info, err := os.Stat(st.ConfigPath())
	if err != nil {
		t.Fatalf("stat config.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config.json perm = %o, want 600", perm)
	}

	_, created2, err := st.EnsureConfig()
	if err != nil {
		t.Fatalf("EnsureConfig (second): %v", err)
	}
	if created2 {
		t.Fatalf("expected created=false on second EnsureConfig")
	}
}

func TestResolveAPIKey(t *testing.T) {
	t.Setenv("GORU_TEST_KEY", "secret-123")
	if got := ResolveAPIKey("plain-key"); got != "plain-key" {
		t.Fatalf("plain = %q", got)
	}
	if got := ResolveAPIKey("$GORU_TEST_KEY"); got != "secret-123" {
		t.Fatalf("$VAR = %q", got)
	}
	if got := ResolveAPIKey("${GORU_TEST_KEY}"); got != "secret-123" {
		t.Fatalf("${VAR} = %q", got)
	}
	if got := ResolveAPIKey(""); got != "" {
		t.Fatalf("empty = %q", got)
	}
	if got := ResolveAPIKey("$not-an-env"); got != "$not-an-env" {
		t.Fatalf("non-env = %q", got)
	}
}

func TestNormalizeAndValidateErrors(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{
			name: "no providers",
			cfg:  Config{},
		},
		{
			name: "unsupported provider type",
			cfg: Config{
				Providers: map[string]ProviderConfig{"x": {Type: "anthropic", BaseURL: "http://x"}},
			},
		},
		{
			name: "missing base_url",
			cfg: Config{
				Providers: map[string]ProviderConfig{"x": {Type: "openai"}},
			},
		},
		{
			name: "model references unknown provider",
			cfg: Config{
				Providers: map[string]ProviderConfig{"a": {BaseURL: "http://a"}},
				Models:    map[string]ModelConfig{"fast": {Provider: "missing", Model: "m"}},
			},
		},
		{
			name: "default_model unknown",
			cfg: Config{
				Agent:     AgentConfig{DefaultModel: "nope"},
				Providers: map[string]ProviderConfig{"a": {BaseURL: "http://a"}},
			},
		},
		{
			name: "negative max_steps",
			cfg: Config{
				Agent:     AgentConfig{MaxSteps: -1},
				Providers: map[string]ProviderConfig{"a": {BaseURL: "http://a"}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			if err := NormalizeAndValidate(&cfg); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestConfigManagerHotReload(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := st.EnsureConfig()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := NewConfigManager(st.ConfigPath(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	initialGen := mgr.Generation()

	// Write a valid updated config with a newer mtime.
	updated := `{
  "version": 1,
  "server": {"addr": ":8080"},
  "agent": {"default_model": "fast", "max_steps": 12},
  "providers": {"ollama": {"type": "openai", "base_url": "http://localhost:11434/v1"}},
  "models": {"fast": {"provider": "ollama", "model": "gemma4:cloud", "name": "Gemma 4"}}
}`
	if err := os.WriteFile(st.ConfigPath(), []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(st.ConfigPath(), future, future)

	got, gen := mgr.CurrentWithGeneration()
	if gen <= initialGen {
		t.Fatalf("expected generation to increase (%d -> %d)", initialGen, gen)
	}
	if got.Agent.DefaultModel != "fast" || got.Agent.MaxSteps != 12 {
		t.Fatalf("unexpected reloaded config: %+v", got.Agent)
	}

	// Write an invalid config; manager must keep previous valid config.
	if err := os.WriteFile(st.ConfigPath(), []byte(`{invalid json`), 0o600); err != nil {
		t.Fatal(err)
	}
	future2 := future.Add(2 * time.Second)
	_ = os.Chtimes(st.ConfigPath(), future2, future2)

	kept, gen2 := mgr.CurrentWithGeneration()
	if gen2 != gen {
		t.Fatalf("expected generation unchanged on invalid reload: %d != %d", gen2, gen)
	}
	if kept.Agent.DefaultModel != "fast" || kept.Agent.MaxSteps != 12 {
		t.Fatalf("expected previous config retained, got %+v", kept.Agent)
	}
}

func TestSessionJSONLCRUDLargeAndRecovery(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Invalid session ID rejected.
	if err := st.CreateSession(SessionMeta{ID: "../escape"}); err == nil {
		t.Fatalf("expected invalid session id error")
	}
	if _, err := st.LoadSession("UPPERCASE"); err == nil {
		t.Fatalf("expected uppercase session id error")
	}

	t0 := time.Now().UTC().Add(-2 * time.Minute)
	t1 := time.Now().UTC().Add(-1 * time.Minute)

	if err := st.CreateSession(SessionMeta{ID: "aaaa1111", Title: "older", CreatedAt: t0, UpdatedAt: t0}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: "bbbb2222", Title: "newer", CreatedAt: t1, UpdatedAt: t1, Model: "fast"}); err != nil {
		t.Fatal(err)
	}

	// Append large >100KB tool output message to test bufio.Reader (no 64KB scanner cap).
	big := strings.Repeat("x", 120*1024)
	if err := st.AppendMessages("aaaa1111",
		MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "run"}, Timestamp: t1.Add(10 * time.Second)},
		MessageEntry{Message: llm.Message{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "bash", Content: big}, IsError: true, DurationMs: 42, Timestamp: t1.Add(11 * time.Second)},
	); err != nil {
		t.Fatal(err)
	}

	// Update metadata title.
	if err := st.UpdateSessionMeta("aaaa1111", SessionMeta{ID: "aaaa1111", Title: "updated title", CreatedAt: t0, UpdatedAt: t1.Add(12 * time.Second)}); err != nil {
		t.Fatal(err)
	}

	// Simulate truncated trailing line (crash mid-write).
	p := filepath.Join(st.SessionsDir(), "aaaa1111.jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"message","message":{"role":"assistant","con`)
	_ = f.Close()

	loaded, err := st.LoadSession("aaaa1111")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if loaded.Meta.Title != "updated title" || loaded.Meta.MessageCount != 2 {
		t.Fatalf("unexpected meta: %+v", loaded.Meta)
	}
	if len(loaded.Messages) != 2 || len(loaded.Messages[1].Content) != len(big) {
		t.Fatalf("expected full 120KB message restored, got len=%d", len(loaded.Messages))
	}
	if !loaded.Messages[1].IsError || loaded.Messages[1].DurationMs != 42 {
		t.Fatalf("expected tool metadata restored, got %+v", loaded.Messages[1])
	}

	// ListSessions sorts by UpdatedAt desc (aaaa1111 was updated after bbbb2222).
	list, err := st.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "aaaa1111" || list[1].ID != "bbbb2222" {
		t.Fatalf("unexpected session list order: %+v", list)
	}

	if err := st.DeleteSession("bbbb2222"); err != nil {
		t.Fatal(err)
	}
	list2, err := st.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list2) != 1 || list2[0].ID != "aaaa1111" {
		t.Fatalf("unexpected list after delete: %+v", list2)
	}
}

func TestPruneBashSpills(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(st.BashSpillDir(), "goru-bash-old.log")
	newFile := filepath.Join(st.BashSpillDir(), "goru-bash-new.log")
	otherFile := filepath.Join(st.BashSpillDir(), "keep-me.txt")
	for _, p := range []string{oldFile, newFile, otherFile} {
		if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	_ = os.Chtimes(oldFile, oldTime, oldTime)
	_ = os.Chtimes(otherFile, oldTime, oldTime)

	if err := st.PruneBashSpills(7 * 24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expected old spill file removed")
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("expected new spill file retained: %v", err)
	}
	if _, err := os.Stat(otherFile); err != nil {
		t.Fatalf("expected non-spill file retained: %v", err)
	}
}

func TestSessionCompactionRoundTripAndBuildActiveHistory(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Add(-5 * time.Minute)
	if err := st.CreateSession(SessionMeta{ID: "cccc3333", Title: "compact me", CreatedAt: t0, UpdatedAt: t0}); err != nil {
		t.Fatal(err)
	}
	entries := []MessageEntry{
		{Message: llm.Message{Role: llm.RoleUser, Content: "u1"}, Timestamp: t0.Add(time.Second)},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: "a1"}, Usage: &llm.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120}, Timestamp: t0.Add(2 * time.Second)},
		{Message: llm.Message{Role: llm.RoleUser, Content: "u2"}, Timestamp: t0.Add(3 * time.Second)},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: "a2"}, Timestamp: t0.Add(4 * time.Second)},
	}
	if err := st.AppendMessages("cccc3333", entries...); err != nil {
		t.Fatal(err)
	}
	cmp := CompactionEntry{
		ID:             "cmp_12345678",
		Trigger:        "manual",
		FirstKeptIndex: 2,
		AtMessageIndex: 4,
		TokensBefore:   120,
		Summary:        "## Goal\nTest compaction",
		ReadFiles:      []string{"a.go"},
		ModifiedFiles:  []string{"b.go"},
		Timestamp:      t0.Add(5 * time.Second),
	}
	if err := st.AppendCompaction("cccc3333", cmp); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.LoadSession("cccc3333")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.MessageCount != 4 {
		t.Fatalf("message_count = %d, want 4", loaded.Meta.MessageCount)
	}
	if loaded.Messages[1].Usage == nil || loaded.Messages[1].Usage.TotalTokens != 120 {
		t.Fatalf("expected usage persisted on message[1], got %+v", loaded.Messages[1].Usage)
	}
	if len(loaded.Compactions) != 1 || loaded.Compactions[0].ID != cmp.ID || loaded.Compactions[0].FirstKeptIndex != 2 {
		t.Fatalf("unexpected compactions: %+v", loaded.Compactions)
	}

	active, latest, offset := BuildActiveHistory(loaded.Messages, loaded.Compactions)
	if latest == nil || offset != 2 {
		t.Fatalf("expected latest compaction and offset=2, got latest=%v offset=%d", latest, offset)
	}
	if len(active) != 3 {
		t.Fatalf("expected 3 active messages (checkpoint + u2 + a2), got %d", len(active))
	}
	if !strings.Contains(active[0].Content, "## Goal\nTest compaction") {
		t.Fatalf("unexpected checkpoint content: %q", active[0].Content)
	}
	if active[1].Content != "u2" || active[2].Content != "a2" {
		t.Fatalf("unexpected kept messages: %+v", active[1:])
	}
}

func TestConfigManagerUpdateModelContextWindow(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := st.EnsureConfig()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := NewConfigManager(st.ConfigPath(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Discovered model form creates an explicit entry in config.json.
	updated, err := mgr.UpdateModelContextWindow("ollama/qwen3:32b", 65536)
	if err != nil {
		t.Fatalf("UpdateModelContextWindow: %v", err)
	}
	mc, ok := updated.Models["ollama/qwen3:32b"]
	if !ok || mc.ContextWindow != 65536 || mc.Provider != "ollama" || mc.Model != "qwen3:32b" {
		t.Fatalf("unexpected updated model config: %+v", mc)
	}

	// Reload from disk to confirm persistence.
	reloaded, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Models["ollama/qwen3:32b"].ContextWindow != 65536 {
		t.Fatalf("expected persisted context_window=65536, got %+v", reloaded.Models)
	}

	// Invalid inputs rejected.
	if _, err := mgr.UpdateModelContextWindow("unknown", 32000); err == nil {
		t.Fatalf("expected error for unknown model")
	}
	if _, err := mgr.UpdateModelContextWindow("ollama/qwen3:32b", -1); err == nil {
		t.Fatalf("expected error for negative context_window")
	}
}
