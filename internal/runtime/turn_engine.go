package runtime

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"goru/internal/llm"
	"goru/internal/record"
	"goru/internal/store"
	"goru/internal/tool"
)

type turn struct {
	rec             store.TurnRecord
	instructions    string
	cancel          context.CancelFunc
	cancelRequested bool
	step            int
	maxSteps        int
	activity        string
	latest          string
	inFlight        *tool.SubagentToolInFlight
	trace           []tool.SubagentTraceEntry
	usesSlot        bool
}

type session struct {
	meta        store.SessionMeta
	entries     []store.MessageEntry
	compactions []store.CompactionEntry
	turns       []*turn
	consumed    map[store.ResultRef]struct{}
	active      *turn
	deleting    bool
}

func sessionFromStored(ss *store.StoredSession) *session {
	meta := ss.Meta
	entries := slices.Clone(ss.Messages)
	if entries == nil {
		entries = []store.MessageEntry{}
	}
	compactions := slices.Clone(ss.Compactions)
	if compactions == nil {
		compactions = []store.CompactionEntry{}
	}
	consumed := make(map[store.ResultRef]struct{}, len(ss.Consumed))
	for _, ref := range ss.Consumed {
		consumed[ref] = struct{}{}
	}
	turns := make([]*turn, 0, len(ss.Turns))
	for _, rec := range ss.Turns {
		turns = append(turns, &turn{rec: rec})
	}
	return &session{
		meta:        meta,
		entries:     entries,
		compactions: compactions,
		turns:       turns,
		consumed:    consumed,
	}
}

func (r *Runtime) lookupLocked(id string) (*session, error) {
	sess, ok := r.sessions[id]
	if !ok {
		return nil, sessionNotFound(id)
	}
	return sess, nil
}

func findTurn(sess *session, id string) *turn {
	for _, t := range sess.turns {
		if t.rec.ID == id {
			return t
		}
	}
	return nil
}

func (r *Runtime) sessionRunSnapshot(sess *session) (store.SessionMeta, []store.MessageEntry, []store.CompactionEntry, store.Config, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	meta := sess.meta
	entries := slices.Clone(sess.entries)
	compactions := slices.Clone(sess.compactions)
	cfg, gen := r.config.CurrentWithGeneration()
	return meta, entries, compactions, cfg, gen
}

func (r *Runtime) appendCommitLocked(sess *session, commit store.Commit) (store.Commit, error) {
	cfg, _ := r.config.CurrentWithGeneration()
	commit = r.redactCommit(cfg, commit)
	normalized, err := r.store.AppendCommit(sess.meta.ID, commit)
	if err != nil {
		return store.Commit{}, err
	}
	if normalized.Turn != nil {
		rec := *normalized.Turn
		if t := findTurn(sess, rec.ID); t != nil {
			t.rec = rec
		} else {
			sess.turns = append(sess.turns, &turn{rec: rec})
		}
	}
	if len(normalized.Messages) > 0 {
		sess.entries = append(sess.entries, normalized.Messages...)
	}
	if normalized.Compaction != nil {
		cp := *normalized.Compaction
		sess.compactions = append(sess.compactions, cp)
	}
	if len(normalized.Consumed) > 0 {
		if sess.consumed == nil {
			sess.consumed = make(map[store.ResultRef]struct{})
		}
		for _, ref := range normalized.Consumed {
			sess.consumed[ref] = struct{}{}
		}
	}
	store.ApplyCommitMeta(&sess.meta, normalized)
	return normalized, nil
}

func (r *Runtime) sessionStatusLocked(sess *session) string {
	if sess.active != nil {
		return string(tool.SubagentRunning)
	}
	if hasQueuedTurn(sess) {
		return string(tool.SubagentQueued)
	}
	return string(tool.SubagentIdle)
}

func hasQueuedTurn(sess *session) bool {
	for _, t := range sess.turns {
		if t.rec.State == store.TurnQueued {
			return true
		}
	}
	return false
}

func firstQueuedTurn(sess *session) *turn {
	for _, t := range sess.turns {
		if t.rec.State == store.TurnQueued {
			return t
		}
	}
	return nil
}

func countQueuedTurns(sess *session) int {
	n := 0
	for _, t := range sess.turns {
		if t.rec.State == store.TurnQueued {
			n++
		}
	}
	return n
}

