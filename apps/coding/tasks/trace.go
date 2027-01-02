package tasks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"goru/apps/coding/config"
	"goru/core/record"
	"goru/core/session"
)

func (m *Manager) trackTrace(entry *taskEntry, sub *session.Subscription) {
	defer sub.Close()
	currentStep := 0
	for ev := range sub.Events {
		if ev.Type != session.EventAgent || ev.Agent == nil {
			continue
		}
		ae := ev.Agent
		m.mu.Lock()
		switch ae.Type {
		case session.AgentEventStepStart:
			currentStep = ae.Step
		case session.AgentEventToolCall:
			entry.inFlight = &InFlightTool{
				Tool:      ae.ToolName,
				Arguments: clipRunes(ae.Arguments, snippetMaxRunes),
				StartedAt: time.Now().UTC(),
			}
		case session.AgentEventToolResult:
			outcome := "ok"
			if ae.IsError {
				outcome = "error"
			}
			args := ""
			if entry.inFlight != nil {
				args = entry.inFlight.Arguments
			}
			entry.inFlight = nil
			entry.trace = append(entry.trace, TraceEntry{
				Step:       currentStep,
				Tool:       ae.ToolName,
				Arguments:  args,
				Outcome:    outcome,
				DurationMs: ae.DurationMs,
				Snippet:    clipRunes(strings.TrimSpace(ae.Output), snippetMaxRunes),
			})
			if len(entry.trace) > maxTraceEntries {
				entry.trace = entry.trace[len(entry.trace)-maxTraceEntries:]
			}
		case session.AgentEventDone, session.AgentEventError:
			entry.inFlight = nil
		}
		m.mu.Unlock()
	}
}

func (m *Manager) makeOnComplete(entry *taskEntry) func(session.RunSummary) {
	return func(sum session.RunSummary) {
		m.mu.Lock()
		suppressed := entry.suppressDelivery
		entry.lastStatus = string(sum.Outcome)
		entry.lastError = sum.Error
		entry.lastOutputBytes = len(sum.Text)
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
				cfg := m.cfgMgr.Current()
				role, ok := config.LookupEffectiveSubagent(cfg, ownerTask.meta.Agent)
				if !ok {
					role, _ = config.LookupEffectiveSubagent(cfg, config.GeneralSubagentName)
				}
				runCfg, err := m.resolve(context.Background(), ownerTask.meta, role)
				if err != nil {
					return
				}
				sess, err := m.ensureOpen(context.Background(), ownerTask)
				if err != nil {
					return
				}
				runCfg.OnRunComplete = m.makeOnComplete(ownerTask)
				_, _ = sess.Submit(context.Background(), session.Input{Kind: session.InputSystemNote, Text: msg}, runCfg)
			}()
			return
		}
		if m.deliver != nil {
			m.deliver(meta.OwnerID, msg)
		}
	}
}

func (m *Manager) saveMeta(meta Meta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dst := filepath.Join(m.tasksDir, meta.ID+".meta.json")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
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
