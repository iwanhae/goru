package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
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
	for _, sub := range []string{st.HomeDir(), st.SessionsDir(), st.ShellSpillDir()} {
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
	if cfg.Server.Addr != "127.0.0.1:8080" || cfg.Providers["ollama"].BaseURL != "http://localhost:11434/v1" {
		t.Fatalf("unexpected default config: %+v", cfg)
	}
	if !cfg.Providers["ollama"].AutoDiscover {
		t.Fatalf("expected ollama auto_discover=true")
	}

	info, err := os.Stat(st.ConfigPath())
	if err != nil {
		t.Fatalf("stat config.json: %v", err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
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
	if got := ResolveAPIKey("$GORU_TEST_KEY"); got != "$GORU_TEST_KEY" {
		t.Fatalf("$VAR must remain literal = %q", got)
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
	t.Setenv("GORU_TEST_UNSET_KEY", "")
	if got := ResolveAPIKey("${GORU_TEST_UNSET_KEY}"); got != "" {
		t.Fatalf("unset env = %q", got)
	}
}

func TestEnsureConfigFailsFastOnCorruptOrInvalidConfigWithoutOverwriting(t *testing.T) {
	for name, raw := range map[string]string{
		"corrupt json":   `{"broken": [`,
		"invalid config": `{"server": {"addr": "127.0.0.1:8080"}, "agent": {"max_steps": -1}, "providers": {"p": {"type": "openai", "base_url": "http://p/v1"}}, "models": {}}`,
	} {
		t.Run(name, func(t *testing.T) {
			st, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(st.ConfigPath(), []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := st.EnsureConfig(); err == nil {
				t.Fatalf("expected EnsureConfig to reject %s", name)
			}
			after, err := os.ReadFile(st.ConfigPath())
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != raw {
				t.Fatalf("a rejected config must not be overwritten, got %q", after)
			}
		})
	}
}

func TestNormalizeAndValidateErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		wantIn string
	}{
		{
			name:   "no providers",
			mutate: func(cfg *Config) { cfg.Providers = nil },
		},
		{
			name: "unsupported provider type",
			mutate: func(cfg *Config) {
				cfg.Providers = map[string]ProviderConfig{"x": {Type: "anthropic", BaseURL: "http://x"}}
			},
		},
		{
			name: "missing provider type",
			mutate: func(cfg *Config) {
				cfg.Providers = map[string]ProviderConfig{"x": {BaseURL: "http://x"}}
			},
			wantIn: `provider "x" has unsupported type ""`,
		},
		{
			name: "missing base_url",
			mutate: func(cfg *Config) {
				cfg.Providers = map[string]ProviderConfig{"x": {Type: "openai"}}
			},
		},
		{
			name: "model references unknown provider",
			mutate: func(cfg *Config) {
				cfg.Providers = map[string]ProviderConfig{"a": {Type: "openai", BaseURL: "http://a"}}
				cfg.Models = map[string]ModelConfig{"fast": {Provider: "missing", Model: "m"}}
			},
		},
		{
			name:   "default_model unknown",
			mutate: func(cfg *Config) { cfg.Agent.DefaultModel = "nope" },
		},
		{
			name:   "negative max_steps",
			mutate: func(cfg *Config) { cfg.Agent.MaxSteps = -1 },
		},
		{
			name:   "compaction model unknown",
			mutate: func(cfg *Config) { cfg.Agent.Compaction.Model = "nonexistent/model" },
		},
		{
			name: "negative header_timeout_sec",
			mutate: func(cfg *Config) {
				p := cfg.Providers["ollama"]
				p.HeaderTimeoutSec = -1
				cfg.Providers["ollama"] = p
			},
			wantIn: `provider "ollama" header_timeout_sec must be >= 0`,
		},
		{
			name: "negative chunk_idle_timeout_sec",
			mutate: func(cfg *Config) {
				p := cfg.Providers["ollama"]
				p.ChunkIdleTimeoutSec = -1
				cfg.Providers["ollama"] = p
			},
			wantIn: `provider "ollama" chunk_idle_timeout_sec must be >= 0`,
		},
		{
			name:   "missing compaction enabled",
			mutate: func(cfg *Config) { cfg.Agent.Compaction.Enabled = nil },
			wantIn: "agent.compaction.enabled is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.mutate(&cfg)
			err := normalizeAndValidate(&cfg)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if tc.wantIn != "" && !strings.Contains(err.Error(), tc.wantIn) {
				t.Fatalf("expected error for %s to contain %q, got %v", tc.name, tc.wantIn, err)
			}
		})
	}
}

func TestNormalizeAndValidateOpenCodeGoBaseURL(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers["go"] = ProviderConfig{Type: ProviderTypeOpenCodeGo}
	if err := normalizeAndValidate(&cfg); err != nil {
		t.Fatalf("normalize opencode-go default: %v", err)
	}
	if got := cfg.Providers["go"].BaseURL; got != DefaultOpenCodeGoBaseURL {
		t.Fatalf("opencode-go default base_url = %q, want %q", got, DefaultOpenCodeGoBaseURL)
	}

	custom := DefaultConfig()
	custom.Providers["go"] = ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: "https://gateway.example/go/"}
	if err := normalizeAndValidate(&custom); err != nil {
		t.Fatalf("normalize opencode-go custom base: %v", err)
	}
	if got := custom.Providers["go"].BaseURL; got != "https://gateway.example/go/" {
		t.Fatalf("explicit opencode-go base_url must be kept, got %q", got)
	}

	invalid := DefaultConfig()
	invalid.Providers["go"] = ProviderConfig{Type: ProviderTypeOpenCodeGo, BaseURL: "https://opencode.ai/inference/go/openai/v1/"}
	if err := normalizeAndValidate(&invalid); err == nil || !strings.Contains(err.Error(), "API root") {
		t.Fatalf("expected an explicit error for a chat base on opencode-go, got %v", err)
	}
}

