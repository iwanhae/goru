package runtime

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"goru/internal/record"
)

type resultKey struct {
	childID   string
	resultSeq int
}

type derivedResult struct {
	ResultSeq  int
	Status     record.SubagentResultStatus
	Content    string
	TerminalTS time.Time
}

func autoWakeAllowed(records []record.Record) bool {
	i := len(records) - 1
	for i >= 0 {
		rec := records[i]
		if rec.Kind == record.KindMeta {
			i--
			continue
		}
		if rec.Kind == record.KindSystem && rec.System != nil && rec.System.Variant == record.SystemSubagentResult {
			i--
			continue
		}
		break
	}
	if i < 0 {
		return true
	}
	last := records[i]
	return last.Kind != record.KindSystem || last.System == nil || last.System.Variant != record.SystemCanceled
}

func fallbackResultContent(status record.SubagentResultStatus, message string) string {
	if strings.TrimSpace(message) != "" {
		return message
	}
	switch status {
	case record.SubagentStatusFailed:
		return "subagent failed"
	case record.SubagentStatusInterrupted:
		return "subagent interrupted"
	case record.SubagentStatusCanceled:
		return "canceled"
	default:
		return emptySubagentResponse
	}
}

func analyzeRuns(records []record.Record) (string, []derivedResult) {
	open := ""
	results := make([]derivedResult, 0)
	for i, rec := range records {
		if rec.Kind == record.KindMeta {
			continue
		}
		if open == "" {
			switch rec.Kind {
			case record.KindMeta, record.KindModel, record.KindTool, record.KindCompaction:
			case record.KindUser:
				open = "agent"
			case record.KindSystem:
				if rec.System == nil {
					continue
				}
				switch rec.System.Variant {
				case record.SystemError, record.SystemInterrupted, record.SystemCanceled:
				case record.SystemCompactRequest:
					open = "compact"
				case record.SystemSubagentResult:
					if autoWakeAllowed(records[:i]) {
						open = "agent"
					}
				}
			}
			continue
		}
		if open == "compact" {
			switch rec.Kind {
			case record.KindMeta, record.KindUser, record.KindModel, record.KindTool:
			case record.KindCompaction:
				open = ""
			case record.KindSystem:
				if rec.System == nil {
					continue
				}
				switch rec.System.Variant {
				case record.SystemCompactRequest, record.SystemSubagentResult:
				case record.SystemError, record.SystemInterrupted, record.SystemCanceled:
					open = ""
				}
			}
			continue
		}
		switch rec.Kind {
		case record.KindMeta, record.KindUser:
		case record.KindModel:
			if rec.Model != nil && len(rec.Model.ToolCalls) == 0 {
				content := rec.Model.Text
				if strings.TrimSpace(content) == "" {
					content = emptySubagentResponse
				}
				results = append(results, derivedResult{
					ResultSeq:  i,
					Status:     record.SubagentStatusCompleted,
					Content:    content,
					TerminalTS: rec.TS,
				})
				open = ""
			}
		case record.KindTool, record.KindCompaction:
		case record.KindSystem:
			if rec.System == nil {
				continue
			}
			var status record.SubagentResultStatus
			switch rec.System.Variant {
			case record.SystemError:
				status = record.SubagentStatusFailed
			case record.SystemInterrupted:
				status = record.SubagentStatusInterrupted
			case record.SystemCanceled:
				status = record.SubagentStatusCanceled
			default:
				continue
			}
			results = append(results, derivedResult{
				ResultSeq:  i,
				Status:     status,
				Content:    fallbackResultContent(status, rec.System.Message),
				TerminalTS: rec.TS,
			})
			open = ""
		}
	}
	return open, results
}

func deriveChildResults(child *session) []derivedResult {
	_, results := analyzeRuns(child.records)
	return results
}

func findDerivedResult(child *session, resultSeq int) (derivedResult, bool) {
	_, results := analyzeRuns(child.records)
	for _, res := range results {
		if res.ResultSeq == resultSeq {
			return res, true
		}
	}
	return derivedResult{}, false
}

func deliveredResultKeys(records []record.Record) map[resultKey]struct{} {
	out := make(map[resultKey]struct{})
	for _, rec := range records {
		if rec.Kind != record.KindSystem || rec.System == nil || rec.System.Variant != record.SystemSubagentResult || rec.System.Result == nil {
			continue
		}
		out[resultKey{childID: rec.System.Result.Child, resultSeq: rec.System.Result.ResultSeq}] = struct{}{}
	}
	return out
}