func (r *Runtime) sessionDetailLocked(sess *session, cfg store.Config) SessionDetail {
	key := strings.TrimSpace(sess.meta.Model)
	if key == "" {
		key = strings.TrimSpace(cfg.Agent.DefaultModel)
	}
	ctxWindow, isDefault := r.catalog.contextWindow(cfg, key)
	messages := make([]store.MessageEntry, 0, len(sess.entries))
	for _, entry := range sess.entries {
		messages = append(messages, r.redactMessageEntry(cfg, entry))
	}
	compactions := make([]store.CompactionEntry, 0, len(sess.compactions))
	for _, cp := range sess.compactions {
		compactions = append(compactions, r.redactCompactionEntry(cfg, cp))
	}
	detail := SessionDetail{
		ID:                   sess.meta.ID,
		Title:                r.redactRunText(cfg, "", sess.meta.Title),
		Workdir:              sess.meta.Workdir,
		Model:                sess.meta.Model,
		Shell:                sess.meta.Shell,
		ParentID:             sess.meta.ParentID,
		Agent:                sess.meta.Agent,
		Status:               r.sessionStatusLocked(sess),
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
		CreatedAt:            sess.meta.CreatedAt,
		UpdatedAt:            sess.meta.UpdatedAt,
		Messages:             messages,
		Compactions:          compactions,
	}
	if sess.active != nil {
		detail.ActiveTurn = r.redactTurnView(cfg, sess.active.view())
	}
	for _, t := range sess.turns {
		if t.rec.State == store.TurnQueued {
			detail.QueuedTurns = append(detail.QueuedTurns, *r.redactTurnView(cfg, t.view()))
		}
	}
	if last := lastTerminalTurn(sess); last != nil {
		detail.LastTurn = r.redactTurnView(cfg, last.view())
	}
	return detail
}

func (r *Runtime) SubscribeSession(id string) (*SessionSubscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, subagentsUnavailableError()
	}
	sess, err := r.lookupLocked(id)
	if err != nil {
		return nil, err
	}
	cfg, _ := r.config.CurrentWithGeneration()
	snapshot := r.sessionDetailLocked(sess, cfg)
	sub := &subscription{sessionID: id, events: make(chan SessionEvent, 256)}
	if r.subs[id] == nil {
		r.subs[id] = make(map[*subscription]struct{})
	}
	r.subs[id][sub] = struct{}{}
	return &SessionSubscription{
		Snapshot: snapshot,
		EventsCh: sub.events,
		OnClose: func() {
			r.mu.Lock()
			r.detachSubscriptionLocked(sub)
			r.mu.Unlock()
		},
	}, nil
}

func (r *Runtime) runnableQueueLocked() []*turn {
	type item struct {
		sess *session
		t    *turn
	}
	var items []item
	for _, sess := range r.sessions {
		if sess.deleting || sess.meta.ParentID == "" || sess.active != nil {
			continue
		}
		t := firstQueuedTurn(sess)
		if t == nil {
			continue
		}
		items = append(items, item{sess: sess, t: t})
	}
	slices.SortFunc(items, func(a, b item) int {
		if c := a.t.rec.QueuedAt.Compare(b.t.rec.QueuedAt); c != 0 {
			return c
		}
		return strings.Compare(a.sess.meta.ID, b.sess.meta.ID)
	})
	out := make([]*turn, len(items))
	for i, it := range items {
		out[i] = it.t
	}
	return out
}

func (r *Runtime) findSessionForTurnLocked(t *turn) *session {
	for _, sess := range r.sessions {
		for _, candidate := range sess.turns {
			if candidate == t {
				return sess
			}
		}
	}
	return nil
}

func (r *Runtime) queuedChildCountLocked() int {
	return len(r.runnableQueueLocked())
}

func (r *Runtime) wakeDispatcherLocked() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Runtime) startTurnLocked(sess *session, t *turn, commit store.Commit) error {
	added := false
	if findTurn(sess, t.rec.ID) == nil {
		sess.turns = append(sess.turns, t)
		added = true
	}
	normalized, err := r.appendCommitLocked(sess, commit)
	if err != nil {
		if added {
			for i := len(sess.turns) - 1; i >= 0; i-- {
				if sess.turns[i] == t {
					sess.turns = append(sess.turns[:i], sess.turns[i+1:]...)
					break
				}
			}
		}
		return err
	}
	r.activateTurnLocked(sess, t, normalized)
	return nil
}

func (r *Runtime) activateTurnLocked(sess *session, t *turn, normalized store.Commit) {
	ctx, cancel := context.WithCancel(r.bgCtx)
	t.cancel = func() { cancel() }
	sess.active = t
	r.notifyChangedLocked()
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: t.view(), Messages: slices.Clone(normalized.Messages)})
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		if err := r.executeTurn(ctx, sess, t); err != nil {
			log.Printf("warning: turn %s on session %s: %v", t.rec.ID, sess.meta.ID, err)
			return
		}
	}()
}

