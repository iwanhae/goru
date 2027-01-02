package session

import (
	"fmt"
	"strings"

	"goru/core/llm"
	"goru/core/record"
)

type historyItem struct {
	Message llm.Message
	Seq     int
	IsNote  bool
}

func convertToolCalls(calls []record.ToolCall) []llm.ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]llm.ToolCall, len(calls))
	for i, call := range calls {
		out[i] = llm.ToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments}
	}
	return out
}

func recordToolCalls(calls []llm.ToolCall) []record.ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]record.ToolCall, len(calls))
	for i, call := range calls {
		out[i] = record.ToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments}
	}
	return out
}

func usageToRecord(u llm.Usage) record.Usage {
	return record.Usage{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
	}
}

func usageFromRecord(u record.Usage) llm.Usage {
	return llm.Usage{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
	}
}

func projectRecord(rec record.Record, seq int) (historyItem, bool, error) {
	switch rec.Kind {
	case record.KindCompaction:
		return historyItem{}, false, nil
	case record.KindUser:
		return historyItem{
			Message: llm.Message{Role: llm.RoleUser, Content: rec.User.Text},
			Seq:     seq,
		}, true, nil
	case record.KindModel:
		return historyItem{
			Message: llm.Message{
				Role:      llm.RoleAssistant,
				Content:   rec.Model.Text,
				Reasoning: rec.Model.Reasoning,
				ToolCalls: convertToolCalls(rec.Model.ToolCalls),
			},
			Seq: seq,
		}, true, nil
	case record.KindTool:
		return historyItem{
			Message: llm.Message{
				Role:       llm.RoleTool,
				ToolCallID: rec.Tool.CallID,
				ToolName:   rec.Tool.Name,
				Content:    rec.Tool.Content,
			},
			Seq: seq,
		}, true, nil
	case record.KindSystem:
		if rec.System == nil || rec.System.Variant != record.SystemNote {
			return historyItem{}, false, nil
		}
		return historyItem{
			Message: llm.Message{
				Role:    llm.RoleUser,
				Content: rec.System.Message,
			},
			Seq:    seq,
			IsNote: true,
		}, true, nil
	default:
		return historyItem{}, false, fmt.Errorf("history: unknown record kind %q at seq %d", string(rec.Kind), seq)
	}
}

func projectItems(records []record.Record, baseSeq int, previous *record.CompactionEntry) ([]historyItem, error) {
	items := make([]historyItem, 0, len(records))
	for i, rec := range records {
		seq := baseSeq + i
		item, ok, err := projectRecord(rec, seq)
		if err != nil {
			return nil, err
		}
		if ok {
			items = append(items, item)
		}
	}
	if previous != nil {
		checkpoint := historyItem{
			Message: llm.Message{
				Role:    llm.RoleUser,
				Content: formatCompactionCheckpoint(previous.Summary),
			},
			Seq: -1,
		}
		out := make([]historyItem, 0, len(items)+1)
		out = append(out, checkpoint)
		out = append(out, items...)
		items = out
	}
	return items, nil
}

func historyMessages(items []historyItem) []llm.Message {
	out := make([]llm.Message, len(items))
	for i, item := range items {
		out[i] = item.Message
	}
	return out
}

func toolCallArguments(tc llm.ToolCall) string {
	if args := strings.TrimSpace(tc.Arguments); args != "" {
		return args
	}
	return "{}"
}

func fillMissingToolCallIDs(step int, calls []llm.ToolCall) {
	held := make(map[string]bool, len(calls))
	for _, call := range calls {
		held[call.ID] = true
	}
	for i := range calls {
		if calls[i].ID != "" {
			continue
		}
		base := fmt.Sprintf("call_%d_%d", step, i+1)
		id := base
		for suffix := 2; held[id]; suffix++ {
			id = fmt.Sprintf("%s_%d", base, suffix)
		}
		calls[i].ID = id
		held[id] = true
	}
}

type activeWindow struct {
	baseSeq      int
	records      []record.Record
	previous     *record.CompactionEntry
	lastUsage    *llm.Usage
	lastUsageSeq int
}

func findActiveWindow(all []record.Record) activeWindow {
	w := activeWindow{lastUsageSeq: -1}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Kind == record.KindCompaction && all[i].Compaction != nil {
			cp := *all[i].Compaction
			w.previous = &cp
			w.baseSeq = cp.FirstKept
			break
		}
	}
	if w.baseSeq > len(all) {
		w.baseSeq = len(all)
	}
	w.records = all[w.baseSeq:]
	for i := len(all) - 1; i >= w.baseSeq; i-- {
		if all[i].Kind == record.KindModel && all[i].Model != nil && all[i].Model.Usage.EffectiveTotal() > 0 {
			u := usageFromRecord(all[i].Model.Usage)
			w.lastUsage = &u
			w.lastUsageSeq = i
			break
		}
	}
	return w
}
