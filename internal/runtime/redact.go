package runtime

import (
	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

func (r *Runtime) redactMessageValue(cfg store.Config, msg llm.Message) llm.Message {
	out := msg
	out.Content = r.redactRunText(cfg, "", msg.Content)
	out.Reasoning = r.redactRunText(cfg, "", msg.Reasoning)
	if len(msg.ToolCalls) > 0 {
		calls := make([]llm.ToolCall, len(msg.ToolCalls))
		for i, call := range msg.ToolCalls {
			outCall := call
			outCall.Arguments = r.redactRunText(cfg, "", call.Arguments)
			calls[i] = outCall
		}
		out.ToolCalls = calls
	}
	return out
}

func (r *Runtime) redactMessageEntry(cfg store.Config, entry store.MessageEntry) store.MessageEntry {
	out := entry
	out.Message = r.redactMessageValue(cfg, entry.Message)
	if entry.SubagentResult != nil {
		result := *entry.SubagentResult
		result.Title = r.redactRunText(cfg, "", result.Title)
		result.Content = r.redactRunText(cfg, "", result.Content)
		out.SubagentResult = &result
	}
	return out
}

func (r *Runtime) redactCompactionEntry(cfg store.Config, entry store.CompactionEntry) store.CompactionEntry {
	out := entry
	out.Summary = r.redactRunText(cfg, "", entry.Summary)
	return out
}

func (r *Runtime) redactTurnRecord(cfg store.Config, rec store.TurnRecord) store.TurnRecord {
	out := rec
	out.Input = r.redactRunText(cfg, "", rec.Input)
	out.Error = r.redactRunText(cfg, "", rec.Error)
	return out
}

func (r *Runtime) redactSessionMeta(cfg store.Config, meta store.SessionMeta) store.SessionMeta {
	out := meta
	out.Title = r.redactRunText(cfg, "", meta.Title)
	return out
}

func (r *Runtime) redactCommit(cfg store.Config, commit store.Commit) store.Commit {
	out := commit
	if commit.Meta != nil {
		meta := r.redactSessionMeta(cfg, *commit.Meta)
		out.Meta = &meta
	}
	if commit.Turn != nil {
		turn := r.redactTurnRecord(cfg, *commit.Turn)
		out.Turn = &turn
	}
	if len(commit.Messages) > 0 {
		messages := make([]store.MessageEntry, len(commit.Messages))
		for i, entry := range commit.Messages {
			messages[i] = r.redactMessageEntry(cfg, entry)
		}
		out.Messages = messages
	}
	if commit.Compaction != nil {
		compaction := r.redactCompactionEntry(cfg, *commit.Compaction)
		out.Compaction = &compaction
	}
	return out
}

func (r *Runtime) redactCompactionResult(cfg store.Config, res agent.CompactionResult) agent.CompactionResult {
	return r.redactCompactionEntry(cfg, res)
}

func (r *Runtime) redactAgentEvent(cfg store.Config, modelKey string, ev agent.Event) agent.Event {
	out := ev
	out.Text = r.redactRunText(cfg, modelKey, ev.Text)
	out.Arguments = r.redactRunText(cfg, modelKey, ev.Arguments)
	out.Output = r.redactRunText(cfg, modelKey, ev.Output)
	out.Error = r.redactRunText(cfg, modelKey, ev.Error)
	if ev.Compaction != nil {
		compaction := *ev.Compaction
		compaction.Summary = r.redactRunText(cfg, modelKey, compaction.Summary)
		out.Compaction = &compaction
	}
	return out
}

func (r *Runtime) redactTurnView(cfg store.Config, view *TurnView) *TurnView {
	if view == nil {
		return nil
	}
	out := *view
	out.Input = r.redactRunText(cfg, "", view.Input)
	out.Activity = r.redactRunText(cfg, "", view.Activity)
	out.Latest = r.redactRunText(cfg, "", view.Latest)
	out.Error = r.redactRunText(cfg, "", view.Error)
	if view.InFlight != nil {
		inFlight := *view.InFlight
		inFlight.Arguments = r.redactRunText(cfg, "", inFlight.Arguments)
		out.InFlight = &inFlight
	}
	if len(view.Trace) > 0 {
		trace := make([]tool.SubagentTraceEntry, len(view.Trace))
		for i, entry := range view.Trace {
			entry.Arguments = r.redactRunText(cfg, "", entry.Arguments)
			entry.Snippet = r.redactRunText(cfg, "", entry.Snippet)
			trace[i] = entry
		}
		out.Trace = trace
	}
	return &out
}