func TestNormalizeAndValidateRequiresShellNumbers(t *testing.T) {
	cfg := DefaultConfig()
	if err := normalizeAndValidate(&cfg); err != nil {
		t.Fatal(err)
	}
	want := ShellToolConfig{DefaultTimeoutSec: defaultShellTimeoutSec, MaxTimeoutSec: defaultShellMaxTimeoutSec, SpillRetentionDays: defaultSpillRetentionDays}
	if cfg.Tools.Shell != want {
		t.Fatalf("default shell numbers mismatch, got %+v", cfg.Tools.Shell)
	}

	explicit := ShellToolConfig{DefaultTimeoutSec: 30, MaxTimeoutSec: 45, SpillRetentionDays: 2}
	cfg = DefaultConfig()
	cfg.Tools.Shell = explicit
	if err := normalizeAndValidate(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Tools.Shell != explicit {
		t.Fatalf("positive shell numbers must be kept, got %+v", cfg.Tools.Shell)
	}

	for _, field := range []string{"default", "max", "retention"} {
		cfg = DefaultConfig()
		switch field {
		case "default":
			cfg.Tools.Shell.DefaultTimeoutSec = 0
		case "max":
			cfg.Tools.Shell.MaxTimeoutSec = 0
		case "retention":
			cfg.Tools.Shell.SpillRetentionDays = 0
		}
		var fieldErr *FieldError
		if err := normalizeAndValidate(&cfg); err == nil || !errors.As(err, &fieldErr) {
			t.Fatalf("explicit zero %s shell number must be rejected, got %v", field, err)
		}
	}
}

func TestLoadConfigRejectsInvalidShellNumbers(t *testing.T) {
	cases := []struct {
		field string
		set   func(*ShellToolConfig)
	}{
		{"tools.shell.default_timeout_sec", func(s *ShellToolConfig) { s.DefaultTimeoutSec = -5 }},
		{"tools.shell.max_timeout_sec", func(s *ShellToolConfig) { s.MaxTimeoutSec = -600 }},
		{"tools.shell.spill_retention_days", func(s *ShellToolConfig) { s.SpillRetentionDays = -7 }},
		{"tools.shell.default_timeout_sec", func(s *ShellToolConfig) { s.DefaultTimeoutSec = 0 }},
		{"tools.shell.max_timeout_sec", func(s *ShellToolConfig) { s.MaxTimeoutSec = 0 }},
		{"tools.shell.spill_retention_days", func(s *ShellToolConfig) { s.SpillRetentionDays = 0 }},
	}
	for _, tc := range cases {
		cfg := DefaultConfig()
		tc.set(&cfg.Tools.Shell)
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := loadConfigFile(path); err == nil || !strings.Contains(err.Error(), tc.field+" must be >= 1") {
			t.Errorf("%s: invalid value must fail loading the config by naming the field, got %v", tc.field, err)
		}
	}
}

func writeConfigAt(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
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
	_, initialGen := mgr.CurrentWithGeneration()

	updated := `{
  "server": {"addr": ":8080"},
  "agent": {"default_model": "fast", "max_steps": 12, "subagents": {"concurrency": 3, "agents": {"reviewer": {"description": "Reviews code", "prompt": "Review carefully.", "tools": ["read", "rg"], "model": "fast", "max_steps": 4}}}},
  "providers": {"ollama": {"type": "openai", "base_url": "http://localhost:11434/v1"}},
  "models": {"fast": {"provider": "ollama", "model": "gemma4:cloud", "name": "Gemma 4"}}
}`
	future := time.Now().Add(2 * time.Second)
	writeConfigAt(t, st.ConfigPath(), updated, future)

	got, gen := mgr.CurrentWithGeneration()
	if gen <= initialGen {
		t.Fatalf("expected generation to increase (%d -> %d)", initialGen, gen)
	}
	if got.Agent.DefaultModel != "fast" || got.Agent.MaxSteps != 12 {
		t.Fatalf("unexpected reloaded config: %+v", got.Agent)
	}
	reviewer, ok := got.Agent.Subagents.Agents["reviewer"]
	if got.Agent.Subagents.Concurrency != 3 || !ok || reviewer.Description != "Reviews code" || reviewer.Prompt != "Review carefully." || !slices.Equal(reviewer.Tools, []string{"read", "rg"}) || reviewer.Model != "fast" || reviewer.MaxSteps == nil || *reviewer.MaxSteps != 4 {
		t.Fatalf("unexpected reloaded subagents config: %+v", got.Agent.Subagents)
	}

	invalid := []struct {
		name string
		file string
	}{
		{name: "invalid json", file: `{invalid json`},
		{name: "negative default_timeout_sec", file: `{
  "server": {"addr": ":8080"},
  "agent": {"default_model": "fast", "max_steps": 12},
  "providers": {"ollama": {"type": "openai", "base_url": "http://localhost:11434/v1"}},
  "models": {"fast": {"provider": "ollama", "model": "gemma4:cloud", "name": "Gemma 4"}},
  "tools": {"shell": {"default_timeout_sec": -5}}
}`},
		{name: "subagent management tool", file: `{
  "server": {"addr": ":8080"},
  "agent": {"default_model": "fast", "max_steps": 12, "subagents": {"agents": {"reviewer": {"description": "Reviews code", "prompt": "Review carefully.", "tools": ["task"]}}}},
  "providers": {"ollama": {"type": "openai", "base_url": "http://localhost:11434/v1"}},
  "models": {"fast": {"provider": "ollama", "model": "gemma4:cloud", "name": "Gemma 4"}}
}`},
	}
	for i, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			writeConfigAt(t, st.ConfigPath(), tc.file, future.Add(time.Duration(i+1)*2*time.Second))

			kept, keptGen := mgr.CurrentWithGeneration()
			if keptGen != gen {
				t.Fatalf("expected generation unchanged on invalid reload: %d != %d", keptGen, gen)
			}
			if !reflect.DeepEqual(kept, got) {
				t.Fatalf("expected previous config retained after an invalid reload, got %+v", kept)
			}
		})
	}

	recovered := strings.Replace(updated, `"max_steps": 12`, `"max_steps": 13`, 1)
	writeConfigAt(t, st.ConfigPath(), recovered, future.Add(time.Minute))
	recoveredCfg, recoveredGen := mgr.CurrentWithGeneration()
	if recoveredGen <= gen || recoveredCfg.Agent.MaxSteps != 13 {
		t.Fatalf("expected a later valid write to reload after invalid attempts, got generation %d -> %d max_steps=%d", gen, recoveredGen, recoveredCfg.Agent.MaxSteps)
	}
}

