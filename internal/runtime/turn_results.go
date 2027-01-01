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

func (r *Runtime) resultForTurnLocked(child *session, t *turn) (childResult, bool) {
	status, ok := resultStatusForTurn(t.rec.State)
	if !ok {
		return childResult{}, false
	}
	res := childResult{
		Ref:    record.ResultRef{ChildID: child.meta.ID, TurnID: t.rec.ID},
		Child:  child,
		Turn:   t,
		Status: status,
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
		res.RawContent = content
		res.OutputBytes = len(content)
		summary, truncated := truncateNotificationContent(content, child.meta.ID)
		res.Summary = summary
		res.Truncated = truncated
	case store.TurnFailed:
		errText := t.rec.Error
		if strings.TrimSpace(errText) == "" {
			errText = "subagent failed"
		}
		res.RawContent = errText
		res.OutputBytes = len(errText)
		summary, truncated := truncateNotificationContent(errText, child.meta.ID)
		res.Summary = summary
		res.Truncated = truncated
	case store.TurnInterrupted:
		errText := t.rec.Error
		if strings.TrimSpace(errText) == "" {
			errText = interruptedSubagentMessage
		}
		res.RawContent = errText
		res.OutputBytes = len(errText)
		summary, truncated := truncateNotificationContent(errText, child.meta.ID)
		res.Summary = summary
		res.Truncated = truncated
	default:
		return childResult{}, false
	}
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

type childIdleState struct {
	last    *turn
	status  record.SubagentResultStatus
	errText string
	results []childResult
}

func (r *Runtime) childIdleStateLocked(child *session) childIdleState {
	state := childIdleState{
		last:    lastTerminalTurn(child),
		results: r.settledChildResultsLocked(child),
	}
	if state.last == nil {
		return state
	}
	if status, ok := turnResultStatus(state.last.rec.State); ok {
		state.status = status
	}
	if state.last.rec.State == store.TurnFailed || state.last.rec.State == store.TurnInterrupted {
		state.errText = boundLastError(state.last.rec.Error)
	}
	return state
}

func (s childIdleState) latestResult() (childResult, bool) {
	if len(s.results) == 0 {
		return childResult{}, false
	}
	return s.results[len(s.results)-1], true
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
