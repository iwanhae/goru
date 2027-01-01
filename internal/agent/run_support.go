package agent

import (
	"fmt"
	"strings"

	"goru/internal/llm"
	"goru/internal/record"
)

type UsageBaseline struct {
	Usage record.Usage
	Seq   int
}

func ValidateRunRequest(req RunRequest) error {
	if req.Provider == nil {
		return fmt.Errorf("agent: provider is required")
	}
	if strings.TrimSpace(req.Model) == "" {
		return fmt.Errorf("agent: model is required")
	}
	if req.Registry == nil {
		return fmt.Errorf("agent: registry is required")
	}
	if req.SubagentService != nil && strings.TrimSpace(req.SessionID) == "" {
		return fmt.Errorf("agent: session_id is required when subagents are available")
	}
	if req.Subagent != nil && strings.TrimSpace(req.Subagent.Name) == "" {
		return fmt.Errorf("agent: subagent name is required")
	}
	if req.Subagent != nil && req.MaxDepth < 1 {
		return fmt.Errorf("agent: max_depth must be positive for subagent runs")
	}
	if req.MaxSteps < 0 {
		return fmt.Errorf("agent: max_steps must be non-negative")
	}
	if req.ContextWindow < 0 {
		return fmt.Errorf("agent: context_window must be non-negative")
	}
	if req.Depth < 0 {
		return fmt.Errorf("agent: depth must be non-negative")
	}
	if req.MaxDepth < 0 {
		return fmt.Errorf("agent: max_depth must be non-negative")
	}
	if req.BaseSeq < 0 {
		return fmt.Errorf("agent: base_seq must be non-negative")
	}
	if req.PreviousCompaction != nil && req.BaseSeq != req.PreviousCompaction.FirstKept {
		return fmt.Errorf("agent: base_seq must equal previous_compaction.first_kept")
	}
	if req.UsageBaseline != nil {
		seq := req.UsageBaseline.Seq
		if seq < req.BaseSeq || seq >= req.BaseSeq+len(req.History) {
			return fmt.Errorf("agent: usage_baseline seq must point to a model record in history")
		}
		if req.History[seq-req.BaseSeq].Kind != record.KindModel {
			return fmt.Errorf("agent: usage_baseline seq must point to a model record in history")
		}
	}
	if req.Compaction != nil && req.Compaction.Enabled {
		if req.Compaction.Provider == nil {
			return fmt.Errorf("agent: compaction provider is required when enabled")
		}
		if strings.TrimSpace(req.Compaction.Model) == "" {
			return fmt.Errorf("agent: compaction model is required when enabled")
		}
		if req.Compaction.KeepRecentTokens <= 0 {
			return fmt.Errorf("agent: compaction keep_recent_tokens must be positive when enabled")
		}
		if req.Compaction.ReserveTokens <= 0 {
			return fmt.Errorf("agent: compaction reserve_tokens must be positive when enabled")
		}
	}
	if _, err := projectHistory(req.History, req.BaseSeq, req.PreviousCompaction); err != nil {
		return err
	}
	return nil
}

type activeRecord struct {
	Seq    int
	Record record.Record
}

type runHistory struct {
	baseSeq      int
	records      []activeRecord
	previous     *CompactionResult
	lastUsage    *llm.Usage
	lastUsageSeq int
}

func (h *runHistory) rawRecords() []record.Record {
	out := make([]record.Record, len(h.records))
	for i, rec := range h.records {
		out[i] = rec.Record
	}
	return out
}

func (h *runHistory) nextSeq() int {
	return h.baseSeq + len(h.records)
}

func (h *runHistory) append(seq int, rec record.Record) {
	h.records = append(h.records, activeRecord{Seq: seq, Record: rec})
}

func (h *runHistory) project() ([]historyItem, error) {
	return projectHistory(h.rawRecords(), h.baseSeq, h.previous)
}

func (h *runHistory) contextTokens(systemPrompt string) (int, error) {
	items, err := projectItems(h.rawRecords(), h.baseSeq, h.previous, false)
	if err != nil {
		return 0, err
	}
	return estimateContextTokens(systemPrompt, items, h.lastUsage, h.lastUsageSeq), nil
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

func persistRecord(cb RecordCallback, expectedSeq int, rec record.Record) error {
	if cb == nil {
		return nil
	}
	seq, err := cb(rec)
	if err != nil {
		return err
	}
	if seq != expectedSeq {
		return fmt.Errorf("record seq %d, want %d", seq, expectedSeq)
	}
	return nil
}