func TestSessionJSONLCRUDLargeAndRecovery(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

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

	big := strings.Repeat("x", 120*1024)
	if _, err := st.AppendCommit("aaaa1111", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "run"}, Timestamp: t1.Add(10 * time.Second)}, {Message: llm.Message{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "shell", Content: big}, IsError: true, DurationMs: 42, Timestamp: t1.Add(11 * time.Second)}}}); err != nil {
		t.Fatal(err)
	}

	if _, err := st.AppendCommit("aaaa1111", Commit{Meta: &SessionMeta{ID: "aaaa1111", Title: "updated title", CreatedAt: t0, UpdatedAt: t1.Add(12 * time.Second)}}); err != nil {
		t.Fatal(err)
	}

	p := filepath.Join(st.SessionsDir(), "aaaa1111.jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"commit","message":{"role":"assistant","con`)
	_ = f.Close()

	loaded, err := st.LoadSession("aaaa1111")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if loaded.Meta.Title != "updated title" {
		t.Fatalf("unexpected meta: %+v", loaded.Meta)
	}
	if len(loaded.Messages) != 2 || len(loaded.Messages[1].Content) != len(big) {
		t.Fatalf("expected full 120KB message restored, got len=%d", len(loaded.Messages))
	}
	if !loaded.Messages[1].IsError || loaded.Messages[1].DurationMs != 42 {
		t.Fatalf("expected tool metadata restored, got %+v", loaded.Messages[1])
	}

	if err := os.WriteFile(filepath.Join(st.SessionsDir(), "notes.txt"), []byte("not a session\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := st.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if got := sessionIDs(list); !slices.Equal(got, []string{"aaaa1111", "bbbb2222"}) {
		t.Fatalf("unexpected session list: %v", got)
	}

	if err := st.DeleteSession("bbbb2222"); err != nil {
		t.Fatal(err)
	}
	list2, err := st.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if got := sessionIDs(list2); !slices.Equal(got, []string{"aaaa1111"}) {
		t.Fatalf("unexpected list after delete: %v", got)
	}
}

func sessionIDs(list []*StoredSession) []string {
	ids := make([]string, len(list))
	for i, ss := range list {
		ids[i] = ss.Meta.ID
	}
	slices.Sort(ids)
	return ids
}

func TestSessionCompactionRoundTrip(t *testing.T) {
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
	if _, err := st.AppendCommit("cccc3333", Commit{Messages: entries}); err != nil {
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
	if _, err := st.AppendCommit("cccc3333", Commit{Compaction: &cmp}); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.LoadSession("cccc3333")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 4 {
		t.Fatalf("expected the four appended messages, got %d", len(loaded.Messages))
	}
	if loaded.Messages[1].Usage == nil || loaded.Messages[1].Usage.TotalTokens != 120 {
		t.Fatalf("expected usage persisted on message[1], got %+v", loaded.Messages[1].Usage)
	}
	if len(loaded.Compactions) != 1 {
		t.Fatalf("unexpected compactions: %+v", loaded.Compactions)
	}
	got := loaded.Compactions[0]
	if got.ID != cmp.ID || got.Trigger != cmp.Trigger || got.FirstKeptIndex != cmp.FirstKeptIndex || got.AtMessageIndex != cmp.AtMessageIndex || got.TokensBefore != cmp.TokensBefore || got.Summary != cmp.Summary {
		t.Fatalf("compaction mismatch: got=%+v want=%+v", got, cmp)
	}
	if len(got.ReadFiles) != 1 || got.ReadFiles[0] != "a.go" {
		t.Fatalf("read_files mismatch: %+v", got.ReadFiles)
	}
	if len(got.ModifiedFiles) != 1 || got.ModifiedFiles[0] != "b.go" {
		t.Fatalf("modified_files mismatch: %+v", got.ModifiedFiles)
	}
	if !got.Timestamp.Equal(cmp.Timestamp) {
		t.Fatalf("timestamp mismatch: got=%v want=%v", got.Timestamp, cmp.Timestamp)
	}
}

func TestLoadSessionRejectsCorruptCompleteRecord(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: "cccc3333", Title: "torn"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendCommit("cccc3333", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "first"}}}}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(st.SessionsDir(), "cccc3333.jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"commit","messages":[{"role":"user","content":"tor` + "\n")
	_ = f.Close()
	if _, err := st.LoadSession("cccc3333"); err == nil {
		t.Fatal("a corrupt complete record must fail load explicitly")
	}
}
func TestConfigManagerUpdateReturnsConflictForExternalEdits(t *testing.T) {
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
	_, staleGen := mgr.CurrentWithGeneration()

	edited := cfg
	edited.Models = map[string]ModelConfig{"external": {Provider: "ollama", Model: "external-model"}}
	raw, err := json.Marshal(edited)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	writeConfigAt(t, st.ConfigPath(), string(raw), future)

	mutated := false
	if _, _, err := mgr.Update(staleGen, func(cfg *Config) error {
		mutated = true
		cfg.Agent.MaxSteps = 99
		return nil
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict for a stale revision, got %v", err)
	}
	if mutated {
		t.Fatal("mutate must not run when the revision is stale")
	}
	reloaded, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if mc := reloaded.Models["external"]; mc.Model != "external-model" {
		t.Fatalf("stale update must preserve the external edit, got %+v", reloaded.Models)
	}
	if reloaded.Agent.MaxSteps == 99 {
		t.Fatal("stale update must not persist changes")
	}
	_, currentGen := mgr.CurrentWithGeneration()
	if currentGen <= staleGen {
		t.Fatalf("expected the valid external edit to bump the revision: %d -> %d", staleGen, currentGen)
	}
}

func TestConfigManagerUpdatePersistsAndLeavesStateOnFailure(t *testing.T) {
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
	_, gen := mgr.CurrentWithGeneration()

	updated, revision, err := mgr.Update(gen, func(cfg *Config) error {
		cfg.Models["qwen"] = ModelConfig{Provider: "ollama", Model: "qwen3:32b", ContextWindow: 65536}
		return nil
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if revision != gen+1 || updated.Models["qwen"].ContextWindow != 65536 {
		t.Fatalf("unexpected update result: revision=%d gen=%d models=%+v", revision, gen, updated.Models)
	}
	info, err := os.Stat(st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.json mode 0600 after atomic rewrite, got %o", info.Mode().Perm())
	}
	reloaded, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Models["qwen"].ContextWindow != 65536 {
		t.Fatalf("expected persisted model, got %+v", reloaded.Models)
	}
	current, currentGen := mgr.CurrentWithGeneration()
	if currentGen != revision || !reflect.DeepEqual(current, updated) {
		t.Fatalf("expected manager state to match the returned update: gen=%d rev=%d", currentGen, revision)
	}

	failures := []struct {
		name   string
		mutate func(*Config) error
	}{
		{name: "mutate error", mutate: func(*Config) error { return errors.New("boom") }},
		{name: "validation error", mutate: func(cfg *Config) error { cfg.Agent.MaxSteps = -1; return nil }},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			rawBefore, err := os.ReadFile(st.ConfigPath())
			if err != nil {
				t.Fatal(err)
			}
			before, beforeGen := mgr.CurrentWithGeneration()
			if _, _, err := mgr.Update(beforeGen, tc.mutate); err == nil {
				t.Fatalf("expected %s to fail", tc.name)
			}
			rawAfter, err := os.ReadFile(st.ConfigPath())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(rawAfter, rawBefore) {
				t.Fatalf("%s must leave config.json byte for byte unchanged", tc.name)
			}
			after, afterGen := mgr.CurrentWithGeneration()
			if afterGen != beforeGen {
				t.Fatalf("%s must not bump the revision: got %d want %d", tc.name, afterGen, beforeGen)
			}
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("%s must leave the in-memory config unchanged", tc.name)
			}
		})
	}
}

