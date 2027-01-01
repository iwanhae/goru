package store

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func subagentTestConfig() Config {
	cfg := DefaultConfig()
	cfg.Models = map[string]ModelConfig{
		"fast": {Provider: "ollama", Model: "gemma4"},
	}
	return cfg
}

func validSubagent() SubagentConfig {
	maxSteps := 4
	return SubagentConfig{
		Description: "Reviews code",
		Prompt:      "Review the change carefully.",
		Tools:       []string{"read", "rg"},
		Model:       "fast",
		MaxSteps:    &maxSteps,
	}
}

func TestEnsureConfigNormalizesSubagentDefaults(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, created, err := st.EnsureConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatalf("expected a newly written config")
	}
	if cfg.Agent.Subagents.Concurrency != 5 {
		t.Fatalf("omitted concurrency must default to 5, got %d", cfg.Agent.Subagents.Concurrency)
	}
	if cfg.Agent.Subagents.MaxDepth != 1 {
		t.Fatalf("omitted max_depth must default to 1, got %d", cfg.Agent.Subagents.MaxDepth)
	}
	if cfg.Agent.Subagents.Agents == nil || len(cfg.Agent.Subagents.Agents) != 0 {
		t.Fatalf("omitted agents must normalize to an empty map, got %+v", cfg.Agent.Subagents.Agents)
	}
	raw, err := os.ReadFile(st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"agents": null`) {
		t.Fatalf("default config must not write a null agents map: %s", raw)
	}
	if strings.Contains(string(raw), `"version"`) {
		t.Fatalf("default config must not write a version field: %s", raw)
	}
	reloaded, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Agent.Subagents.Concurrency != 5 || reloaded.Agent.Subagents.MaxDepth != 1 || len(reloaded.Agent.Subagents.Agents) != 0 {
		t.Fatalf("reloaded default subagents mismatch: %+v", reloaded.Agent.Subagents)
	}
	effective := EffectiveSubagents(reloaded)
	if len(effective) != 1 || effective[0].Name != GeneralSubagentName {
		t.Fatalf("default effective subagents must only contain general, got %+v", effective)
	}
}

func TestLoadConfigRejectsExplicitZeroMaxDepth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"agent":{"max_steps":1,"subagents":{"max_depth":0}},"providers":{"p":{"type":"openai","base_url":"http://p/v1","api_key":"k"}},"models":{},"tools":{"shell":{"default_timeout_sec":1,"max_timeout_sec":2,"spill_retention_days":1}}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := loadConfigFile(path)
	if err == nil || !strings.Contains(err.Error(), "agent.subagents.max_depth must be >= 1") {
		t.Fatalf("explicit zero max_depth in config must be rejected, got %v", err)
	}
}

func TestSubagentsConcurrencyValidation(t *testing.T) {
	cfg := subagentTestConfig()
	cfg.Agent.Subagents.Concurrency = -1
	err := normalizeAndValidate(&cfg)
	var fieldErr *FieldError
	if err == nil || !errors.As(err, &fieldErr) || fieldErr.Field != "agent.subagents.concurrency" || err.Error() != "agent.subagents.concurrency must be >= 1" {
		t.Fatalf("negative concurrency must be rejected with the documented error, got %v", err)
	}

	cfg = subagentTestConfig()
	cfg.Agent.Subagents.Concurrency = 0
	err = normalizeAndValidate(&cfg)
	if err == nil || err.Error() != "agent.subagents.concurrency must be >= 1" {
		t.Fatalf("explicit zero concurrency must be rejected with the documented error, got %v", err)
	}
	cfg = subagentTestConfig()
	cfg.Agent.Subagents.Concurrency = 3
	if err := normalizeAndValidate(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Agent.Subagents.Concurrency != 3 {
		t.Fatalf("explicit positive concurrency must be kept, got %d", cfg.Agent.Subagents.Concurrency)
	}

	cfg = subagentTestConfig()
	cfg.Agent.Subagents.MaxDepth = -1
	err = normalizeAndValidate(&cfg)
	if err == nil || err.Error() != "agent.subagents.max_depth must be >= 1" {
		t.Fatalf("negative max_depth must be rejected with the documented error, got %v", err)
	}
	cfg = subagentTestConfig()
	cfg.Agent.Subagents.MaxDepth = 0
	err = normalizeAndValidate(&cfg)
	if err == nil || err.Error() != "agent.subagents.max_depth must be >= 1" {
		t.Fatalf("explicit zero max_depth must be rejected with the documented error, got %v", err)
	}
	cfg = subagentTestConfig()
	cfg.Agent.Subagents.MaxDepth = 2
	if err := normalizeAndValidate(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Agent.Subagents.MaxDepth != 2 {
		t.Fatalf("explicit positive max_depth must be kept, got %d", cfg.Agent.Subagents.MaxDepth)
	}
}

func TestSubagentsConfigValidation(t *testing.T) {
	zero := 0
	negative := -2
	withAgent := func(name string, mutate func(*SubagentConfig)) map[string]SubagentConfig {
		ac := validSubagent()
		if mutate != nil {
			mutate(&ac)
		}
		return map[string]SubagentConfig{name: ac}
	}
	cases := []struct {
		name   string
		agents map[string]SubagentConfig
		field  string
		wantIn []string
	}{
		{
			name:   "empty name",
			agents: withAgent("", nil),
			field:  "agent.subagents.agents",
			wantIn: []string{"agent.subagents.agents", "empty"},
		},
		{
			name:   "invalid name",
			agents: withAgent(" general ", nil),
			field:  "agent.subagents.agents",
			wantIn: []string{"agent.subagents.agents", "invalid agent name", `" general "`},
		},
		{
			name:   "general reserved",
			agents: withAgent(GeneralSubagentName, nil),
			field:  "agent.subagents.agents.general",
			wantIn: []string{"agent.subagents.agents.general is reserved"},
		},
		{
			name:   "missing description",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.Description = "   " }),
			field:  "agent.subagents.agents.reviewer.description",
			wantIn: []string{"agent.subagents.agents.reviewer.description is required"},
		},
		{
			name:   "missing prompt",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.Prompt = " \n\t " }),
			field:  "agent.subagents.agents.reviewer.prompt",
			wantIn: []string{"agent.subagents.agents.reviewer.prompt is required"},
		},
		{
			name:   "empty tools",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.Tools = nil }),
			field:  "agent.subagents.agents.reviewer.tools",
			wantIn: []string{"agent.subagents.agents.reviewer.tools must not be empty"},
		},
		{
			name:   "management tool",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.Tools = []string{"read", "task_create"} }),
			field:  "agent.subagents.agents.reviewer.tools",
			wantIn: []string{"agent.subagents.agents.reviewer.tools", "management tool", "allowed base tools", "task_create"},
		},
		{
			name:   "unknown tool",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.Tools = []string{"grep"} }),
			field:  "agent.subagents.agents.reviewer.tools",
			wantIn: []string{"agent.subagents.agents.reviewer.tools", "allowed base tools", "grep"},
		},
		{
			name:   "duplicate tool",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.Tools = []string{"read", "read"} }),
			field:  "agent.subagents.agents.reviewer.tools",
			wantIn: []string{"agent.subagents.agents.reviewer.tools", "duplicate tool", `"read"`},
		},
		{
			name:   "zero max steps",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.MaxSteps = &zero }),
			field:  "agent.subagents.agents.reviewer.max_steps",
			wantIn: []string{"agent.subagents.agents.reviewer.max_steps must be positive"},
		},
		{
			name:   "negative max steps",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.MaxSteps = &negative }),
			field:  "agent.subagents.agents.reviewer.max_steps",
			wantIn: []string{"agent.subagents.agents.reviewer.max_steps must be positive"},
		},
		{
			name:   "unknown model",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.Model = "missing/model" }),
			field:  "agent.subagents.agents.reviewer.model",
			wantIn: []string{"agent.subagents.agents.reviewer.model", "unknown provider"},
		},
		{
			name:   "unknown model alias",
			agents: withAgent("reviewer", func(ac *SubagentConfig) { ac.Model = "nonexistent" }),
			field:  "agent.subagents.agents.reviewer.model",
			wantIn: []string{"agent.subagents.agents.reviewer.model", "unknown model"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := subagentTestConfig()
			cfg.Agent.Subagents.Agents = tc.agents
			err := normalizeAndValidate(&cfg)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			var fieldErr *FieldError
			if !errors.As(err, &fieldErr) || fieldErr.Field != tc.field {
				t.Fatalf("expected FieldError %q for %s, got %#v", tc.field, tc.name, err)
			}
			for _, want := range tc.wantIn {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("expected error for %s to contain %q, got %v", tc.name, want, err)
				}
			}
		})
	}
}

func TestSubagentsValidateInSortedNameOrder(t *testing.T) {
	cfg := subagentTestConfig()
	zeta := validSubagent()
	zeta.Description = ""
	alpha := validSubagent()
	alpha.Prompt = ""
	cfg.Agent.Subagents.Agents = map[string]SubagentConfig{"zeta": zeta, "alpha": alpha}
	err := normalizeAndValidate(&cfg)
	if err == nil || !strings.Contains(err.Error(), "agent.subagents.agents.alpha.prompt is required") {
		t.Fatalf("agents must validate in sorted name order, got %v", err)
	}
}

func TestSubagentsValidConfigAndEffectiveList(t *testing.T) {
	cfg := subagentTestConfig()
	maxSteps := 7
	cfg.Agent.Subagents = SubagentsConfig{
		Concurrency: 3,
		MaxDepth:    1,
		Agents: map[string]SubagentConfig{
			"zeta": {
				Description: "  Zeta agent  ",
				Prompt:      "  Keep prompt content\nacross lines.  ",
				Tools:       []string{"read", "rg"},
				MaxSteps:    &maxSteps,
			},
			"alpha": {
				Description: "Alpha agent",
				Prompt:      "Handle alpha work.",
				Tools:       []string{"shell", "write", "edit", "read", "rg"},
				Model:       "  fast  ",
			},
		},
	}
	if err := normalizeAndValidate(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Agent.Subagents.Concurrency != 3 {
		t.Fatalf("concurrency must stay 3, got %d", cfg.Agent.Subagents.Concurrency)
	}
	zeta := cfg.Agent.Subagents.Agents["zeta"]
	if zeta.Description != "Zeta agent" {
		t.Fatalf("description must be trimmed, got %q", zeta.Description)
	}
	if zeta.Prompt != "  Keep prompt content\nacross lines.  " {
		t.Fatalf("prompt content must be preserved, got %q", zeta.Prompt)
	}
	if alpha := cfg.Agent.Subagents.Agents["alpha"]; alpha.Model != "fast" {
		t.Fatalf("model must be trimmed, got %q", alpha.Model)
	}

	effective := EffectiveSubagents(cfg)
	if len(effective) != 3 {
		t.Fatalf("expected general plus two configured agents, got %+v", effective)
	}
	if effective[0].Name != GeneralSubagentName || effective[0].Description == "" || effective[0].Prompt == "" || effective[0].Model != "" || effective[0].MaxSteps != nil {
		t.Fatalf("general entry mismatch: %+v", effective[0])
	}
	if !slices.Equal(effective[0].Tools, []string{"read", "write", "edit", "shell", "rg"}) {
		t.Fatalf("general tools mismatch: %+v", effective[0].Tools)
	}
	effective[0].Tools[0] = "mutated"
	if SubagentBaseToolNames()[0] != "read" {
		t.Fatalf("effective general tools must not alias the base tool list")
	}
	if effective[1].Name != "alpha" || effective[2].Name != "zeta" {
		t.Fatalf("configured agents must sort by name after general, got %+v", effective)
	}
	if effective[1].Description != "Alpha agent" || effective[1].Prompt != "Handle alpha work." || effective[1].Model != "fast" || effective[1].MaxSteps != nil {
		t.Fatalf("alpha entry mismatch: %+v", effective[1])
	}
	if !slices.Equal(effective[1].Tools, []string{"shell", "write", "edit", "read", "rg"}) {
		t.Fatalf("alpha tools order must be preserved: %+v", effective[1].Tools)
	}
	if effective[2].MaxSteps == nil || *effective[2].MaxSteps != 7 || effective[2].Model != "" {
		t.Fatalf("zeta entry mismatch: %+v", effective[2])
	}
	*effective[2].MaxSteps = 99
	if got := cfg.Agent.Subagents.Agents["zeta"].MaxSteps; got == nil || *got != 7 {
		t.Fatalf("effective max_steps must not alias the config pointer, got %v", got)
	}
}

func TestCloneConfigIsolatesSubagents(t *testing.T) {
	maxSteps := 5
	cfg := subagentTestConfig()
	cfg.Agent.Subagents = SubagentsConfig{
		Concurrency: 3,
		MaxDepth:    1,
		Agents: map[string]SubagentConfig{
			"reviewer": {
				Description: "Reviewer",
				Prompt:      "Review work.",
				Tools:       []string{"read", "rg"},
				Model:       "fast",
				MaxSteps:    &maxSteps,
			},
		},
	}

	clone := cloneConfig(cfg)
	clone.Agent.Subagents.Concurrency = 9
	cloned := clone.Agent.Subagents.Agents["reviewer"]
	cloned.Description = "Changed"
	cloned.Tools[0] = "shell"
	*cloned.MaxSteps = 11
	clone.Agent.Subagents.Agents["reviewer"] = cloned
	clone.Agent.Subagents.Agents["extra"] = validSubagent()

	original := cfg.Agent.Subagents.Agents["reviewer"]
	if cfg.Agent.Subagents.Concurrency != 3 || original.Description != "Reviewer" || original.Tools[0] != "read" || *original.MaxSteps != 5 || len(cfg.Agent.Subagents.Agents) != 1 {
		t.Fatalf("mutating the clone must not affect the original: %+v", cfg.Agent.Subagents)
	}

	fresh := cloneConfig(cfg)
	original.Tools[0] = "edit"
	*original.MaxSteps = 77
	cfg.Agent.Subagents.Agents["reviewer"] = original
	cfg.Agent.Subagents.Agents["later"] = validSubagent()
	if got := fresh.Agent.Subagents.Agents["reviewer"]; got.Tools[0] != "read" || *got.MaxSteps != 5 || got.Description != "Reviewer" {
		t.Fatalf("mutating the original must not affect its clone: %+v", got)
	}
	if _, ok := fresh.Agent.Subagents.Agents["later"]; ok {
		t.Fatalf("adding an original agent must not affect its clone")
	}
}
