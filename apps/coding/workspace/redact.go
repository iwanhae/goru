package workspace

import (
	"goru/apps/coding/config"
	"goru/core/record"
	"goru/core/session"
)

func (r *Workspace) redactCompactionEntry(cfg config.Config, entry record.CompactionEntry) record.CompactionEntry {
	out := entry
	out.Summary = r.redactRunText(cfg, "", entry.Summary)
	if len(entry.ReadFiles) > 0 {
		out.ReadFiles = make([]string, len(entry.ReadFiles))
		for i, p := range entry.ReadFiles {
			out.ReadFiles[i] = r.redactRunText(cfg, "", p)
		}
	}
	if len(entry.ModifiedFiles) > 0 {
		out.ModifiedFiles = make([]string, len(entry.ModifiedFiles))
		for i, p := range entry.ModifiedFiles {
			out.ModifiedFiles[i] = r.redactRunText(cfg, "", p)
		}
	}
	return out
}

func (r *Workspace) redactRecord(cfg config.Config, rec record.Record) record.Record {
	out := rec
	switch rec.Kind {
	case record.KindUser:
		if rec.User != nil {
			user := *rec.User
			user.Text = r.redactRunText(cfg, "", user.Text)
			out.User = &user
		}
	case record.KindModel:
		if rec.Model != nil {
			model := *rec.Model
			model.Text = r.redactRunText(cfg, "", model.Text)
			model.Reasoning = r.redactRunText(cfg, "", model.Reasoning)
			if len(rec.Model.ToolCalls) > 0 {
				calls := make([]record.ToolCall, len(rec.Model.ToolCalls))
				for i, call := range rec.Model.ToolCalls {
					call.Arguments = r.redactRunText(cfg, "", call.Arguments)
					calls[i] = call
				}
				model.ToolCalls = calls
			}
			out.Model = &model
		}
	case record.KindTool:
		if rec.Tool != nil {
			toolRec := *rec.Tool
			toolRec.Content = r.redactRunText(cfg, "", toolRec.Content)
			out.Tool = &toolRec
		}
	case record.KindCompaction:
		if rec.Compaction != nil {
			compaction := r.redactCompactionEntry(cfg, *rec.Compaction)
			out.Compaction = &compaction
		}
	case record.KindSystem:
		if rec.System != nil {
			system := *rec.System
			system.Instructions = r.redactRunText(cfg, "", system.Instructions)
			system.Message = r.redactRunText(cfg, "", system.Message)
			out.System = &system
		}
	}
	return out
}

func (r *Workspace) redactAgentEvent(cfg config.Config, modelKey string, ev session.AgentEvent) session.AgentEvent {
	out := ev
	out.Text = r.redactRunText(cfg, modelKey, ev.Text)
	out.Arguments = r.redactRunText(cfg, modelKey, ev.Arguments)
	out.Output = r.redactRunText(cfg, modelKey, ev.Output)
	out.Error = r.redactRunText(cfg, modelKey, ev.Error)
	if ev.Compaction != nil {
		compaction := r.redactCompactionEntry(cfg, *ev.Compaction)
		out.Compaction = &compaction
	}
	return out
}

func (r *Workspace) redactRunView(cfg config.Config, view *RunView) *RunView {
	if view == nil {
		return nil
	}
	out := *view
	out.Activity = r.redactRunText(cfg, "", view.Activity)
	return &out
}