func TestConfigManagerUpdateWriteFailureLeavesState(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := st.EnsureConfig()
	if err != nil {
		t.Fatal(err)
	}
	configPath := st.ConfigPath()
	if err := os.Remove(configPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(configPath, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(configPath, "keep.txt")
	if err := os.WriteFile(marker, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	mgr := &ConfigManager{
		path:        configPath,
		initialAddr: cfg.Server.Addr,
		cfg:         cloneConfig(cfg),
		gen:         1,
		modTime:     info.ModTime(),
		size:        info.Size(),
	}
	_, _, err = mgr.Update(1, func(cfg *Config) error {
		cfg.Agent.MaxSteps = 11
		return nil
	})
	if err == nil {
		t.Fatal("expected the config write to fail")
	}
	current, gen := mgr.CurrentWithGeneration()
	if gen != 1 || current.Agent.MaxSteps != cfg.Agent.MaxSteps {
		t.Fatalf("failed write must leave memory and revision unchanged: gen=%d max_steps=%d", gen, current.Agent.MaxSteps)
	}
	raw, err := os.ReadFile(marker)
	if err != nil || string(raw) != "kept" {
		t.Fatalf("failed write must leave existing path contents unchanged: %q err=%v", raw, err)
	}
}

func TestConfigManagerUpdateRefusesBrokenExternalFile(t *testing.T) {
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
	_, gen := mgr.CurrentWithGeneration()

	broken := `{"providers": {"p": {"type": "openai", "base_url": ""}}, "server": {"addr": ":8080"}}`
	future := time.Now().Add(2 * time.Second)
	writeConfigAt(t, st.ConfigPath(), broken, future)

	kept, keptGen := mgr.CurrentWithGeneration()
	if keptGen != gen || kept.Providers["ollama"].BaseURL != cfg.Providers["ollama"].BaseURL {
		t.Fatalf("invalid external reload must keep previous config and revision: gen %d -> %d", gen, keptGen)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		mutated := false
		_, _, err := mgr.Update(gen, func(cfg *Config) error {
			mutated = true
			cfg.Agent.MaxSteps = 7
			return nil
		})
		var fieldErr *FieldError
		var reloadErr *ConfigReloadError
		if err == nil || errors.Is(err, ErrRevisionConflict) || errors.As(err, &fieldErr) || !errors.As(err, &reloadErr) {
			t.Fatalf("attempt %d: expected an opaque ConfigReloadError, got %#v", attempt, err)
		}
		if mutated {
			t.Fatalf("attempt %d: mutate must not run while the config file is broken", attempt)
		}
		raw, readErr := os.ReadFile(st.ConfigPath())
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(raw) != broken {
			t.Fatalf("attempt %d: update must not overwrite a broken config file, got %s", attempt, raw)
		}
	}
}

func TestLoadConfigRejectsLegacyProviderAndModelKeys(t *testing.T) {
	cases := []struct {
		name  string
		cfg   func(*Config)
		field string
	}{
		{
			name: "legacy provider name",
			cfg: func(cfg *Config) {
				cfg.Providers["legacy provider"] = ProviderConfig{Type: ProviderTypeOpenAI, BaseURL: "http://legacy/v1"}
			},
			field: "name",
		},
		{
			name: "legacy provider slash name",
			cfg: func(cfg *Config) {
				cfg.Providers["legacy/provider"] = ProviderConfig{Type: ProviderTypeOpenAI, BaseURL: "http://legacy/v1"}
			},
			field: "name",
		},
		{
			name: "blank provider name",
			cfg: func(cfg *Config) {
				cfg.Providers["   "] = ProviderConfig{Type: ProviderTypeOpenAI, BaseURL: "http://p/v1"}
			},
			field: "name",
		},
		{
			name: "legacy model alias with spaces",
			cfg: func(cfg *Config) {
				cfg.Models[" spaced "] = ModelConfig{Provider: "ollama", Model: "m"}
			},
			field: "alias",
		},
		{
			name: "legacy model alias with slash",
			cfg: func(cfg *Config) {
				cfg.Models["legacy/dyn%"] = ModelConfig{Provider: "missing", Model: "dyn"}
			},
			field: "alias",
		},
		{
			name: "blank model alias",
			cfg: func(cfg *Config) {
				cfg.Models["   "] = ModelConfig{Provider: "ollama", Model: "m"}
			},
			field: "alias",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.cfg(&cfg)
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			var fieldErr *FieldError
			if _, err := loadConfigFile(path); err == nil || !errors.As(err, &fieldErr) || fieldErr.Field != tc.field {
				t.Fatalf("expected load rejection with FieldError %q, got %v", tc.field, err)
			}
		})
	}
}

func TestValidateName(t *testing.T) {
	for _, valid := range []string{"a", "A", "0", "openai", "my-provider_1.2", strings.Repeat("a", 64)} {
		if err := ValidateName(valid, "name"); err != nil {
			t.Errorf("expected %q to be accepted, got %v", valid, err)
		}
	}
	for _, invalid := range []string{"", " ", " name", "name ", "a/b", "a%2Fb", "a?b", "a#b", ".", "..", "-a", "_a", "한글", strings.Repeat("a", 65)} {
		err := ValidateName(invalid, "name")
		if err == nil {
			t.Errorf("expected %q to be rejected", invalid)
			continue
		}
		var fieldErr *FieldError
		if !errors.As(err, &fieldErr) || fieldErr.Field != "name" || fieldErr.Message != nameRuleMessage {
			t.Errorf("unexpected error for %q: %#v", invalid, err)
		}
	}
}

func TestValidateModelKey(t *testing.T) {
	providers := map[string]ProviderConfig{"p": {Type: ProviderTypeOpenAI, BaseURL: "http://p/v1"}}
	for _, key := range []string{"fast", "my-alias_1.2", "p/dynamic", "p/org/model"} {
		if err := ValidateModelKey(key, providers); err != nil {
			t.Errorf("ValidateModelKey(%q) unexpected error: %v", key, err)
		}
	}
	for _, key := range []string{"", " spaced ", "p/", "/model", "ghost/model", "p/ dynamic", "p /dynamic", "bad/name"} {
		err := ValidateModelKey(key, providers)
		var fieldErr *FieldError
		if err == nil || !errors.As(err, &fieldErr) || fieldErr.Field != "alias" {
			t.Errorf("ValidateModelKey(%q) expected alias FieldError, got %v", key, err)
		}
	}
}

func TestValidateServerAddr(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"127.0.0.1:08080", "127.0.0.1:8080"},
		{" 127.0.0.1:8080 ", "127.0.0.1:8080"},
		{":8080", ":8080"},
		{"[::1]:8080", "[::1]:8080"},
		{"localhost:1", "localhost:1"},
		{"example.com:65535", "example.com:65535"},
	} {
		got, err := ValidateServerAddr(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("ValidateServerAddr(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{
		"",
		"   ",
		"127.0.0.1",
		":0",
		":65536",
		"127.0.0.1:http",
		"127.0.0.1:+80",
		"::1:8080",
		"[::1%lo]:8080",
		"user@host:80",
		"example.com.:80",
		"-bad:80",
		"bad-:80",
		strings.Repeat("a", 64) + ":80",
	} {
		got, err := ValidateServerAddr(raw)
		if err == nil {
			t.Errorf("expected %q to be rejected, got %q", raw, got)
			continue
		}
		var fieldErr *FieldError
		if !errors.As(err, &fieldErr) || fieldErr.Field != "addr" || fieldErr.Message != serverAddrRuleMessage {
			t.Errorf("unexpected error for %q: %#v", raw, err)
		}
	}
}

func TestValidateShellErrors(t *testing.T) {
	valid := ShellToolConfig{DefaultTimeoutSec: 10, MaxTimeoutSec: 20, SpillRetentionDays: 3}
	if err := ValidateShell(valid); err != nil {
		t.Fatalf("valid shell rejected: %v", err)
	}
	cases := []struct {
		name  string
		shell ShellToolConfig
		field string
	}{
		{name: "zero default", shell: ShellToolConfig{MaxTimeoutSec: 20, SpillRetentionDays: 3}, field: "tools.shell.default_timeout_sec"},
		{name: "zero max", shell: ShellToolConfig{DefaultTimeoutSec: 10, SpillRetentionDays: 3}, field: "tools.shell.max_timeout_sec"},
		{name: "default over max", shell: ShellToolConfig{DefaultTimeoutSec: 30, MaxTimeoutSec: 20, SpillRetentionDays: 3}, field: "tools.shell.default_timeout_sec"},
		{name: "zero retention", shell: ShellToolConfig{DefaultTimeoutSec: 10, MaxTimeoutSec: 20}, field: "tools.shell.spill_retention_days"},
		{name: "default overflow", shell: ShellToolConfig{DefaultTimeoutSec: int(maxTimeoutSec) + 1, MaxTimeoutSec: 20, SpillRetentionDays: 3}, field: "tools.shell.default_timeout_sec"},
		{name: "max overflow", shell: ShellToolConfig{DefaultTimeoutSec: 10, MaxTimeoutSec: int(maxTimeoutSec) + 1, SpillRetentionDays: 3}, field: "tools.shell.max_timeout_sec"},
		{name: "retention overflow", shell: ShellToolConfig{DefaultTimeoutSec: 10, MaxTimeoutSec: 20, SpillRetentionDays: int(maxSpillRetentionDays) + 1}, field: "tools.shell.spill_retention_days"},
	}
	for _, tc := range cases {
		err := ValidateShell(tc.shell)
		var fieldErr *FieldError
		if err == nil || !errors.As(err, &fieldErr) || fieldErr.Field != tc.field {
			t.Errorf("%s: expected FieldError %q, got %#v", tc.name, tc.field, err)
		}
	}
}

func TestValidateCompactionAndTimeoutOverflow(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Agent.Compaction.ReserveTokens != defaultCompactionReserveTokens || cfg.Agent.Compaction.KeepRecentTokens != defaultCompactionKeepRecentTokens {
		t.Fatalf("default compaction tokens mismatch, got %+v", cfg.Agent.Compaction)
	}
	for _, tc := range []struct {
		name  string
		set   func(*Config)
		field string
	}{
		{name: "reserve zero", set: func(c *Config) { c.Agent.Compaction.ReserveTokens = 0 }, field: "agent.compaction.reserve_tokens"},
		{name: "reserve negative", set: func(c *Config) { c.Agent.Compaction.ReserveTokens = -1 }, field: "agent.compaction.reserve_tokens"},
		{name: "keep zero", set: func(c *Config) { c.Agent.Compaction.KeepRecentTokens = 0 }, field: "agent.compaction.keep_recent_tokens"},
		{name: "keep negative", set: func(c *Config) { c.Agent.Compaction.KeepRecentTokens = -1 }, field: "agent.compaction.keep_recent_tokens"},
		{name: "header overflow", set: func(c *Config) {
			p := c.Providers["ollama"]
			p.HeaderTimeoutSec = int(maxTimeoutSec) + 1
			c.Providers["ollama"] = p
		}, field: "header_timeout_sec"},
		{name: "chunk overflow", set: func(c *Config) {
			p := c.Providers["ollama"]
			p.ChunkIdleTimeoutSec = int(maxTimeoutSec) + 1
			c.Providers["ollama"] = p
		}, field: "chunk_idle_timeout_sec"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.set(&cfg)
			err := normalizeAndValidate(&cfg)
			var fieldErr *FieldError
			if err == nil || !errors.As(err, &fieldErr) || fieldErr.Field != tc.field {
				t.Fatalf("expected FieldError %q, got %#v", tc.field, err)
			}
		})
	}
}

func TestAPIKeyEnvVarAndNormalize(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"${GORU_KEY}", "GORU_KEY"},
		{" ${GORU_KEY} ", "GORU_KEY"},
	} {
		name, ok := APIKeyEnvVar(tc.raw)
		if !ok || name != tc.want {
			t.Errorf("APIKeyEnvVar(%q) = %q, %v; want %q, true", tc.raw, name, ok, tc.want)
		}
	}
	for _, raw := range []string{"", "plain", "$", "${}", "$GORU_KEY", " $GORU_KEY ", "$1BAD", "$BAD-NAME", "${A-B}", "${NAME}x", "$NAME/x"} {
		if name, ok := APIKeyEnvVar(raw); ok {
			t.Errorf("APIKeyEnvVar(%q) = %q, true; want false", raw, name)
		}
	}
	for _, tc := range []struct{ raw, want string }{
		{" key ", "key"},
		{"${GORU_KEY}", "${GORU_KEY}"},
		{" ${GORU_KEY} ", "${GORU_KEY}"},
	} {
		got, err := NormalizeAPIKeyValue(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("NormalizeAPIKeyValue(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"", "   ", "$", "$GORU_KEY", "$BAD-NAME", "${A-B}", "line\nbreak", "bell\x7f"} {
		_, err := NormalizeAPIKeyValue(raw)
		var fieldErr *FieldError
		if err == nil || !errors.As(err, &fieldErr) || fieldErr.Field != "api_key" {
			t.Errorf("NormalizeAPIKeyValue(%q) expected api_key FieldError, got %v", raw, err)
		}
	}
}

func TestAppendCommitEdgeCases(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: "aaaa1111", Title: "init"}); err != nil {
		t.Fatal(err)
	}

	if _, err := st.AppendCommit("aaaa1111", Commit{}); err == nil || !strings.Contains(err.Error(), "empty session commit") {
		t.Fatalf("empty commit must fail explicitly, got %v", err)
	}
	if _, err := st.AppendCommit("aaaa1111", Commit{Meta: &SessionMeta{Title: "auto-id"}}); err != nil {
		t.Fatalf("meta commit with empty ID: %v", err)
	}
	if _, err := st.AppendCommit("aaaa1111", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "hello"}}}}); err != nil {
		t.Fatalf("message commit zero ts: %v", err)
	}
	if _, err := st.AppendCommit("aaaa1111", Commit{Compaction: &CompactionEntry{ID: "cmp_1", Trigger: "manual", Summary: "sum"}}); err != nil {
		t.Fatalf("compaction commit zero ts: %v", err)
	}

	loaded, err := st.LoadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.ID != "aaaa1111" || loaded.Meta.Title != "auto-id" {
		t.Fatalf("unexpected meta: %+v", loaded.Meta)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Timestamp.IsZero() {
		t.Fatalf("expected non-zero message timestamp, got %+v", loaded.Messages)
	}
	if len(loaded.Compactions) != 1 || loaded.Compactions[0].Timestamp.IsZero() {
		t.Fatalf("expected non-zero compaction timestamp, got %+v", loaded.Compactions)
	}

	_, err = st.AppendCommit("eeee5555", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "missing"}}}})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing session, got %v", err)
	}
}

