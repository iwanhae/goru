package runtime

import (
	"context"
	"log"
	"slices"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
)

func (r *Runtime) startReadyChildTurnsLocked() {
	for r.childActive < r.childConcurrencyLocked() && !r.closed {
		queue := r.runnableQueueLocked()
		var picked *turn
		var pickedSess *session
		for _, t := range queue {
			sess := r.findSessionForTurnLocked(t)
			if sess == nil || sess.deleting || sess.active != nil {
				continue
			}
			picked, pickedSess = t, sess
			break
		}
		if picked == nil {
			return
		}
		r.startQueuedChildTurnLocked(pickedSess, picked)
	}
}

func (r *Runtime) childConcurrencyLocked() int {
	cfg, _ := r.config.CurrentWithGeneration()
	return cfg.Agent.Subagents.Concurrency
}

func (r *Runtime) startQueuedChildTurnLocked(sess *session, t *turn) {
	now := time.Now().UTC()
	rec := t.rec
	rec.State = store.TurnRunning
	rec.StartedAt = now
	rec.QueuedAt = t.rec.QueuedAt
	var messages []store.MessageEntry
	var consumed []store.ResultRef
	switch rec.Kind {
	case store.TurnChild:
		input := rec.Input
		rec.Input = ""
		messages = []store.MessageEntry{{
			Message:   llm.Message{Role: llm.RoleUser, Content: input},
			Timestamp: now,
		}}
	case store.TurnContinue:
		pending := r.pendingResultsLocked(sess)
		if len(pending) == 0 {
			rec.State = store.TurnCanceled
			rec.EndedAt = now
			t.rec = rec
			if _, err := r.appendCommitLocked(sess, store.Commit{Turn: &rec}); err != nil {
				log.Printf("warning: cancel empty queued continuation %s on session %s: %v", rec.ID, sess.meta.ID, err)
				r.notifyChangedLocked()
				return
			}
			r.notifyChangedLocked()
			r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: t.view()})
			return
		}
		messages, consumed = resultInputs(pending, now)
	default:
		rec.State = store.TurnFailed
		rec.Error = "unsupported queued turn kind " + string(rec.Kind)
		rec.EndedAt = now
		t.rec = rec
		if _, err := r.appendCommitLocked(sess, store.Commit{Turn: &rec}); err != nil {
			log.Printf("warning: fail queued turn %s on session %s: %v", rec.ID, sess.meta.ID, err)
			r.notifyChangedLocked()
			return
		}
		r.notifyChangedLocked()
		r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: t.view()})
		return
	}
	commit := store.Commit{Turn: &rec, Messages: messages, Consumed: consumed}
	normalized, err := r.appendCommitLocked(sess, commit)
	if err != nil {
		log.Printf("warning: start queued turn %s on session %s: %v", rec.ID, sess.meta.ID, err)
		failed := rec
		failed.State = store.TurnFailed
		failed.Error = err.Error()
		failed.EndedAt = now
		t.rec = failed
		if _, appendErr := r.appendCommitLocked(sess, store.Commit{Turn: &failed}); appendErr != nil {
			log.Printf("warning: persist failed start turn %s on session %s: %v", failed.ID, sess.meta.ID, appendErr)
			r.notifyChangedLocked()
			return
		}
		r.notifyChangedLocked()
		r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: t.view()})
		return
	}
	r.childActive++
	t.usesSlot = true
	ctx, cancel := context.WithCancel(r.bgCtx)
	t.cancel = func() { cancel() }
	sess.active = t
	r.notifyChangedLocked()
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: t.view(), Messages: slices.Clone(normalized.Messages)})
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		if err := r.executeAgentTurn(ctx, sess, t); err != nil {
			log.Printf("warning: turn %s on session %s: %v", t.rec.ID, sess.meta.ID, err)
			return
		}
	}()
}
