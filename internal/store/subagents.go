package store

import (
	"fmt"
	"slices"
	"strings"
)

const (
	GeneralSubagentName        = "general"
	defaultSubagentConcurrency = 5
	generalSubagentDescription = "General-purpose agent for delegated coding tasks."
	generalSubagentPrompt      = "You are a general-purpose subagent. Complete the assigned task autonomously using the available tools, then report the outcome concisely to the parent agent."
)

var (
	SubagentBaseTools       = []string{"read", "write", "edit", "shell", "rg"}
	SubagentManagementTools = []string{"task", "send", "stop", "list", "inspect"}
)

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
		Tools:       slices.Clone(SubagentBaseTools),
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

func normalizeSubagents(cfg *Config, validateModelRef func(field, ref string) error) error {
	sub := &cfg.Agent.Subagents
	if sub.Concurrency < 0 {
		return fmt.Errorf("agent.subagents.concurrency must be >= 0")
	}
	if sub.Concurrency == 0 {
		sub.Concurrency = defaultSubagentConcurrency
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
			if err := validateModelRef(base+".model", ac.Model); err != nil {
				return err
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
		if !slices.Contains(SubagentBaseTools, tool) {
			if slices.Contains(SubagentManagementTools, tool) {
				return fmt.Errorf("%s.tools: management tool %q cannot be assigned to a subagent (allowed base tools: %s)", base, tool, strings.Join(SubagentBaseTools, ", "))
			}
			return fmt.Errorf("%s.tools: tool %q is not allowed (allowed base tools: %s)", base, tool, strings.Join(SubagentBaseTools, ", "))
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