func transcriptLines(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return bytes.Count(raw, []byte{'\n'})
}

func TestAppendCommitWritesOneAtomicTurnRecordAndRejectsUnknownSessions(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: "aaaa1111"}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(st.SessionsDir(), "aaaa1111.jsonl")
	entry := MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "first"}}

	if _, err := st.AppendCommit("aaaa1111", Commit{Meta: &SessionMeta{Title: "derived"}, Messages: []MessageEntry{entry}}); err != nil {
		t.Fatalf("meta and message commit: %v", err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit"; got != want {
		t.Fatalf("expected the create meta plus one commit record, got %q", got)
	}

	if _, err := st.AppendCommit("aaaa1111", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "second"}}}}); err != nil {
		t.Fatalf("message commit without meta: %v", err)
	}
	if got, want := strings.Join(transcriptTypes(t, p), ","), "meta,commit,commit"; got != want {
		t.Fatalf("expected a turn without meta to append one commit record, got %q", got)
	}

	loaded, err := st.LoadSession("aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.ID != "aaaa1111" || loaded.Meta.Title != "derived" || len(loaded.Messages) != 2 {
		t.Fatalf("unexpected session after two turns: %+v", loaded)
	}
	if loaded.Messages[0].Content != "first" || loaded.Messages[0].Timestamp.IsZero() {
		t.Fatalf("expected the turn message with a timestamp, got %+v", loaded.Messages[0])
	}

	before := readTranscript(t, p)
	if _, err := st.AppendCommit("aaaa1111", Commit{Meta: &SessionMeta{ID: "bbbb2222", Title: "hijack"}}); err == nil || !strings.Contains(err.Error(), "session id mismatch") {
		t.Fatalf("expected a meta commit with a mismatched id to fail, got %v", err)
	}
	if _, err := st.AppendCommit("aaaa1111", Commit{Meta: &SessionMeta{ID: "bbbb2222", Title: "hijack"}, Messages: []MessageEntry{entry}}); err == nil || !strings.Contains(err.Error(), "session id mismatch") {
		t.Fatalf("expected a turn commit with a mismatched meta id to fail, got %v", err)
	}
	if got := readTranscript(t, p); !bytes.Equal(got, before) {
		t.Fatalf("a rejected metadata update must leave the transcript unchanged, got %q", got)
	}
	afterMismatch, err := st.LoadSession("aaaa1111")
	if err != nil {
		t.Fatalf("LoadSession after rejected mismatches: %v", err)
	}
	if afterMismatch.Meta.Title != "derived" || len(afterMismatch.Messages) != 2 {
		t.Fatalf("rejected mismatches must leave the session loadable and unchanged, got %+v", afterMismatch)
	}

	if _, err := st.AppendCommit("bbbb2222", Commit{Meta: &SessionMeta{Title: "orphan"}, Messages: []MessageEntry{entry}}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for a missing session, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(st.SessionsDir(), "bbbb2222.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a turn must never create its transcript, got %v", err)
	}
}

