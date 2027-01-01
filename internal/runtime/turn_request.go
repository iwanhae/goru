package runtime

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"goru/internal/agent"
	"goru/internal/runner"
	"goru/internal/store"
	"goru/internal/tool"
)

type runRequestOptions struct {
	sessionID string
	workdir   string
	depth     int
	maxDepth  int
	shell     runner.Runner
	registry  *tool.Registry
	maxSteps  int
	subagent  *agent.SubagentRole
	service   tool.SubagentService
}

func (r *Runtime) buildRunRequest(ctx context.Context, sess *session) (agent.RunRequest, string, error) {
	meta, entries, compactions, cfg, gen := r.sessionRunSnapshot(sess)
	return r.buildRequestForMeta(ctx, cfg, gen, meta, entries, compactions)
}

func (r *Runtime) buildRequestForMeta(ctx context.Context, cfg store.Config, gen uint64, meta store.SessionMeta, entries []store.MessageEntry, compactions []store.CompactionEntry) (agent.RunRequest, string, error) {
	var req agent.RunRequest
	var modelKey string
	var err error
	if meta.ParentID != "" || meta.Agent != "" {
		req, modelKey, err = r.childRunRequest(ctx, cfg, gen, meta)
	} else {
		req, modelKey, err = r.rootRunRequest(ctx, cfg, gen, meta)
	}
	if err != nil {
		return agent.RunRequest{}, modelKey, err
	}
	raw, latest, baseIndex := activeWindow(entries, compactions)
	req.History = raw
	req.BaseMessageIndex = baseIndex
	req.PreviousCompaction = latest
	req.UsageBaseline = usageBaseline(entries, baseIndex, latest)
	if err := agent.ValidateRunRequest(req); err != nil {
		return agent.RunRequest{}, modelKey, err
	}
	return req, modelKey, nil
}

func (r *Runtime) rootRunRequest(ctx context.Context, cfg store.Config, gen uint64, meta store.SessionMeta) (agent.RunRequest, string, error) {
	shellRunner, err := r.shells.Resolve(meta.Shell)
	if err != nil {
		return agent.RunRequest{}, "", fmt.Errorf("resolve shell: %w", err)
	}
	modelKey := strings.TrimSpace(meta.Model)
	rm, err := r.catalog.resolve(ctx, cfg, gen, modelKey)
	if err != nil {
		return agent.RunRequest{}, modelKey, fmt.Errorf("resolve model: %w", err)
	}
	req, err := r.newRunRequest(ctx, cfg, gen, rm, runRequestOptions{
		sessionID: meta.ID,
		workdir:   meta.Workdir,
		depth:     meta.Depth,
		maxDepth:  cfg.Agent.Subagents.MaxDepth,
		shell:     shellRunner,
		registry:  r.registry,
		maxSteps:  cfg.Agent.MaxSteps,
		service:   r,
	})
	return req, rm.Key, err
}

func (r *Runtime) childRunRequest(ctx context.Context, cfg store.Config, gen uint64, meta store.SessionMeta) (agent.RunRequest, string, error) {
	var eff store.EffectiveSubagent
	found := false
	for _, candidate := range store.EffectiveSubagents(cfg) {
		if candidate.Name == meta.Agent {
			eff = candidate
			found = true
			break
		}
	}
	if !found {
		return agent.RunRequest{}, "", fmt.Errorf("subagent type %q is not configured", meta.Agent)
	}
	shellRunner, err := r.shells.Resolve(meta.Shell)
	if err != nil {
		return agent.RunRequest{}, "", fmt.Errorf("resolve shell: %w", err)
	}
	toolNames, err := r.subagentToolNames(eff)
	if err != nil {
		return agent.RunRequest{}, "", err
	}
	maxDepth := cfg.Agent.Subagents.MaxDepth
	canManage := meta.Depth < maxDepth
	if canManage {
		toolNames = appendManagementTools(toolNames, r.registry)
	}
	registry, err := childToolRegistry(r.registry, toolNames)
	if err != nil {
		return agent.RunRequest{}, "", fmt.Errorf("subagent %q: %w", meta.Agent, err)
	}
	modelKey := strings.TrimSpace(meta.Model)
	if modelKey == "" {
		return agent.RunRequest{}, "", fmt.Errorf("subagent %q has no frozen model", meta.ID)
	}
	rm, err := r.catalog.resolve(ctx, cfg, gen, modelKey)
	if err != nil {
		return agent.RunRequest{}, modelKey, fmt.Errorf("resolve model: %w", err)
	}
	maxSteps := cfg.Agent.MaxSteps
	if eff.MaxSteps != nil {
		maxSteps = *eff.MaxSteps
	}
	var service tool.SubagentService
	if canManage {
		service = r
	}
	req, err := r.newRunRequest(ctx, cfg, gen, rm, runRequestOptions{
		sessionID: meta.ID,
		workdir:   meta.Workdir,
		depth:     meta.Depth,
		maxDepth:  maxDepth,
		shell:     shellRunner,
		registry:  registry,
		maxSteps:  maxSteps,
		subagent: &agent.SubagentRole{
			Name:         meta.Agent,
			Instructions: eff.Prompt,
		},
		service: service,
	})
	return req, rm.Key, err
}

func appendManagementTools(toolNames []string, registry *tool.Registry) []string {
	if registry == nil {
		return toolNames
	}
	available := make(map[string]bool, len(registry.Names()))
	for _, name := range registry.Names() {
		available[name] = true
	}
	for _, name := range store.SubagentManagementToolNames() {
		if available[name] && !slices.Contains(toolNames, name) {
			toolNames = append(toolNames, name)
		}
	}
	return toolNames
}

