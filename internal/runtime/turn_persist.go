package runtime

import (
	"context"
	"fmt"
	"slices"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/textutil"
	"goru/internal/tool"
)

func (r *Runtime) updateLiveEventLocked(t *turn, ev agent.Event) {
	switch ev.Type {
	case agent.EventStepStart:
		t.step = ev.Step
		t.maxSteps = ev.MaxSteps
		t.activity = ""
		t.latest = ""
		t.inFlight = nil
	case agent.EventToolCall:
		t.activity = formatToolActivity(ev.ToolName, ev.Arguments)
		t.inFlight = &tool.SubagentToolInFlight{
			Tool:      ev.ToolName,
			Arguments: compactTraceText(ev.Arguments, liveArgumentMaxBytes),
			StartedAt: r.now().UTC(),
		}
	case agent.EventToolResult:
		t.activity = formatToolFinished(ev.ToolName)
		args := ""
		if t.inFlight != nil && t.inFlight.Tool == ev.ToolName {
			args = t.inFlight.Arguments
		}
		t.inFlight = nil
		outcome := "ok"
		if ev.IsError {
			outcome = "error"
		}
		t.trace = appendTraceEntry(t.trace, tool.SubagentTraceEntry{
			Step:       t.step,
			Tool:       ev.ToolName,
			Arguments:  args,
			Outcome:    outcome,
			DurationMs: ev.DurationMs,
			Snippet:    compactTraceText(ev.Output, traceSnippetMaxBytes),
		})
	case agent.EventReasoningDelta, agent.EventAssistantDelta:
		t.latest = textutil.TrimTailUTF8(t.latest+ev.Text, liveLatestMaxBytes)
	case agent.EventError:
		t.inFlight = nil
		t.activity = textutil.TrimTailUTF8("error: "+ev.Error, liveActivityMaxBytes)
	}
}

func (r *Runtime) handleTurnEvent(sess *session, t *turn, ev agent.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess.active != t || sess.deleting {
		return
	}
	r.updateLiveEventLocked(t, ev)
	evCopy := ev
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "agent", Turn: t.view(), Event: &evCopy})
}

func (r *Runtime) persistMessage(sess *session, t *turn, record agent.MessageRecord) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess.deleting || (t.cancelRequested && record.Message.Role != llm.RoleTool) {
		return -1, context.Canceled
	}
	if sess.active != t {
		return -1, fmt.Errorf("turn %s is not active on session %s", t.rec.ID, sess.meta.ID)
	}
	var refs []store.ResultRef
	for _, ref := range record.Consumed {
		refs = append(refs, store.ResultRef{ChildID: ref.ChildID, TurnID: ref.TurnID})
	}
	entry := store.MessageEntry{
		Message:    record.Message,
		IsError:    record.IsError,
		DurationMs: record.DurationMs,
		Usage:      record.Usage,
		Timestamp:  record.Timestamp,
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	commit := store.Commit{Messages: []store.MessageEntry{entry}, Consumed: refs}
	if err := r.appendCommitLocked(sess, commit); err != nil {
		return -1, err
	}
	index := len(sess.entries) - 1
	r.notifyChangedLocked()
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "records", Messages: slices.Clone(commit.Messages)})
	return index, nil
}

func (r *Runtime) persistCompaction(sess *session, t *turn, res agent.CompactionResult) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess.deleting || t.cancelRequested {
		return context.Canceled
	}
	if sess.active != t {
		return fmt.Errorf("turn %s is not active on session %s", t.rec.ID, sess.meta.ID)
	}
	entry := store.CompactionEntry(res)
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	if err := r.appendCommitLocked(sess, store.Commit{Compaction: &entry}); err != nil {
		return fmt.Errorf("persist compaction: %w", err)
	}
	r.notifyChangedLocked()
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "records", Compaction: &entry})
	return nil
}
