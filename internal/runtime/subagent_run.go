package runtime

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/runner"
	"goru/internal/store"
	"goru/internal/tool"
)

type childTurnOutcome struct {
	content  string
	errText  string
	failed   bool
	canceled bool
}

func (r *Runtime) runChildJob(ctx context.Context, cancel context.CancelFunc, job *subagentJob) {
	outcome, requeued := r.executeChildTurn(ctx, cancel, job)
	cancel()
	if requeued {
		return
	}
	r.finishChildJob(job, outcome)
}

func (r *Runtime) executeChildTurn(ctx context.Context, cancel context.CancelFunc, job *subagentJob) (childTurnOutcome, bool) {
	childSess, err := r.lookup(job.target)
	if err != nil {
		return childTurnOutcome{canceled: true}, false
	}
	if err := r.load(childSess); err != nil {
		if ctx.Err() != nil {
			return childTurnOutcome{canceled: true}, false
		}
		return childTurnOutcome{failed: true, errText: fmt.Sprintf("load child session: %v", err)}, false
	}
	if err := beginRun(childSess, cancel); err != nil {
		if errors.Is(err, ErrSessionRunning) {
			r.waitChildJob(job)
			return childTurnOutcome{}, true
		}
		return childTurnOutcome{failed: true, errText: err.Error()}, false
	}
	if ctx.Err() != nil {
		releaseRun(childSess)
		r.sessionIdle(job.target)
		return childTurnOutcome{canceled: true}, false
	}
	if job.runID != "" {
		if err := r.store.AppendSubagentEvents(job.target, store.SubagentEvent{
			Type:      store.SubagentEventStarted,
			RunID:     job.runID,
			Timestamp: time.Now().UTC(),
		}); err != nil {
			releaseRun(childSess)
			r.sessionIdle(job.target)
			if ctx.Err() != nil {
				return childTurnOutcome{canceled: true}, false
			}
			return childTurnOutcome{failed: true, errText: fmt.Sprintf("persist subagent started event: %v", err)}, false
		}
	}
	outcome := r.childTurnBody(ctx, childSess, job)
	releaseRun(childSess)
	r.sessionIdle(job.target)
	return outcome, false
}

func (r *Runtime) childTurnBody(ctx context.Context, childSess *session, job *subagentJob) childTurnOutcome {
	cfg, gen := r.config.CurrentWithGeneration()
	req, modelKey, err := r.childRunRequest(ctx, cfg, gen, childSess)
	if err != nil {
		if ctx.Err() != nil {
			return childTurnOutcome{canceled: true}
		}
		return childTurnOutcome{failed: true, errText: redactRunText(cfg, modelKey, err.Error())}
	}
	req.OnStepMessages = func(records []agent.MessageRecord) error {
		return r.appendStepMessages(childSess, records)
	}
	req.OnCompaction = func(res agent.CompactionResult) error {
		return r.appendCompaction(childSess, res)
	}
	if ctx.Err() != nil {
		return childTurnOutcome{canceled: true}
	}
	entries := []store.MessageEntry{{
		Message:   llm.Message{Role: llm.RoleUser, Content: job.message},
		Timestamp: time.Now().UTC(),
	}}
	childSess.mu.Lock()
	err = r.openTurnLocked(childSess, entries, job.message, &req)
	childSess.mu.Unlock()
	if err != nil {
		if ctx.Err() != nil {
			return childTurnOutcome{canceled: true}
		}
		return childTurnOutcome{failed: true, errText: err.Error()}
	}
	result, err := r.agent.Run(ctx, req, func(ev agent.Event) {
		if ev.Error != "" {
			ev.Error = redactRunText(cfg, modelKey, ev.Error)
		}
		if ev.IsError && ev.Output != "" {
			ev.Output = redactRunText(cfg, modelKey, ev.Output)
		}
		r.applyChildEvent(job, ev)
	})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return childTurnOutcome{canceled: true}
		}
		return childTurnOutcome{failed: true, errText: fmt.Sprintf("run agent: %v", redactRunError(cfg, modelKey, err))}
	}
	content := result.Message.Content
	if strings.TrimSpace(content) == "" {
		content = emptySubagentResponse
	}
	return childTurnOutcome{content: content}
}

func (r *Runtime) childRunRequest(ctx context.Context, cfg store.Config, gen uint64, childSess *session) (agent.RunRequest, string, error) {
	childSess.mu.Lock()
	meta := childSess.meta
	childSess.mu.Unlock()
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
		rm, resolveErr := r.catalog.resolve(ctx, cfg, gen, "")
		if resolveErr != nil {
			return agent.RunRequest{}, "", fmt.Errorf("resolve legacy subagent model: %w", resolveErr)
		}
		modelKey = rm.Key
		if err := r.freezeChildModel(childSess, modelKey); err != nil {
			return agent.RunRequest{}, modelKey, fmt.Errorf("persist legacy subagent model: %w", err)
		}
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
		workdir:   r.effectiveWorkdir(meta.Workdir),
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
	return req, modelKey, err
}

