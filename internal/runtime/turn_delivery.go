package runtime

import (
	"context"
	"fmt"
	"log"
	"slices"
	"time"

	"goru/internal/store"
)

func (r *Runtime) pumpParentLocked(parentID string) {
	if r.closed {
		return
	}
	sess, ok := r.sessions[parentID]
	if !ok || sess.deleting {
		return
	}
	if err := r.loadLocked(sess); err != nil {
		log.Printf("warning: load session %s for continuation: %v", parentID, err)
		return
	}
	if sess.active != nil || hasQueuedTurn(sess) {
		return
	}
	pending := r.pendingResultsLocked(sess)
	if len(pending) == 0 {
		return
	}
	now := time.Now().UTC()
	if sess.meta.ParentID != "" {
		rec := store.TurnRecord{ID: newTurnID(), Kind: store.TurnContinue, State: store.TurnQueued, QueuedAt: now}
		if err := r.appendCommitLocked(sess, store.Commit{Turn: &rec}); err != nil {
			log.Printf("warning: enqueue continuation for session %s: %v", parentID, err)
			return
		}
		t := findTurn(sess, rec.ID)
		if t == nil {
			return
		}
		r.notifyChangedLocked()
		r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: t.view()})
		r.wakeDispatcherLocked()
		return
	}
	entries, refs := resultInputs(pending, now)
	rec := store.TurnRecord{ID: newTurnID(), Kind: store.TurnContinue, State: store.TurnRunning}
	t := &turn{rec: rec}
	if err := r.startTurnLocked(sess, t, store.Commit{Turn: &rec, Messages: entries, Consumed: refs}); err != nil {
		log.Printf("warning: start continuation for session %s: %v", parentID, err)
		return
	}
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

func (r *Runtime) cancelQueuedTurnsLocked(sess *session) error {
	var firstErr error
	now := time.Now().UTC()
	for _, t := range sess.turns {
		if t.rec.State != store.TurnQueued {
			continue
		}
		rec := t.rec
		rec.State = store.TurnCanceled
		rec.Input = ""
		rec.EndedAt = now
		if err := r.appendCommitLocked(sess, store.Commit{Turn: &rec}); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("cancel queued turn %s on session %s: %w", rec.ID, sess.meta.ID, err)
			}
			return firstErr
		}
		r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: t.view()})
	}
	return firstErr
}

func terminalResultState(state store.TurnState) bool {
	return state == store.TurnCompleted || state == store.TurnFailed || state == store.TurnInterrupted
}

func (r *Runtime) cancelSessionLocked(sess *session, cascade bool) (bool, context.CancelFunc, error) {
	nodes := []*session{sess}
	if cascade {
		nodes = r.sessionTreeLocked(sess.meta.ID)
	}
	for _, node := range nodes {
		if !node.loaded {
			if err := r.loadLocked(node); err != nil {
				return false, nil, err
			}
		}
	}
	any := sess.active != nil || hasQueuedTurn(sess)

	consumedByParent := make(map[string]map[store.ResultRef]struct{})
	addRef := func(parentID, childID, turnID string) {
		if parentID == "" {
			return
		}
		if consumedByParent[parentID] == nil {
			consumedByParent[parentID] = make(map[store.ResultRef]struct{})
		}
		consumedByParent[parentID][store.ResultRef{ChildID: childID, TurnID: turnID}] = struct{}{}
	}
	for _, node := range nodes {
		for _, child := range r.directChildrenLocked(node.meta.ID) {
			if err := r.loadLocked(child); err != nil {
				return false, nil, err
			}
			for _, t := range child.turns {
				if terminalResultState(t.rec.State) {
					addRef(node.meta.ID, child.meta.ID, t.rec.ID)
				}
			}
		}
		if node.meta.ParentID != "" {
			for _, t := range node.turns {
				if terminalResultState(t.rec.State) {
					addRef(node.meta.ParentID, node.meta.ID, t.rec.ID)
				}
			}
		}
	}
	var firstErr error
	parentIDs := make([]string, 0, len(consumedByParent))
	for parentID := range consumedByParent {
		parentIDs = append(parentIDs, parentID)
	}
	slices.Sort(parentIDs)
	for _, parentID := range parentIDs {
		parent, ok := r.sessions[parentID]
		if !ok || parent.deleting {
			continue
		}
		if !parent.loaded {
			if err := r.loadLocked(parent); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("load parent session %s: %w", parentID, err)
				continue
			}
		}
		var refs []store.ResultRef
		for ref := range consumedByParent[parentID] {
			if _, done := parent.consumed[ref]; done {
				continue
			}
			refs = append(refs, ref)
		}
		if len(refs) == 0 {
			continue
		}
		if err := r.appendCommitLocked(parent, store.Commit{Consumed: refs}); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("dismiss pending results for session %s: %w", parentID, err)
		}
	}
	for _, node := range nodes {
		if err := r.cancelQueuedTurnsLocked(node); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	var cancels []context.CancelFunc
	for _, node := range nodes {
		if node.active != nil {
			node.active.cancelRequested = true
			if node.active.cancel != nil {
				cancels = append(cancels, node.active.cancel)
			}
		}
	}
	r.notifyChangedLocked()
	if len(cancels) == 0 {
		return any, nil, firstErr
	}
	for _, cancel := range cancels[1:] {
		cancel()
	}
	return any, cancels[0], firstErr
}
