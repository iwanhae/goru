package runtime

import (
	"slices"
	"strings"
	"time"

	"goru/internal/record"
	"goru/internal/store"
	"goru/internal/tool"
)

type childResult struct {
	Ref         record.ResultRef
	Child       *session
	Turn        *turn
	Status      record.SubagentResultStatus
	RawContent  string
	Summary     string
	OutputBytes int
	Truncated   bool
}

func (r *Runtime) directChildrenLocked(parentID string) []*session {
	var children []*session
	for _, sess := range r.sessions {
		if sess.meta.ParentID == parentID {
			children = append(children, sess)
		}
	}
	slices.SortFunc(children, func(a, b *session) int {
		if c := a.meta.CreatedAt.Compare(b.meta.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.meta.ID, b.meta.ID)
	})
	return children
}

func resultStatusForTurn(state store.TurnState) (record.SubagentResultStatus, bool) {
	switch state {
	case store.TurnCompleted:
		return record.SubagentStatusCompleted, true
	case store.TurnFailed:
		return record.SubagentStatusFailed, true
	case store.TurnInterrupted:
		return record.SubagentStatusInterrupted, true
	default:
		return "", false
	}
}

func turnResultStatus(state store.TurnState) (record.SubagentResultStatus, bool) {
	if state == store.TurnCanceled {
		return record.SubagentStatusCanceled, true
	}
	return resultStatusForTurn(state)
}

func turnResultContent(child *session, t *turn) (record.SubagentResultStatus, string, bool) {
	status, ok := resultStatusForTurn(t.rec.State)
	if !ok {
		return "", "", false
	}
	switch t.rec.State {
	case store.TurnCompleted:
		content := ""
		if t.rec.ResultEntry >= 0 && t.rec.ResultEntry < len(child.entries) {
			content = child.entries[t.rec.ResultEntry].Content
		}
		if strings.TrimSpace(content) == "" {
			content = emptySubagentResponse
		}
		return status, content, true
	case store.TurnFailed:
		errText := t.rec.Error
		if strings.TrimSpace(errText) == "" {
			errText = "subagent failed"
		}
		return status, errText, true
	case store.TurnInterrupted:
		errText := t.rec.Error
		if strings.TrimSpace(errText) == "" {
			errText = interruptedSubagentMessage
		}
		return status, errText, true
	default:
		return "", "", false
	}
}

func (r *Runtime) resultForTurnLocked(child *session, t *turn) (childResult, bool) {
	status, content, ok := turnResultContent(child, t)
	if !ok {
		return childResult{}, false
	}
	res := childResult{
		Ref:         record.ResultRef{ChildID: child.meta.ID, TurnID: t.rec.ID},
		Child:       child,
		Turn:        t,
		Status:      status,
		RawContent:  content,
		OutputBytes: len(content),
	}
	res.Summary, res.Truncated = truncateNotificationContent(content, child.meta.ID)
	return res, true
}

func (r *Runtime) childQuiescentLocked(child *session) bool {
	return child.active == nil && !hasQueuedTurn(child) && !child.deleting
}

func childResultTurns(child *session) []*turn {
	var lastTerminal *turn
	var results []*turn
	for _, t := range child.turns {
		if !t.rec.State.Terminal() {
			continue
		}
		lastTerminal = t
		if t.rec.State == store.TurnFailed || t.rec.State == store.TurnInterrupted {
			results = append(results, t)
		}
	}
	if lastTerminal != nil && lastTerminal.rec.State == store.TurnCompleted {
		results = append(results, lastTerminal)
	}
	return results
}

func (r *Runtime) settledChildResultsLocked(child *session) []childResult {
	turns := childResultTurns(child)
	results := make([]childResult, 0, len(turns))
	for _, t := range turns {
		if res, ok := r.resultForTurnLocked(child, t); ok {
			results = append(results, res)
		}
	}
	return results
}

func (r *Runtime) latestResultOutputBytesLocked(child *session) (int, bool) {
	turns := childResultTurns(child)
	if len(turns) == 0 {
		return 0, false
	}
	_, content, ok := turnResultContent(child, turns[len(turns)-1])
	if !ok {
		return 0, false
	}
	return len(content), true
}

func resultConsumptionRefs(results []childResult) []tool.ResultRef {
	refs := make([]tool.ResultRef, len(results))
	for i, res := range results {
		refs[i] = res.Ref
	}
	return refs
}

func (r *Runtime) pendingResultsLocked(parent *session) []childResult {
	var pending []childResult
	for _, child := range r.directChildrenLocked(parent.meta.ID) {
		if !r.childQuiescentLocked(child) {
			continue
		}
		for _, res := range r.settledChildResultsLocked(child) {
			if _, done := parent.consumed[res.Ref]; done {
				continue
			}
			pending = append(pending, res)
		}
	}
	slices.SortFunc(pending, func(a, b childResult) int {
		if c := a.Turn.rec.EndedAt.Compare(b.Turn.rec.EndedAt); c != 0 {
			return c
		}
		if c := strings.Compare(a.Ref.ChildID, b.Ref.ChildID); c != 0 {
			return c
		}
		return strings.Compare(a.Ref.TurnID, b.Ref.TurnID)
	})
	return pending
}

func notificationEntry(res childResult) store.MessageEntry {
	return store.MessageEntry{
		SubagentResult: &record.SubagentResult{
			TaskID:      res.Child.meta.ID,
			Agent:       res.Child.meta.Agent,
			Title:       res.Child.meta.Title,
			Status:      res.Status,
			Content:     res.Summary,
			OutputBytes: res.OutputBytes,
			Truncated:   res.Truncated,
		},
	}
}

func resultInputs(pending []childResult, now time.Time) ([]store.MessageEntry, []store.ResultRef) {
	entries := make([]store.MessageEntry, 0, len(pending))
	refs := make([]store.ResultRef, 0, len(pending))
	for _, res := range pending {
		entry := notificationEntry(res)
		entry.Timestamp = now
		entries = append(entries, entry)
		refs = append(refs, res.Ref)
	}
	return entries, refs
}
