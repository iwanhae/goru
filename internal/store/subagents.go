package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const (
	GeneralSubagentName        = "general"
	defaultSubagentConcurrency = 5
	defaultSubagentMaxDepth    = 1
	generalSubagentDescription = "General-purpose agent for delegated coding tasks."
	generalSubagentPrompt      = "You are a general-purpose subagent. Complete the assigned task autonomously using the available tools, then report the outcome concisely to the parent agent."
)

var (
	subagentBaseTools       = []string{"read", "write", "edit", "shell", "rg"}
	subagentManagementTools = []string{"task_create", "task_send", "task_stop", "task_list", "task_inspect", "task_wait"}
)

func SubagentBaseToolNames() []string {
	return slices.Clone(subagentBaseTools)
}

func SubagentManagementToolNames() []string {
	return slices.Clone(subagentManagementTools)
}

func validSubagentName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLetter && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

type EffectiveSubagent struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Prompt      string   `json:"prompt"`
	Tools       []string `json:"tools"`
	Model       string   `json:"model,omitempty"`
	MaxSteps    *int     `json:"max_steps,omitempty"`
}

func EffectiveSubagents(cfg Config) []EffectiveSubagent {
	agents := cfg.Agent.Subagents.Agents
	out := make([]EffectiveSubagent, 0, 1+len(agents))
	out = append(out, EffectiveSubagent{
		Name:        GeneralSubagentName,
		Description: generalSubagentDescription,
		Prompt:      generalSubagentPrompt,
		Tools:       slices.Clone(subagentBaseTools),
	})
	names := make([]string, 0, len(agents))
	for name := range agents {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		ac := agents[name]
		var maxSteps *int
		if ac.MaxSteps != nil {
			v := *ac.MaxSteps
			maxSteps = &v
		}
		out = append(out, EffectiveSubagent{
			Name:        name,
			Description: ac.Description,
			Prompt:      ac.Prompt,
			Tools:       slices.Clone(ac.Tools),
			Model:       ac.Model,
			MaxSteps:    maxSteps,
		})
	}
	return out
}

func (s *SubagentsConfig) UnmarshalJSON(data []byte) error {
	var raw struct {
		Concurrency int                       `json:"concurrency"`
		MaxDepth    *int                      `json:"max_depth"`
		Agents      map[string]SubagentConfig `json:"agents"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	s.Concurrency = raw.Concurrency
	if raw.MaxDepth == nil {
		s.MaxDepth = defaultSubagentMaxDepth
	} else {
		s.MaxDepth = *raw.MaxDepth
	}
	s.Agents = raw.Agents
	return nil
}

func normalizeSubagents(cfg *Config) error {
	sub := &cfg.Agent.Subagents
	if sub.Concurrency < 0 {
		return fmt.Errorf("agent.subagents.concurrency must be >= 0")
	}
	if sub.Concurrency == 0 {
		sub.Concurrency = defaultSubagentConcurrency
	}
	if sub.MaxDepth < 1 {
		return fmt.Errorf("agent.subagents.max_depth must be >= 1")
	}
	if sub.Agents == nil {
		sub.Agents = map[string]SubagentConfig{}
	}
	names := make([]string, 0, len(sub.Agents))
	for name := range sub.Agents {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("agent.subagents.agents: agent name must not be empty")
		}
		if !validSubagentName(name) {
			return fmt.Errorf("agent.subagents.agents: invalid agent name %q (use lowercase letters, digits, underscore, or hyphen)", name)
		}
		if name == GeneralSubagentName {
			return fmt.Errorf("agent.subagents.agents.%s is reserved", name)
		}
		ac := sub.Agents[name]
		base := "agent.subagents.agents." + name
		ac.Description = strings.TrimSpace(ac.Description)
		if ac.Description == "" {
			return fmt.Errorf("%s.description is required", base)
		}
		if strings.TrimSpace(ac.Prompt) == "" {
			return fmt.Errorf("%s.prompt is required", base)
		}
		if err := validateSubagentTools(base, ac.Tools); err != nil {
			return err
		}
		if ac.MaxSteps != nil && *ac.MaxSteps <= 0 {
			return fmt.Errorf("%s.max_steps must be positive", base)
		}
		ac.Model = strings.TrimSpace(ac.Model)
		if ac.Model != "" {
			if _, err := ResolveModelRef(*cfg, ac.Model); err != nil {
				return fmt.Errorf("%s.model: %w", base, err)
			}
		}
		sub.Agents[name] = ac
	}
	return nil
}

func validateSubagentTools(base string, tools []string) error {
	if len(tools) == 0 {
		return fmt.Errorf("%s.tools must not be empty", base)
	}
	seen := make(map[string]struct{}, len(tools))
	for _, tool := range tools {
		if !slices.Contains(subagentBaseTools, tool) {
			if slices.Contains(subagentManagementTools, tool) {
				return fmt.Errorf("%s.tools: management tool %q cannot be assigned to a subagent (allowed base tools: %s)", base, tool, strings.Join(subagentBaseTools, ", "))
			}
			return fmt.Errorf("%s.tools: tool %q is not allowed (allowed base tools: %s)", base, tool, strings.Join(subagentBaseTools, ", "))
		}
		if _, ok := seen[tool]; ok {
			return fmt.Errorf("%s.tools: duplicate tool %q", base, tool)
		}
		seen[tool] = struct{}{}
	}
	return nil
}

func cloneSubagents(in SubagentsConfig) SubagentsConfig {
	out := in
	if in.Agents == nil {
		return out
	}
	out.Agents = make(map[string]SubagentConfig, len(in.Agents))
	for name, ac := range in.Agents {
		copied := ac
		if ac.Tools != nil {
			copied.Tools = slices.Clone(ac.Tools)
		}
		if ac.MaxSteps != nil {
			v := *ac.MaxSteps
			copied.MaxSteps = &v
		}
		out.Agents[name] = copied
	}
	return out
}
