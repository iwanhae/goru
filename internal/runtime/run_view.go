package runtime

import (
	"slices"

	"goru/internal/tool"
)

func (r *run) view() *RunView {
	return &RunView{
		ID:        r.id,
		Kind:      r.kind,
		Step:      r.step,
		MaxSteps:  r.maxSteps,
		Activity:  r.activity,
		Latest:    r.latest,
		InFlight:  cloneInFlight(r.inFlight),
		Trace:     cloneTrace(r.trace),
		StartedAt: r.startedAt,
	}
}

type subscription struct {
	sessionID string
	events    chan SessionEvent
	closed    bool
}

type SessionSubscription struct {
	Snapshot SessionDetail
	EventsCh <-chan SessionEvent
	OnClose  func()
}

func (s *SessionSubscription) Events() <-chan SessionEvent {
	if s == nil {
		return nil
	}
	return s.EventsCh
}

func (s *SessionSubscription) Close() {
	if s == nil || s.OnClose == nil {
		return
	}
	s.OnClose()
}

func (r *Runtime) detachSubscriptionLocked(sub *subscription) {
	if sub.closed {
		return
	}
	sub.closed = true
	if set := r.subs[sub.sessionID]; set != nil {
		delete(set, sub)
		if len(set) == 0 {
			delete(r.subs, sub.sessionID)
		}
	}
	close(sub.events)
}

func (r *Runtime) publishLocked(sessionID string, ev SessionEvent) {
	set := r.subs[sessionID]
	if len(set) == 0 {
		return
	}
	for sub := range set {
		select {
		case sub.events <- ev:
		default:
			r.detachSubscriptionLocked(sub)
		}
	}
}

func cloneInFlight(inFlight *tool.SubagentToolInFlight) *tool.SubagentToolInFlight {
	if inFlight == nil {
		return nil
	}
	cp := *inFlight
	return &cp
}

func cloneTrace(trace []tool.SubagentTraceEntry) []tool.SubagentTraceEntry {
	if len(trace) == 0 {
		return nil
	}
	return slices.Clone(trace)
}

func appendTraceEntry(trace []tool.SubagentTraceEntry, entry tool.SubagentTraceEntry) []tool.SubagentTraceEntry {
	trace = append(trace, entry)
	if len(trace) > subagentTraceMaxEntries {
		trace = append([]tool.SubagentTraceEntry(nil), trace[len(trace)-subagentTraceMaxEntries:]...)
	}
	return trace
}

func sessionStatus(sess *session) string {
	if sess.active != nil {
		return SessionStatusRunning
	}
	return SessionStatusIdle
}
