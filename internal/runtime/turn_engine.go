package runtime

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

type turn struct {
	rec             store.TurnRecord
	err             error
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
	loaded      bool
	active      *turn
	deleting    bool
}

func (r *Runtime) lookupLocked(id string) (*session, error) {
	sess, ok := r.sessions[id]
	if !ok {
		return nil, sessionNotFound(id)
	}
	return sess, nil
}

func (r *Runtime) loadLocked(sess *session) error {
	if sess.loaded {
		return nil
	}
	ss, err := r.store.LoadSession(sess.meta.ID)
	if err != nil {
		return err
	}
	ss.Meta.Shell = normalizeSessionShell(ss.Meta.Shell)
	sess.meta = ss.Meta
	sess.entries = ss.Messages
	sess.compactions = ss.Compactions
	sess.consumed = make(map[store.ResultRef]struct{}, len(ss.Consumed))
	for _, ref := range ss.Consumed {
		sess.consumed[ref] = struct{}{}
	}
	sess.turns = make([]*turn, 0, len(ss.Turns))
	for _, rec := range ss.Turns {
		sess.turns = append(sess.turns, &turn{rec: rec})
	}
	sess.loaded = true
	return nil
}

func (r *Runtime) lookupLoadedLocked(id string) (*session, error) {
	sess, err := r.lookupLocked(id)
	if err != nil {
		return nil, err
	}
	if err := r.loadLocked(sess); err != nil {
		return nil, err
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

func (r *Runtime) appendCommitLocked(sess *session, commit store.Commit) error {
	now := time.Now().UTC()
	if commit.Meta != nil && commit.Meta.ID == "" {
		commit.Meta.ID = sess.meta.ID
	}
	if len(commit.Messages) > 0 {
		for i := range commit.Messages {
			if commit.Messages[i].Timestamp.IsZero() {
				commit.Messages[i].Timestamp = now
			}
		}
	}
	if commit.Compaction != nil && commit.Compaction.Timestamp.IsZero() {
		commit.Compaction.Timestamp = now
	}
	if commit.Turn != nil {
		rec := *commit.Turn
		if rec.QueuedAt.IsZero() && rec.State == store.TurnQueued {
			rec.QueuedAt = now
		}
		if rec.StartedAt.IsZero() && rec.State == store.TurnRunning {
			rec.StartedAt = now
		}
		if rec.EndedAt.IsZero() && rec.State.Terminal() {
			rec.EndedAt = now
		}
		commit.Turn = &rec
	}
	if err := r.store.AppendCommit(sess.meta.ID, commit); err != nil {
		return err
	}
	if commit.Meta != nil {
		sess.meta = *commit.Meta
	}
	if commit.Turn != nil {
		rec := *commit.Turn
		if t := findTurn(sess, rec.ID); t != nil {
			t.rec = rec
		} else {
			sess.turns = append(sess.turns, &turn{rec: rec})
		}
	}
	if len(commit.Messages) > 0 {
		sess.entries = append(sess.entries, commit.Messages...)
		lastTS := commit.Messages[len(commit.Messages)-1].Timestamp
		if lastTS.After(sess.meta.UpdatedAt) {
			sess.meta.UpdatedAt = lastTS
		}
	}
	if commit.Compaction != nil {
		cp := *commit.Compaction
		sess.compactions = append(sess.compactions, cp)
		if cp.Timestamp.After(sess.meta.UpdatedAt) {
			sess.meta.UpdatedAt = cp.Timestamp
		}
	}
	if len(commit.Consumed) > 0 {
		if sess.consumed == nil {
			sess.consumed = make(map[store.ResultRef]struct{})
		}
		for _, ref := range commit.Consumed {
			sess.consumed[ref] = struct{}{}
		}
	}
	return nil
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
	messages := slices.Clone(sess.entries)
	if messages == nil {
		messages = []store.MessageEntry{}
	}
	compactions := slices.Clone(sess.compactions)
	if compactions == nil {
		compactions = []store.CompactionEntry{}
	}
	detail := SessionDetail{
		ID:                   sess.meta.ID,
		Title:                sess.meta.Title,
		Workdir:              sess.meta.Workdir,
		Model:                sess.meta.Model,
		Shell:                normalizeSessionShell(sess.meta.Shell),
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
		detail.ActiveTurn = sess.active.view()
	}
	for _, t := range sess.turns {
		if t.rec.State == store.TurnQueued {
			detail.QueuedTurns = append(detail.QueuedTurns, *t.view())
		}
	}
	if last := lastTerminalTurn(sess); last != nil {
		detail.LastTurn = last.view()
	}
	return detail
}

func (r *Runtime) SubscribeSession(id string) (*SessionSubscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, subagentsUnavailableError()
	}
	sess, err := r.lookupLoadedLocked(id)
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
	if err := r.appendCommitLocked(sess, commit); err != nil {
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
	ctx, cancel := context.WithCancel(r.bgCtx)
	t.cancel = cancel
	sess.active = t
	r.notifyChangedLocked()
	ev := SessionEvent{Type: "turn", Turn: t.view(), Messages: slices.Clone(commit.Messages)}
	r.publishLocked(sess.meta.ID, ev)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		if err := r.executeTurn(ctx, sess, t); err != nil {
			log.Printf("warning: turn %s on session %s: %v", t.rec.ID, sess.meta.ID, err)
			return
		}
	}()
	return nil
}

func (r *Runtime) executeTurn(ctx context.Context, sess *session, t *turn) error {
	if t.rec.Kind == store.TurnCompact {
		return r.executeCompactTurn(ctx, sess, t)
	}
	return r.executeAgentTurn(ctx, sess, t)
}

func unansweredToolCalls(entries []store.MessageEntry) []llm.ToolCall {
	lastAssistant := -1
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Role == llm.RoleAssistant {
			lastAssistant = i
			break
		}
	}
	if lastAssistant < 0 || len(entries[lastAssistant].ToolCalls) == 0 {
		return nil
	}
	answered := make(map[string]bool)
	for i := lastAssistant + 1; i < len(entries); i++ {
		if entries[i].Role == llm.RoleTool && entries[i].ToolCallID != "" {
			answered[entries[i].ToolCallID] = true
		}
	}
	var missing []llm.ToolCall
	for _, call := range entries[lastAssistant].ToolCalls {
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

func (r *Runtime) finishTurnLocked(sess *session, t *turn, state store.TurnState, resultEntry int, errText string) error {
	now := time.Now().UTC()
	if sess.deleting || (r.closed && !t.cancelRequested) {
		if t.cancel != nil {
			t.cancel()
		}
		t.cancel = nil
		sess.active = nil
		if t.usesSlot {
			r.childActive--
		}
		r.notifyChangedLocked()
		return nil
	}
	if t.cancelRequested && state != store.TurnCanceled {
		state = store.TurnCanceled
		resultEntry = 0
		errText = "canceled"
		if t.err == nil {
			t.err = fmt.Errorf("run agent: %w", context.Canceled)
		}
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
	persistErr := r.appendTerminalCommitLocked(sess, rec.ID, commit)
	if t.cancel != nil {
		t.cancel()
	}
	t.cancel = nil
	sess.active = nil
	if t.usesSlot {
		r.childActive--
	}
	if persistErr != nil {
		tView := t.view()
		tView.State = string(rec.State)
		tView.Error = errText
		if t.err != nil && tView.Error == "" {
			tView.Error = t.err.Error()
		}
		r.publishLocked(sess.meta.ID, SessionEvent{Type: "turn", Turn: tView})
		r.notifyChangedLocked()
		return persistErr
	}
	if len(synthetic) > 0 {
		r.publishLocked(sess.meta.ID, SessionEvent{Type: "records", Messages: slices.Clone(synthetic)})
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
	return nil
}

func (r *Runtime) appendTerminalCommitLocked(sess *session, turnID string, commit store.Commit) error {
	if err := r.appendCommitLocked(sess, commit); err != nil {
		log.Printf("warning: persist terminal turn %s on session %s: %v", turnID, sess.meta.ID, err)
		return err
	}
	return nil
}

func unansweredToolContentForState(state store.TurnState, errText string) string {
	switch state {
	case store.TurnCanceled:
		return cancelledToolResult
	case store.TurnInterrupted:
		return interruptedSubagentMessage
	default:
		if strings.TrimSpace(errText) != "" {
			return "[not run: " + errText + "]"
		}
		return "[not run]"
	}
}

const cancelledToolResult = "[cancelled before it ran]"

var _ = fmt.Sprintf