func (r *Runtime) enqueueUndeliveredChildResultsLocked(parent *session) bool {
	if parent.deleting {
		return false
	}
	delivered := deliveredResultKeys(parent.records)
	pending := make(map[resultKey]struct{})
	for _, item := range parent.mailbox {
		if item.kind == mailboxChildResult {
			pending[resultKey{childID: item.childID, resultSeq: item.resultSeq}] = struct{}{}
		}
	}
	type candidate struct {
		child  *session
		result derivedResult
	}
	var candidates []candidate
	for _, child := range r.sessions {
		if child.deleting || child.meta.ParentID != parent.meta.ID {
			continue
		}
		for _, res := range deriveChildResults(child) {
			key := resultKey{childID: child.meta.ID, resultSeq: res.ResultSeq}
			if _, ok := delivered[key]; ok {
				continue
			}
			if _, ok := pending[key]; ok {
				continue
			}
			candidates = append(candidates, candidate{child: child, result: res})
		}
	}
	slices.SortFunc(candidates, func(a, b candidate) int {
		return cmp.Or(
			a.result.TerminalTS.Compare(b.result.TerminalTS),
			strings.Compare(a.child.meta.ID, b.child.meta.ID),
			cmp.Compare(a.result.ResultSeq, b.result.ResultSeq),
		)
	})
	for _, c := range candidates {
		key := resultKey{childID: c.child.meta.ID, resultSeq: c.result.ResultSeq}
		parent.mailbox = append(parent.mailbox, mailboxItem{
			kind:       mailboxChildResult,
			arrivalSeq: r.nextArrivalSeqLocked(),
			childID:    c.child.meta.ID,
			resultSeq:  c.result.ResultSeq,
		})
		pending[key] = struct{}{}
	}
	return len(candidates) > 0
}

func (r *Runtime) deliverChildResultsLocked(parent *session) error {
	if parent.deleting {
		return nil
	}
	added := r.enqueueUndeliveredChildResultsLocked(parent)
	if added && parent.active == nil && !parent.deleting && !r.closed {
		return r.startNextLocked(parent)
	}
	return nil
}

func (r *Runtime) sessionTreeLocked(rootID string) []*session {
	root, ok := r.sessions[rootID]
	if !ok {
		return nil
	}
	out := []*session{root}
	seen := map[string]bool{rootID: true}
	for i := 0; i < len(out); i++ {
		parentID := out[i].meta.ID
		for id, sess := range r.sessions {
			if seen[id] || sess.meta.ParentID != parentID {
				continue
			}
			seen[id] = true
			out = append(out, sess)
		}
	}
	return out
}

func (r *Runtime) hasWorkInTreeLocked(rootID string) bool {
	for _, node := range r.sessionTreeLocked(rootID) {
		if node.active != nil {
			return true
		}
		for _, item := range node.mailbox {
			if item.kind == mailboxUser || item.kind == mailboxCompact {
				return true
			}
		}
	}
	return false
}

func (r *Runtime) cancelSessionLocked(sess *session) (bool, []context.CancelFunc, error) {
	nodes := r.sessionTreeLocked(sess.meta.ID)
	if len(nodes) == 0 {
		return false, nil, nil
	}
	nodeSet := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		nodeSet[node.meta.ID] = true
	}
	affected := make(map[string]bool)
	for _, node := range nodes {
		if node.deleting {
			continue
		}
		if node.active != nil {
			affected[node.meta.ID] = true
		}
		kept := make([]mailboxItem, 0, len(node.mailbox))
		removed := 0
		for _, item := range node.mailbox {
			if item.kind == mailboxUser || item.kind == mailboxCompact {
				removed++
				continue
			}
			kept = append(kept, item)
		}
		if removed > 0 {
			node.mailbox = kept
			affected[node.meta.ID] = true
			r.publishMailboxLocked(node)
		}
	}
	if len(affected) == 0 {
		return false, nil, nil
	}
	for i := len(nodes) - 1; i >= 0; i-- {
		node := nodes[i]
		if !affected[node.meta.ID] {
			continue
		}
		parentID := node.meta.ParentID
		if parentID != "" && nodeSet[parentID] {
			affected[parentID] = true
		}
	}
	var cancels []context.CancelFunc
	var firstErr error
	for _, node := range nodes {
		if node.deleting {
			continue
		}
		if node.active != nil {
			node.active.cancelRequested = true
			if node.active.cancel != nil {
				cancels = append(cancels, node.active.cancel)
			}
			continue
		}
		if !affected[node.meta.ID] {
			continue
		}
		rec := systemMessageRecord(record.SystemCanceled, "canceled", time.Now().UTC())
		if _, _, err := r.appendRecordLocked(node, rec); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("persist cancel barrier on session %s: %w", node.meta.ID, err)
		}
	}
	return true, cancels, firstErr
}

func unansweredToolCalls(records []record.Record) []record.ToolCall {
	last := -1
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		if rec.Kind == record.KindMeta {
			continue
		}
		if rec.Kind == record.KindModel && rec.Model != nil && len(rec.Model.ToolCalls) > 0 {
			last = i
			break
		}
	}
	if last < 0 {
		return nil
	}
	answered := make(map[string]bool)
	for i := last + 1; i < len(records); i++ {
		rec := records[i]
		if rec.Kind == record.KindMeta {
			continue
		}
		if rec.Kind != record.KindTool || rec.Tool == nil {
			break
		}
		answered[rec.Tool.CallID] = true
	}
	var missing []record.ToolCall
	for _, call := range records[last].Model.ToolCalls {
		if !answered[call.ID] {
			missing = append(missing, call)
		}
	}
	return missing
}