func (r *Runtime) freezeChildModel(childSess *session, modelKey string) error {
	childSess.mu.Lock()
	defer childSess.mu.Unlock()
	meta := childSess.meta
	meta.Model = modelKey
	meta.UpdatedAt = time.Now().UTC()
	if err := r.store.UpdateSessionMeta(meta.ID, meta); err != nil {
		return err
	}
	childSess.meta = meta
	return nil
}

func appendManagementTools(toolNames []string, registry *tool.Registry) []string {
	if registry == nil {
		return toolNames
	}
	available := make(map[string]bool, len(registry.Names()))
	for _, name := range registry.Names() {
		available[name] = true
	}
	for _, name := range tool.SubagentManagementToolNames() {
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

func (r *Runtime) runParentResumeJob(ctx context.Context, cancel context.CancelFunc, job *subagentJob) {
	defer r.finishParentResumeJob(job)
	defer cancel()
	parentID := job.target
	s := r.scheduler
	s.mu.Lock()
	if s.closed || job.canceled {
		s.mu.Unlock()
		return
	}
	if !r.sessionRegistered(parentID) {
		s.inbox[parentID] = nil
		if s.resumeJobs[parentID] == job {
			delete(s.resumeJobs, parentID)
		}
		job.claimed = nil
		s.mu.Unlock()
		return
	}
	claimed := append([]pendingNotification(nil), s.inbox[parentID]...)
	s.inbox[parentID] = nil
	job.claimed = claimed
	s.mu.Unlock()
	if len(claimed) == 0 {
		return
	}
	if ctx.Err() != nil {
		return
	}
	parentSess, err := r.lookup(parentID)
	if err != nil {
		r.restoreParentClaim(job, false)
		return
	}
	if err := r.load(parentSess); err != nil {
		r.restoreParentClaim(job, false)
		return
	}
	if err := beginRun(parentSess, cancel); err != nil {
		if errors.Is(err, ErrSessionRunning) {
			r.restoreParentClaim(job, true)
		} else {
			r.restoreParentClaim(job, false)
		}
		return
	}
	defer func() {
		releaseRun(parentSess)
		r.sessionIdle(parentID)
	}()
	s.mu.Lock()
	if s.closed || job.canceled || job.claimed == nil {
		job.claimed = nil
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	parentSess.mu.Lock()
	meta := parentSess.meta
	parentSess.mu.Unlock()
	cfg, gen := r.config.CurrentWithGeneration()
	var req agent.RunRequest
	if meta.ParentID != "" || meta.Agent != "" {
		req, _, err = r.childRunRequest(ctx, cfg, gen, parentSess)
	} else {
		var shellRunner runner.Runner
		shellRunner, err = r.shells.Resolve(meta.Shell)
		if err == nil {
			var rm resolvedModel
			rm, err = r.catalog.resolve(ctx, cfg, gen, meta.Model)
			if err == nil {
				req, err = r.newRunRequest(ctx, cfg, gen, rm, runRequestOptions{
					sessionID: parentID,
					workdir:   r.effectiveWorkdir(meta.Workdir),
					depth:     meta.Depth,
					maxDepth:  cfg.Agent.Subagents.MaxDepth,
					shell:     shellRunner,
					registry:  r.registry,
					maxSteps:  cfg.Agent.MaxSteps,
					service:   r,
				})
			}
		}
	}
	if err != nil {
		r.restoreParentClaim(job, false)
		return
	}
	req.OnStepMessages = func(records []agent.MessageRecord) error {
		return r.appendStepMessages(parentSess, records)
	}
	req.OnCompaction = func(res agent.CompactionResult) error {
		return r.appendCompaction(parentSess, res)
	}
	if ctx.Err() != nil {
		return
	}
	entries := notificationEntries(claimed, time.Now().UTC())
	parentSess.mu.Lock()
	err = r.openTurnLocked(parentSess, entries, "", &req)
	parentSess.mu.Unlock()
	if err != nil {
		r.restoreParentClaim(job, false)
		return
	}
	r.markNotificationsDelivered(claimed)
	r.releaseParentClaim(job)
	_, _ = r.agent.Run(ctx, req, nil)
}

func (r *Runtime) finishParentResumeJob(job *subagentJob) {
	s := r.scheduler
	s.mu.Lock()
	s.active--
	job.running = false
	job.cancel = nil
	job.claimed = nil
	if s.resumeJobs[job.target] == job {
		delete(s.resumeJobs, job.target)
	}
	if s.closed {
		s.signalLocked()
		s.mu.Unlock()
		return
	}
	if len(s.inbox[job.target]) > 0 && r.sessionRegistered(job.target) && !job.suppressResume {
		s.ensureResumeLocked(r, job.target)
	}
	s.signalLocked()
	s.mu.Unlock()
}
