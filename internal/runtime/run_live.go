package runtime

import (
	"context"
	"fmt"

	"goru/internal/agent"
	"goru/internal/record"
	"goru/internal/store"
	"goru/internal/textutil"
	"goru/internal/tool"
)

const (
	recordCallbackModel = iota
	recordCallbackTool
	recordCallbackCompaction
)

func (r *Runtime) updateLiveEventLocked(run *run, ev agent.Event) {
	switch ev.Type {
	case agent.EventStepStart:
		run.step = ev.Step
		run.maxSteps = ev.MaxSteps
		run.activity = ""
		run.latest = ""
		run.inFlight = nil
	case agent.EventToolCall:
		run.activity = formatToolActivity(ev.ToolName, ev.Arguments)
		run.inFlight = &tool.SubagentToolInFlight{
			Tool:      ev.ToolName,
			Arguments: compactTraceText(ev.Arguments, liveArgumentMaxBytes),
			StartedAt: r.now().UTC(),
		}
	case agent.EventToolResult:
		run.activity = formatToolFinished(ev.ToolName)
		args := ""
		if run.inFlight != nil && run.inFlight.Tool == ev.ToolName {
			args = run.inFlight.Arguments
		}
		run.inFlight = nil
		outcome := "ok"
		if ev.IsError {
			outcome = "error"
		}
		run.trace = appendTraceEntry(run.trace, tool.SubagentTraceEntry{
			Step:       run.step,
			Tool:       ev.ToolName,
			Arguments:  args,
			Outcome:    outcome,
			DurationMs: ev.DurationMs,
			Snippet:    compactTraceText(ev.Output, traceSnippetMaxBytes),
		})
	case agent.EventReasoningDelta, agent.EventAssistantDelta:
		run.latest = textutil.TrimTailUTF8(run.latest+ev.Text, liveLatestMaxBytes)
	case agent.EventError:
		run.inFlight = nil
		run.activity = textutil.TrimTailUTF8("error: "+ev.Error, liveActivityMaxBytes)
	}
}

func (r *Runtime) handleRunEvent(sess *session, run *run, cfg store.Config, modelKey string, ev agent.Event) {
	redacted := r.redactAgentEvent(cfg, modelKey, ev)
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess.active != run || sess.deleting {
		return
	}
	r.updateLiveEventLocked(run, redacted)
	evCopy := redacted
	view := r.redactRunView(cfg, run.view())
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "agent", Run: view, Event: &evCopy})
}

func (r *Runtime) persistAgentRecord(sess *session, run *run, rec record.Record, kind int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess.deleting {
		return -1, context.Canceled
	}
	if sess.active != run {
		return -1, fmt.Errorf("run %s is not active on session %s", run.id, sess.meta.ID)
	}
	if (kind == recordCallbackModel || kind == recordCallbackCompaction) && run.cancelRequested {
		return -1, context.Canceled
	}
	if kind == recordCallbackCompaction && rec.Kind == record.KindCompaction && rec.Compaction != nil {
		translated, err := r.translateCompactionFirstKeptLocked(sess, run, *rec.Compaction)
		if err != nil {
			return -1, err
		}
		rec.Compaction = &translated
	}
	_, realSeq, err := r.appendRecordLocked(sess, rec)
	if err != nil {
		return -1, err
	}
	virtualSeq := run.virtualNextSeq
	if run.seqMap == nil {
		run.seqMap = make(map[int]int)
	}
	run.seqMap[virtualSeq] = realSeq
	run.virtualNextSeq++
	if kind == recordCallbackModel && rec.Kind == record.KindModel && rec.Model != nil && len(rec.Model.ToolCalls) == 0 {
		run.terminalSeq = realSeq
	}
	return virtualSeq, nil
}

func (r *Runtime) translateCompactionFirstKeptLocked(sess *session, run *run, entry record.CompactionEntry) (record.CompactionEntry, error) {
	firstKept := entry.FirstKept
	realSeq := -1
	switch {
	case firstKept == run.virtualNextSeq:
		realSeq = len(sess.records)
	case firstKept >= 0 && firstKept < run.initialRecordCount:
		realSeq = firstKept
	default:
		if mapped, ok := run.seqMap[firstKept]; ok {
			realSeq = mapped
		}
	}
	if realSeq < 0 || realSeq > len(sess.records) {
		return entry, fmt.Errorf("compaction first_kept %d outside active window", firstKept)
	}
	entry.FirstKept = realSeq
	return entry, nil
}
