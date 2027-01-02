package tasks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"goru/core/record"
	"goru/core/session"
)

func (m *Manager) makeOnComplete(entry *taskEntry, epoch uint64) func(session.RunSummary) {
	return func(sum session.RunSummary) {
		m.mu.Lock()
		suppressed := entry.deliveryEpoch != epoch
		entry.meta.UpdatedAt = time.Now().UTC()
		meta := entry.meta
		m.mu.Unlock()

		_ = m.saveMeta(meta)
		if suppressed {
			return
		}

		body := sum.Text
		if body == "" {
			if sum.Error != "" {
				body = sum.Error
			} else {
				body = "(empty response)"
			}
		}
		msg := fmt.Sprintf("<task_result task_id=%q agent=%q title=%q status=%q>\n%s\n</task_result>",
			meta.ID, meta.Agent, meta.Title, string(sum.Outcome), body)

		m.mu.Lock()
		ownerTask, isTask := m.tasks[meta.OwnerID]
		m.mu.Unlock()
		if isTask {
			go func() {
				_ = m.submitToTask(context.Background(), ownerTask, session.Input{Kind: session.InputSystemNote, Text: msg})
			}()
			return
		}
		if m.deliver != nil {
			m.deliver(meta.OwnerID, msg)
		}
	}
}

func (m *Manager) saveMeta(meta Meta) error {
	if m.metaStore == nil {
		return nil
	}
	return m.metaStore.Save(meta)
}

func deriveTrace(recs []record.Record, maxEntries int) []TraceEntry {
	callArgs := make(map[string]string)
	callStep := make(map[string]int)
	step := 0
	var trace []TraceEntry
	for _, r := range recs {
		switch r.Kind {
		case record.KindUser:
			step = 0
		case record.KindModel:
			if r.Model != nil {
				step++
				for _, tc := range r.Model.ToolCalls {
					callArgs[tc.ID] = clipRunes(tc.Arguments, snippetMaxRunes)
					callStep[tc.ID] = step
				}
			}
		case record.KindTool:
			if r.Tool != nil {
				outcome := "ok"
				if r.Tool.IsError {
					outcome = "error"
				}
				trace = append(trace, TraceEntry{
					Step:       callStep[r.Tool.CallID],
					Tool:       r.Tool.Name,
					Arguments:  callArgs[r.Tool.CallID],
					Outcome:    outcome,
					DurationMs: r.Tool.DurationMs,
					Snippet:    clipRunes(strings.TrimSpace(r.Tool.Content), snippetMaxRunes),
				})
			}
		case record.KindCompaction, record.KindSystem:
		}
	}
	if maxEntries > 0 && len(trace) > maxEntries {
		trace = trace[len(trace)-maxEntries:]
	}
	return trace
}

func deriveLastOutcome(recs []record.Record) (status string, outputBytes int, lastErr string) {
	for i := len(recs) - 1; i >= 0; i-- {
		r := recs[i]
		if r.Kind == record.KindModel && r.Model != nil && len(r.Model.ToolCalls) == 0 {
			return string(session.OutcomeCompleted), len(r.Model.Text), ""
		}
		if r.Kind == record.KindSystem && r.System != nil {
			switch r.System.Variant {
			case record.SystemCanceled:
				return string(session.OutcomeCanceled), 0, r.System.Message
			case record.SystemError:
				return string(session.OutcomeFailed), 0, r.System.Message
			case record.SystemInterrupted:
				return "interrupted", 0, r.System.Message
			case record.SystemCompactRequest, record.SystemNote:
			}
		}
	}
	return "", 0, ""
}

func clipRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}

func newTaskID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
