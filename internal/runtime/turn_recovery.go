package runtime

import (
	"slices"
	"strings"
	"time"

	"goru/internal/record"
	"goru/internal/store"
)

func (r *Runtime) recoverTurns() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.sessions))
	for id := range r.sessions {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		sess := r.sessions[id]
		now := time.Now().UTC()
		interruptedMessage := interruptedSubagentMessage
		if sess.meta.ParentID == "" && sess.meta.Agent == "" {
			interruptedMessage = "turn interrupted by restart"
		}
		for _, t := range sess.turns {
			if t.rec.State != store.TurnRunning {
				continue
			}
			var messages []store.MessageEntry
			content := record.ClosedToolContent(false, interruptedMessage)
			for _, call := range unansweredToolCalls(sess.entries) {
				messages = append(messages, syntheticToolEntry(call, content, now))
			}
			rec := t.rec
			rec.State = store.TurnInterrupted
			rec.Error = interruptedMessage
			rec.EndedAt = now
			commit := store.Commit{Turn: &rec, Messages: messages}
			if _, err := r.appendCommitLocked(sess, commit); err != nil {
				return err
			}
		}
	}
	for _, id := range ids {
		sess := r.sessions[id]
		if sess.deleting {
			continue
		}
		if hasQueuedTurn(sess) {
			r.wakeDispatcherLocked()
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		sa, sb := r.sessions[a], r.sessions[b]
		if sa.meta.Depth != sb.meta.Depth {
			return sb.meta.Depth - sa.meta.Depth
		}
		return strings.Compare(a, b)
	})
	for _, id := range ids {
		sess := r.sessions[id]
		if !sess.deleting {
			r.pumpParentLocked(id)
		}
	}
	return nil
}

func (r *Runtime) startDispatchLoop() {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			r.mu.Lock()
			if !r.closed {
				r.startReadyChildTurnsLocked()
			}
			queued := len(r.runnableQueueLocked()) > 0
			r.mu.Unlock()
			var timer <-chan time.Time
			var t *time.Timer
			if queued {
				t = time.NewTimer(25 * time.Millisecond)
				timer = t.C
			}
			select {
			case <-r.bgCtx.Done():
				if t != nil {
					t.Stop()
				}
				return
			case <-r.wake:
				if t != nil {
					t.Stop()
				}
			case <-timer:
			}
		}
	}()
	r.mu.Lock()
	if !r.closed {
		r.startReadyChildTurnsLocked()
	}
	r.mu.Unlock()
}
