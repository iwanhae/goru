package runtime

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

func (r *Runtime) InspectSubagent(ctx context.Context, callerSessionID, taskID string, opts tool.InspectSubagentOptions) (tool.SubagentInspection, error) {
	if r.subagentsClosed() {
		return tool.SubagentInspection{}, subagentsUnavailableError()
	}
	if _, err := r.requireCallerSession(callerSessionID); err != nil {
		return tool.SubagentInspection{}, err
	}
	target, meta, err := r.requireChildSession(callerSessionID, taskID)
	if err != nil {
		return tool.SubagentInspection{}, err
	}
	cfg, _ := r.config.CurrentWithGeneration()
	concurrency := cfg.Agent.Subagents.Concurrency
	maxDepth := cfg.Agent.Subagents.MaxDepth
	s := r.scheduler
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return tool.SubagentInspection{}, subagentsUnavailableError()
	}
	if r.sessionBlocked(callerSessionID) || r.sessionBlocked(taskID) || !r.sessionRegistered(taskID) {
		s.mu.Unlock()
		return tool.SubagentInspection{}, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, taskID)
	}
	state := s.ensureChildLocked(meta)
	inspection, needLoad := s.snapshotChildLocked(meta, state, concurrency, maxDepth)
	s.mu.Unlock()

	metaUpdatedAt := meta.UpdatedAt
	var rawOutput string
	if needLoad || opts.IncludeOutput {
		if err := r.load(target); err != nil {
			return tool.SubagentInspection{}, fmt.Errorf("load subagent %s: %w", taskID, err)
		}
		target.mu.Lock()
		entries := slices.Clone(target.entries)
		metaUpdatedAt = target.meta.UpdatedAt
		target.mu.Unlock()
		rawOutput = rawLastAssistantContent(entries)
		loadedLast := lastAssistantContent(entries)
		if loadedLast != "" {
			loadedLast = trimTailUTF8(loadedLast, idleLastMaxBytes)
		}
		loadedTrace := reconstructTraceFromEntries(entries)
		s.mu.Lock()
		current := s.children[taskID]
		if current != nil && current.job == nil {
			if current.last == "" && loadedLast != "" {
				current.last = loadedLast
			}
			if len(current.trace) == 0 && len(loadedTrace) > 0 {
				current.trace = loadedTrace
			}
			if current.outputBytes == 0 && len(rawOutput) > 0 {
				current.outputBytes = len(rawOutput)
			}
		}
		if current != nil {
			inspection, _ = s.snapshotChildLocked(meta, current, concurrency, maxDepth)
		}
		s.mu.Unlock()
	}
	if inspection.Status == tool.SubagentIdle && inspection.Idle != nil && inspection.Idle.LastActivity.IsZero() {
		inspection.Idle.LastActivity = metaUpdatedAt
	}
	if opts.IncludeOutput {
		inspection.Output = sliceOutputUTF8(rawOutput, opts.OutputOffset, opts.OutputLimit)
	}
	return inspection, nil
}

func rawLastAssistantContent(entries []store.MessageEntry) string {
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.Role != llm.RoleAssistant {
			continue
		}
		return entry.Content
	}
	return ""
}

func lastAssistantContent(entries []store.MessageEntry) string {
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.Role != llm.RoleAssistant {
			continue
		}
		if strings.TrimSpace(entry.Content) == "" {
			return emptySubagentResponse
		}
		return entry.Content
	}
	return ""
}