func TestAppendCommitWritesTheMetaAndTheMessageAllOrNothing(t *testing.T) {
	unencodable := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	entry := MessageEntry{Message: llm.Message{Role: llm.RoleUser, Content: "first"}}

	cases := []struct {
		name  string
		meta  *SessionMeta
		entry MessageEntry
	}{
		{
			name:  "message cannot be encoded",
			meta:  &SessionMeta{Title: "derived"},
			entry: MessageEntry{Message: entry.Message, Timestamp: unencodable},
		},
		{
			name:  "meta cannot be encoded",
			meta:  &SessionMeta{Title: "derived", UpdatedAt: unencodable},
			entry: entry,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := st.CreateSession(SessionMeta{ID: "aaaa1111", Title: "shape"}); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(st.SessionsDir(), "aaaa1111.jsonl")
			before := readTranscript(t, p)

			_, err = st.AppendCommit("aaaa1111", Commit{Meta: tc.meta, Messages: []MessageEntry{tc.entry}})
			if err == nil || !strings.Contains(err.Error(), "marshal session commit") {
				t.Fatalf("expected the encoding failure to fail the turn, got %v", err)
			}
			if got := readTranscript(t, p); !bytes.Equal(got, before) {
				t.Fatalf("a turn whose %s must leave no record behind, got %q", tc.name, got)
			}
			loaded, err := st.LoadSession("aaaa1111")
			if err != nil {
				t.Fatal(err)
			}
			if loaded.Meta.Title != "shape" || len(loaded.Messages) != 0 {
				t.Fatalf("nothing of the rejected turn may load, got %+v", loaded)
			}
		})
	}

	t.Run("a torn turn record commits neither meta nor message", func(t *testing.T) {
		st, p := newSessionStore(t, "aaaa1111")
		if _, err := st.AppendCommit("aaaa1111", Commit{Meta: &SessionMeta{ID: "aaaa1111", Title: "derived"}, Messages: []MessageEntry{entry}}); err != nil {
			t.Fatal(err)
		}
		raw := readTranscript(t, p)
		metaEnd := bytes.Index(raw, []byte("\n")) + 1
		turnBytes := len(raw) - metaEnd
		if turnBytes <= 1 {
			t.Fatalf("fixture turn record too small to tear: %d bytes", turnBytes)
		}
		if err := os.Truncate(p, int64(metaEnd+turnBytes/2)); err != nil {
			t.Fatal(err)
		}

		loaded, err := st.LoadSession("aaaa1111")
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Meta.Title != "shape" || len(loaded.Messages) != 0 {
			t.Fatalf("a torn turn must keep neither derived meta nor its message, got meta=%+v messages=%+v", loaded.Meta, loaded.Messages)
		}
	})
}

