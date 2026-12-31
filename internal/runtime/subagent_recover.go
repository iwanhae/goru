package runtime

import (
	"cmp"
	"fmt"
	"log"
	"slices"
	"time"

	"goru/internal/store"
)

type recoveredRun struct {
	runID       string
	queued      bool
	message     string
	queuedAt    time.Time
	started     bool
	startedAt   time.Time
	finished    bool
	finishedAt  time.Time
	status      store.SubagentResultStatus
	content     string
	outputBytes int
	truncated   bool
	errText     string
	delivered   bool
}

func replaySubagentEvents(events []store.SubagentEvent) ([]*recoveredRun, time.Time) {
	byID := make(map[string]*recoveredRun)
	order := make([]*recoveredRun, 0)
	var lastActivity time.Time

	getOrCreate := func(runID string) *recoveredRun {
		if run, ok := byID[runID]; ok {
			return run
		}
		run := &recoveredRun{runID: runID}
		byID[runID] = run
		order = append(order, run)
		return run
	}

	for _, ev := range events {
		if ev.Timestamp.After(lastActivity) {
			lastActivity = ev.Timestamp
		}
		if ev.RunID == "" {
			continue
		}
		run := getOrCreate(ev.RunID)
		switch ev.Type {
		case store.SubagentEventQueued:
			run.queued = true
			run.message = ev.Message
			run.queuedAt = ev.Timestamp
		case store.SubagentEventStarted:
			run.started = true
			run.startedAt = ev.Timestamp
		case store.SubagentEventFinished:
			run.finished = true
			run.finishedAt = ev.Timestamp
			run.status = ev.Status
			run.content = ev.Content
			run.outputBytes = ev.OutputBytes
			run.truncated = ev.Truncated
			run.errText = ev.Error
		case store.SubagentEventDelivered:
			run.delivered = true
		}
	}
	return order, lastActivity
}

func (r *Runtime) recoverSubagents() error {
	type childEntry struct {
		sess *session
		meta store.SessionMeta
	}
	var children []childEntry
	r.mu.RLock()
	for _, sess := range r.sessions {
		sess.mu.Lock()
		meta := sess.meta
		sess.mu.Unlock()
		if meta.ParentID != "" {
			children = append(children, childEntry{sess: sess, meta: meta})
		}
	}
	r.mu.RUnlock()

	if len(children) == 0 {
		return nil
	}

	slices.SortFunc(children, func(a, b childEntry) int {
		return cmp.Or(a.meta.CreatedAt.Compare(b.meta.CreatedAt), cmp.Compare(a.meta.ID, b.meta.ID))
	})

	now := r.now().UTC()
	s := r.scheduler

	for _, child := range children {
		ss, err := r.store.LoadSession(child.meta.ID)
		if err != nil {
			log.Printf("warning: skipping subagent recovery for unreadable session %s: %v", child.meta.ID, err)
			continue
		}
		ss.Meta = normalizeLegacySessionDepth(ss.Meta, child.meta.Depth)
		ss.Meta.Shell = normalizeSessionShell(ss.Meta.Shell)
		child.sess.mu.Lock()
		child.sess.meta = ss.Meta
		child.sess.entries = ss.Messages
		child.sess.compactions = ss.Compactions
		child.sess.loaded = true
		child.sess.mu.Unlock()

		meta := ss.Meta
		runs, lastActivity := replaySubagentEvents(ss.SubagentEvents)
		if lastActivity.IsZero() {
			lastActivity = meta.UpdatedAt
		}

		var interruptedEvents []store.SubagentEvent
		for _, run := range runs {
			if run.started && !run.finished {
				ev := store.SubagentEvent{
					Type:        store.SubagentEventFinished,
					RunID:       run.runID,
					Status:      store.SubagentStatusInterrupted,
					Content:     interruptedSubagentMessage,
					OutputBytes: len(interruptedSubagentMessage),
					Error:       interruptedSubagentMessage,
					Timestamp:   now,
				}
				interruptedEvents = append(interruptedEvents, ev)
				run.finished = true
				run.finishedAt = now
				run.status = store.SubagentStatusInterrupted
				run.content = interruptedSubagentMessage
				run.outputBytes = len(interruptedSubagentMessage)
				run.errText = interruptedSubagentMessage
				if now.After(lastActivity) {
					lastActivity = now
				}
			}
		}
		if len(interruptedEvents) > 0 {
			if err := r.store.AppendSubagentEvents(meta.ID, interruptedEvents...); err != nil {
				return fmt.Errorf("persist interrupted event for subagent %s: %w", meta.ID, err)
			}
		}

		var lastFinished *recoveredRun
		var undelivered []pendingNotification
		var pendingQueued []queuedRun
		for _, run := range runs {
			if run.finished {
				lastFinished = run
				if !run.delivered && (run.status == store.SubagentStatusCompleted || run.status == store.SubagentStatusFailed || run.status == store.SubagentStatusInterrupted) {
					undelivered = append(undelivered, pendingNotification{
						runID: run.runID,
						result: store.SubagentResult{
							TaskID:      meta.ID,
							Agent:       meta.Agent,
							Title:       meta.Title,
							Status:      run.status,
							Content:     run.content,
							OutputBytes: run.outputBytes,
							Truncated:   run.truncated,
							IsError:     run.status == store.SubagentStatusFailed || run.status == store.SubagentStatusInterrupted,
						},
					})
				}
				continue
			}
			if run.queued && !run.started {
				pendingQueued = append(pendingQueued, queuedRun{
					runID:    run.runID,
					message:  run.message,
					queuedAt: run.queuedAt,
				})
			}
		}

		s.mu.Lock()
		state := s.ensureChildLocked(meta)
		state.lastActivity = lastActivity
		if lastFinished != nil {
			state.lastStatus = lastFinished.status
			switch lastFinished.status {
			case store.SubagentStatusCompleted:
				state.last = trimTailUTF8(lastFinished.content, idleLastMaxBytes)
				state.lastError = ""
			case store.SubagentStatusFailed, store.SubagentStatusInterrupted:
				errMsg := lastFinished.errText
				if errMsg == "" {
					errMsg = lastFinished.content
				}
				state.lastError = boundLastError(errMsg)
			case store.SubagentStatusCanceled:
				state.lastError = ""
			}
		}
		if state.last == "" {
			if loadedLast := lastAssistantContent(ss.Messages); loadedLast != "" {
				state.last = trimTailUTF8(loadedLast, idleLastMaxBytes)
			}
		}

		if len(undelivered) > 0 && r.sessionRegistered(meta.ParentID) {
			s.inbox[meta.ParentID] = append(s.inbox[meta.ParentID], undelivered...)
			s.ensureResumeLocked(r, meta.ParentID)
		}

		if len(pendingQueued) > 0 {
			first := pendingQueued[0]
			job := &subagentJob{
				kind:     jobChildTurn,
				runID:    first.runID,
				target:   meta.ID,
				parent:   meta.ParentID,
				message:  first.message,
				queuedAt: first.queuedAt,
			}
			state.job = job
			state.mailbox = append(state.mailbox, pendingQueued[1:]...)
			s.queue = append(s.queue, job)
		}
		s.mu.Unlock()
	}

	s.mu.Lock()
	if len(s.queue) > 0 {
		s.signalLocked()
		s.ensureStarted(r)
	}
	s.mu.Unlock()
	return nil
}