func (r *Runtime) subagentToolNames(eff store.EffectiveSubagent) ([]string, error) {
	if eff.Name != store.GeneralSubagentName {
		return eff.Tools, nil
	}
	available := make(map[string]bool, len(r.registry.Names()))
	for _, name := range r.registry.Names() {
		available[name] = true
	}
	names := make([]string, 0, len(eff.Tools))
	for _, name := range eff.Tools {
		if available[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("subagent %q has no available tools", eff.Name)
	}
	return names, nil
}

func childToolRegistry(registry *tool.Registry, names []string) (*tool.Registry, error) {
	if registry == nil {
		return nil, errors.New("tool registry is required")
	}
	return registry.Subset(names)
}

func (r *Runtime) newRunRequest(ctx context.Context, cfg store.Config, gen uint64, rm resolvedModel, opts runRequestOptions) (agent.RunRequest, error) {
	workdir := strings.TrimSpace(opts.workdir)
	if workdir == "" {
		return agent.RunRequest{}, fmt.Errorf("%w: session workdir is required", ErrInvalidInput)
	}
	compactionModel, err := r.resolveCompactionModel(ctx, cfg, gen, rm)
	if err != nil {
		return agent.RunRequest{}, err
	}
	ctxWindow, isDefault := r.catalog.contextWindow(cfg, rm.Key)
	return agent.RunRequest{
		Provider:             rm.Provider,
		Model:                rm.ModelID,
		SessionID:            opts.sessionID,
		Workdir:              workdir,
		Depth:                opts.depth,
		MaxDepth:             opts.maxDepth,
		Registry:             opts.registry,
		Shell:                opts.shell,
		MaxSteps:             opts.maxSteps,
		SystemPrompt:         cfg.Agent.SystemPrompt,
		AppendSystemPrompt:   cfg.Agent.AppendSystemPrompt,
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
		Subagent:             opts.subagent,
		SubagentService:      opts.service,
		Redact:               func(text string) string { return r.redactRunText(cfg, rm.Key, text) },
		Compaction: &agent.CompactionRunConfig{
			Enabled:          cfg.Agent.Compaction.IsEnabled(),
			ReserveTokens:    cfg.Agent.Compaction.ReserveTokens,
			KeepRecentTokens: cfg.Agent.Compaction.KeepRecentTokens,
			Provider:         compactionModel.Provider,
			Model:            compactionModel.ModelID,
		},
	}, nil
}

func (r *Runtime) resolveCompactionModel(ctx context.Context, cfg store.Config, gen uint64, fallback resolvedModel) (resolvedModel, error) {
	key := strings.TrimSpace(cfg.Agent.Compaction.Model)
	if key == "" {
		return fallback, nil
	}
	rm, err := r.catalog.resolve(ctx, cfg, gen, key)
	if err != nil {
		return resolvedModel{}, fmt.Errorf("compaction model: %w", err)
	}
	return rm, nil
}

func activeWindow(entries []store.MessageEntry, compactions []store.CompactionEntry) ([]agent.HistoryEntry, *agent.CompactionResult, int) {
	messages := make([]agent.HistoryEntry, len(entries))
	for i, entry := range entries {
		if entry.SubagentResult != nil {
			messages[i] = agent.HistoryEntry{SubagentResult: entry.SubagentResult}
			continue
		}
		messages[i] = agent.HistoryEntry{Message: entry.Message}
	}
	if len(compactions) == 0 {
		return messages, nil, 0
	}
	latest := &compactions[len(compactions)-1]
	baseIndex := agent.FirstActiveIndex(latest, len(messages))
	return messages[baseIndex:], latest, baseIndex
}

func tokensBefore(entries []store.MessageEntry, baseIndex int, latest *agent.CompactionResult) int {
	if baseline := usageBaseline(entries, baseIndex, latest); baseline != nil {
		return baseline.Usage.EffectiveTotal()
	}
	return 0
}

func (r *Runtime) newCompactRequest(sessionID string, cfg store.Config, compactionModel resolvedModel, entries []store.MessageEntry, compactions []store.CompactionEntry, trigger, instructions string) agent.CompactRequest {
	raw, latest, baseIndex := activeWindow(entries, compactions)
	return agent.CompactRequest{
		Provider:           compactionModel.Provider,
		Model:              compactionModel.ModelID,
		SessionID:          sessionID,
		Messages:           raw,
		BaseMessageIndex:   baseIndex,
		PreviousCompaction: latest,
		KeepRecentTokens:   cfg.Agent.Compaction.KeepRecentTokens,
		Trigger:            trigger,
		CustomInstructions: strings.TrimSpace(instructions),
		TokensBefore:       tokensBefore(entries, baseIndex, latest),
		Redact:             func(text string) string { return r.redactRunText(cfg, compactionModel.Key, text) },
	}
}

func usageBaseline(entries []store.MessageEntry, baseIndex int, latest *agent.CompactionResult) *agent.UsageBaseline {
	from := baseIndex
	if latest != nil && latest.AtMessageIndex > from {
		from = latest.AtMessageIndex
	}
	for i := len(entries) - 1; i >= from; i-- {
		if entries[i].Usage != nil && entries[i].Usage.EffectiveTotal() > 0 {
			return &agent.UsageBaseline{Usage: *entries[i].Usage, Index: i - baseIndex}
		}
	}
	return nil
}