func TestDeleteSessionCleansUpSessionLock(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hasLock := func(id string) bool {
		st.locksMu.Lock()
		defer st.locksMu.Unlock()
		_, ok := st.sessionLocks[id]
		return ok
	}

	if err := st.CreateSession(SessionMeta{ID: "dddd4444", Title: "first"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendCommit("dddd4444", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "hi"}}}}); err != nil {
		t.Fatal(err)
	}
	if !hasLock("dddd4444") {
		t.Fatalf("expected session lock to exist before delete")
	}

	if err := st.DeleteSession("dddd4444"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if hasLock("dddd4444") {
		t.Fatalf("expected session lock to be cleaned up after delete")
	}

	err = st.DeleteSession("eeee5555")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing session delete, got %v", err)
	}
	if hasLock("eeee5555") {
		t.Fatalf("expected missing session delete not to leak lock")
	}

	if err := st.CreateSession(SessionMeta{ID: "dddd4444", Title: "recreated"}); err != nil {
		t.Fatalf("recreate session: %v", err)
	}
	if _, err := st.AppendCommit("dddd4444", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "again"}}}}); err != nil {
		t.Fatalf("append recreated session: %v", err)
	}
	loaded, err := st.LoadSession("dddd4444")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Meta.Title != "recreated" || len(loaded.Messages) != 1 {
		t.Fatalf("unexpected recreated session: %+v", loaded)
	}

	if err := st.DeleteSession("dddd4444"); err != nil {
		t.Fatalf("second DeleteSession: %v", err)
	}
	if hasLock("dddd4444") {
		t.Fatalf("expected session lock cleaned up after second delete")
	}
}

