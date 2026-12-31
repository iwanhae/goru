package runtime

import (
	"slices"

	"goru/internal/store"
	"goru/internal/tool"
)

func (t *turn) view() *TurnView {
	state := string(t.rec.State)
	errText := ""
	if t.rec.State == store.TurnFailed || t.rec.State == store.TurnInterrupted || t.rec.State == store.TurnCanceled {
		errText = t.rec.Error
	}
	input := ""
	if t.rec.State == store.TurnQueued {
		input = t.rec.Input
	}
	return &TurnView{
		ID:        t.rec.ID,
		Kind:      string(t.rec.Kind),
		State:     state,
		Input:     input,
		Step:      t.step,
		MaxSteps:  t.maxSteps,
		Activity:  t.activity,
		Latest:    t.latest,
		InFlight:  cloneInFlight(t.inFlight),
		Trace:     cloneTrace(t.trace),
		Error:     errText,
		StartedAt: t.rec.StartedAt,
		EndedAt:   t.rec.EndedAt,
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

func (r *Runtime) notifyChangedLocked() {
	close(r.changed)
	r.changed = make(chan struct{})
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