func (r *Runtime) executeTurn(ctx context.Context, sess *session, t *turn) error {
	if t.rec.Kind == store.TurnCompact {
		return r.executeCompactTurn(ctx, sess, t)
	}
	return r.executeAgentTurn(ctx, sess, t)
}

func unansweredToolCalls(entries []store.MessageEntry) []llm.ToolCall {
	lastCalls := -1
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Role == llm.RoleAssistant && len(entries[i].ToolCalls) > 0 {
			lastCalls = i
			break
		}
	}
	if lastCalls < 0 {
		return nil
	}
	answered := make(map[string]bool)
	for i := lastCalls + 1; i < len(entries); i++ {
		if entries[i].Role != llm.RoleTool {
			return nil
		}
		if entries[i].ToolCallID != "" {
			answered[entries[i].ToolCallID] = true
		}
	}
	var missing []llm.ToolCall
	for _, call := range entries[lastCalls].ToolCalls {
		if !answered[call.ID] {
			missing = append(missing, call)
		}
	}
	return missing
}

func syntheticToolEntry(call llm.ToolCall, content string, now time.Time) store.MessageEntry {
	return store.MessageEntry{
		Message: llm.Message{
			Role:       llm.RoleTool,
			ToolCallID: call.ID,
			ToolName:   call.Name,
			Content:    content,
		},
		IsError:   true,
		Timestamp: now,
	}
}

func (r *Runtime) finishTurn(sess *session, t *turn, state store.TurnState, resultEntry int, errText string) error {
	r.mu.Lock()
	cancel, persistErr := r.finishTurnLocked(sess, t, state, resultEntry, errText)
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return persistErr
}

func (r *Runtime) finishTurnLocked(sess *session, t *turn, state store.TurnState, resultEntry int, errText string) (context.CancelFunc, error) {
	now := time.Now().UTC()
	if sess.deleting || (r.closed && !t.cancelRequested) {
		cancel := t.cancel
		t.cancel = nil
		sess.active = nil
		if t.usesSlot {
			r.childActive--
		}
		r.notifyChangedLocked()
		return cancel, nil
	}
	if t.cancelRequested && state != store.TurnCanceled {
		state = store.TurnCanceled
		resultEntry = 0
		errText = "canceled"
	}
	var synthetic []store.MessageEntry
	if state == store.TurnCanceled || state == store.TurnFailed || state == store.TurnInterrupted {
		content := unansweredToolContentForState(state, errText)
		for _, call := range unansweredToolCalls(sess.entries) {
			synthetic = append(synthetic, syntheticToolEntry(call, content, now))
		}
	}
	rec := t.rec
	rec.State = state
	rec.EndedAt = now
	rec.Error = errText
	if state == store.TurnCompleted {
		rec.ResultEntry = resultEntry
	}
	commit := store.Commit{Turn: &rec}
	if len(synthetic) > 0 {
		commit.Messages = synthetic
	}
	normalized, persistErr := r.appendCommitLocked(sess, commit)
	if persistErr != nil {
		log.Printf("warning: persist terminal turn %s on session %s: %v", rec.ID, sess.meta.ID, persistErr)
	}
	cancel := t.cancel
	t.cancel = nil
	sess.active = nil
	if t.usesSlot {
		r.childActive--
	}
	if persistErr != nil {
		t.rec = rec
	} else if len(synthetic) > 0 {
		r.publishLocked(sess.meta.ID, SessionEvent{Type: "records", Messages: slices.Clone(normalized.Messages)})
	}
	tView := t.view()
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: tView})
	r.notifyChangedLocked()
	if state != store.TurnCanceled {
		r.pumpParentLocked(sess.meta.ID)
		if sess.meta.ParentID != "" && r.childQuiescentLocked(sess) {
			r.pumpParentLocked(sess.meta.ParentID)
		}
	}
	if t.usesSlot {
		r.startReadyChildTurnsLocked()
	}
	return cancel, persistErr
}

func unansweredToolContentForState(state store.TurnState, errText string) string {
	switch state {
	case store.TurnCanceled:
		return record.ClosedToolContent(true, "")
	case store.TurnInterrupted:
		return record.ClosedToolContent(false, interruptedSubagentMessage)
	default:
		return record.ClosedToolContent(false, errText)
	}
}