func TestDeleteSessionConcurrentAccess(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hasLock := func(id string) bool {
		st.locksMu.Lock()
		defer st.locksMu.Unlock()
		_, ok := st.sessionLocks[id]
		return ok
	}

	for range 20 {
		if err := st.CreateSession(SessionMeta{ID: "ffff6666", Title: "concurrent"}); err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		var delErr error

		wg.Add(6)
		go func() {
			defer wg.Done()
			<-start
			delErr = st.DeleteSession("ffff6666")
		}()
		go func() {
			defer wg.Done()
			<-start
			_, _ = st.AppendCommit("ffff6666", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "race"}}}})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, _ = st.AppendCommit("ffff6666", Commit{Meta: &SessionMeta{ID: "ffff6666", Title: "race"}})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, _ = st.AppendCommit("ffff6666", Commit{Compaction: &CompactionEntry{ID: "cmp_1", Trigger: "manual", Summary: "s"}})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, _ = st.LoadSession("ffff6666")
		}()
		go func() {
			defer wg.Done()
			<-start
			_, _ = st.LoadSessions()
		}()

		close(start)
		wg.Wait()

		if delErr != nil {
			t.Fatalf("concurrent DeleteSession failed: %v", delErr)
		}
		err := st.DeleteSession("ffff6666")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("final DeleteSession failed: %v", err)
		}
		if hasLock("ffff6666") {
			t.Fatalf("expected session lock cleaned up after concurrent round")
		}
	}
}

func TestNormalizeAndValidateRejectsCredentialBearingBaseURLs(t *testing.T) {
	const placeholder = "placeholder"
	for name, baseURL := range map[string]string{
		"userinfo":     "http://user:" + placeholder + "@127.0.0.1:11434/v1",
		"query":        "http://127.0.0.1:11434/v1?api_key=" + placeholder,
		"empty query":  "http://127.0.0.1:11434/v1?",
		"fragment":     "http://127.0.0.1:11434/v1#frag",
		"other scheme": "ftp://127.0.0.1/v1",
		"missing host": "http:///v1",
		"not a url":    "127.0.0.1:11434/v1",
		"malformed":    "http://user:" + placeholder + "@127.0.0.1:11434/%zz",
	} {
		cfg := DefaultConfig()
		cfg.Providers = map[string]ProviderConfig{"p": {Type: "openai", BaseURL: baseURL}}
		err := normalizeAndValidate(&cfg)
		if err == nil {
			t.Errorf("%s: expected base_url %q to be rejected", name, baseURL)
			continue
		}
		if strings.Contains(err.Error(), placeholder) {
			t.Errorf("%s: validation error leaked the URL credential: %v", name, err)
		}
		if name == "userinfo" && !strings.Contains(err.Error(), "credentials belong in api_key") {
			t.Errorf("userinfo: expected the config error to explain where credentials go, got %v", err)
		}
	}
	for _, baseURL := range []string{"http://localhost:11434/v1", "https://api.example.com/v1", "http://127.0.0.1:11434"} {
		cfg := DefaultConfig()
		cfg.Providers = map[string]ProviderConfig{"p": {Type: "openai", BaseURL: baseURL}}
		if err := normalizeAndValidate(&cfg); err != nil {
			t.Errorf("expected base_url %q to be accepted, got %v", baseURL, err)
		}
	}
}

func TestAppendRecordsKeepsATornTailFromFusingWithNewRecords(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(SessionMeta{ID: "dddd4444"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendCommit("dddd4444", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "first"}}}}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(st.SessionsDir(), "dddd4444.jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"commit","message":{"role":"assistant","con`)
	_ = f.Close()

	if _, err := st.AppendCommit("dddd4444", Commit{Messages: []MessageEntry{{Message: llm.Message{Role: llm.RoleUser, Content: "after the tear"}}}}); err != nil {
		t.Fatalf("append after a torn tail: %v", err)
	}
	if _, err := st.AppendCommit("dddd4444", Commit{Compaction: &CompactionEntry{ID: "cmp1", Trigger: "manual", Summary: "s"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendCommit("dddd4444", Commit{Meta: &SessionMeta{ID: "dddd4444", Title: "renamed"}}); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.LoadSession("dddd4444")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if loaded.Meta.Title != "renamed" || len(loaded.Messages) != 2 || loaded.Messages[1].Content != "after the tear" || len(loaded.Compactions) != 1 {
		t.Fatalf("records appended after a torn tail must stay readable: %+v", loaded)
	}
}
