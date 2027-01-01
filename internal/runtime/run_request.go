package runtime

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"goru/internal/agent"
	"goru/internal/record"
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

func (r *Runtime) buildRequestForMeta(ctx context.Context, cfg store.Config, gen uint64, meta store.SessionMeta, records []record.Record) (agent.RunRequest, string, error) {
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
	history, previous, baseSeq, latestSeq, err := activeWindow(records)
	if err != nil {
		return agent.RunRequest{}, modelKey, err
	}
	req.History = history
	req.BaseSeq = baseSeq
	req.PreviousCompaction = previous
	req.UsageBaseline = usageBaseline(records, baseSeq, latestSeq)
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

func activeWindow(records []record.Record) ([]record.Record, *record.CompactionEntry, int, int, error) {
	latest := -1
	var latestEntry *record.CompactionEntry
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		if rec.Kind == record.KindCompaction && rec.Compaction != nil {
			latest = i
			entry := *rec.Compaction
			latestEntry = &entry
			break
		}
	}
	if latest < 0 {
		return slices.Clone(records), nil, 0, -1, nil
	}
	entry := *latestEntry
	baseSeq := entry.FirstKept
	if baseSeq < 0 || baseSeq > latest || baseSeq >= len(records) {
		return nil, nil, 0, 0, fmt.Errorf("compaction first_kept %d outside record log", baseSeq)
	}
	return slices.Clone(records[baseSeq:]), &entry, baseSeq, latest, nil
}

func usageBaseline(records []record.Record, baseSeq, latestCompactionSeq int) *agent.UsageBaseline {
	from := baseSeq
	if latestCompactionSeq >= 0 {
		from = latestCompactionSeq + 1
	}
	for i := len(records) - 1; i >= from; i-- {
		rec := records[i]
		if rec.Kind != record.KindModel || rec.Model == nil {
			continue
		}
		if rec.Model.Usage.EffectiveTotal() > 0 {
			return &agent.UsageBaseline{Usage: rec.Model.Usage, Seq: i}
		}
	}
	return nil
}

func tokensBefore(records []record.Record, baseSeq, latestCompactionSeq int) int {
	if baseline := usageBaseline(records, baseSeq, latestCompactionSeq); baseline != nil {
		return baseline.Usage.EffectiveTotal()
	}
	return 0
}

func (r *Runtime) newCompactRequest(sessionID string, cfg store.Config, compactionModel resolvedModel, records []record.Record, trigger, instructions string) (agent.CompactRequest, error) {
	history, previous, baseSeq, latestSeq, err := activeWindow(records)
	if err != nil {
		return agent.CompactRequest{}, err
	}
	return agent.CompactRequest{
		Provider:           compactionModel.Provider,
		Model:              compactionModel.ModelID,
		SessionID:          sessionID,
		Records:            history,
		BaseSeq:            baseSeq,
		PreviousCompaction: previous,
		KeepRecentTokens:   cfg.Agent.Compaction.KeepRecentTokens,
		Trigger:            trigger,
		CustomInstructions: r.redactRunText(cfg, compactionModel.Key, strings.TrimSpace(instructions)),
		TokensBefore:       tokensBefore(records, baseSeq, latestSeq),
		Redact:             func(text string) string { return r.redactRunText(cfg, compactionModel.Key, text) },
	}, nil
}
