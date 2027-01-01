package store

import (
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

func normalizeSubagents(cfg *Config) error {
	sub := &cfg.Agent.Subagents
	if sub.Concurrency < 1 {
		return &FieldError{Field: "agent.subagents.concurrency", Message: "agent.subagents.concurrency must be >= 1"}
	}
	if sub.MaxDepth < 1 {
		return &FieldError{Field: "agent.subagents.max_depth", Message: "agent.subagents.max_depth must be >= 1"}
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
			return &FieldError{Field: "agent.subagents.agents", Message: "agent.subagents.agents: agent name must not be empty"}
		}
		if !validSubagentName(name) {
			return &FieldError{Field: "agent.subagents.agents", Message: fmt.Sprintf("agent.subagents.agents: invalid agent name %q (use lowercase letters, digits, underscore, or hyphen)", name)}
		}
		if name == GeneralSubagentName {
			base := "agent.subagents.agents." + name
			return &FieldError{Field: base, Message: base + " is reserved"}
		}
		base := "agent.subagents.agents." + name
		ac := sub.Agents[name]
		ac.Description = strings.TrimSpace(ac.Description)
		if ac.Description == "" {
			return &FieldError{Field: base + ".description", Message: base + ".description is required"}
		}
		if strings.TrimSpace(ac.Prompt) == "" {
			return &FieldError{Field: base + ".prompt", Message: base + ".prompt is required"}
		}
		if err := validateSubagentTools(base, ac.Tools); err != nil {
			return err
		}
		if ac.MaxSteps != nil && *ac.MaxSteps <= 0 {
			return &FieldError{Field: base + ".max_steps", Message: base + ".max_steps must be positive"}
		}
		ac.Model = strings.TrimSpace(ac.Model)
		if ac.Model != "" {
			if _, err := ResolveModelRef(*cfg, ac.Model); err != nil {
				return &FieldError{Field: base + ".model", Message: fmt.Sprintf("%s.model: %v", base, err)}
			}
		}
		sub.Agents[name] = ac
	}
	return nil
}

func validateSubagentTools(base string, tools []string) error {
	field := base + ".tools"
	if len(tools) == 0 {
		return &FieldError{Field: field, Message: field + " must not be empty"}
	}
	seen := make(map[string]struct{}, len(tools))
	for _, tool := range tools {
		if !slices.Contains(subagentBaseTools, tool) {
			if slices.Contains(subagentManagementTools, tool) {
				return &FieldError{Field: field, Message: fmt.Sprintf("%s: management tool %q cannot be assigned to a subagent (allowed base tools: %s)", field, tool, strings.Join(subagentBaseTools, ", "))}
			}
			return &FieldError{Field: field, Message: fmt.Sprintf("%s: tool %q is not allowed (allowed base tools: %s)", field, tool, strings.Join(subagentBaseTools, ", "))}
		}
		if _, ok := seen[tool]; ok {
			return &FieldError{Field: field, Message: fmt.Sprintf("%s: duplicate tool %q", field, tool)}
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
