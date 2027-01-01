package runtime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"goru/internal/agent"
	"goru/internal/record"
	"goru/internal/store"
	"goru/internal/tool"
)

type run struct {
	id              string
	kind            string
	cancel          context.CancelFunc
	cancelRequested bool
	terminalSeq     int
	step            int
	maxSteps        int
	activity        string
	latest          string
	inFlight        *tool.SubagentToolInFlight
	trace           []tool.SubagentTraceEntry
	startedAt       time.Time
	instructions    string

	initialRecordCount int
	virtualNextSeq     int
	seqMap             map[int]int
}

type mailboxKind int

const (
	mailboxUser mailboxKind = iota
	mailboxCompact
	mailboxChildResult
)

type mailboxItem struct {
	kind       mailboxKind
	id         string
	text       string
	arrivalSeq uint64
	childID    string
	resultSeq  int
}

type session struct {
	meta     store.SessionMeta
	records  []record.Record
	active   *run
	mailbox  []mailboxItem
	deleting bool
}

const (
	outcomeCompleted = iota
	outcomeFailed
	outcomeCanceled
)

func (r *Runtime) nextArrivalSeqLocked() uint64 {
	r.nextInputSeq++
	return r.nextInputSeq
}

func (r *Runtime) sessionDetailLocked(sess *session, cfg store.Config) SessionDetail {
	key := strings.TrimSpace(sess.meta.Model)
	if key == "" {
		key = strings.TrimSpace(cfg.Agent.DefaultModel)
	}
	ctxWindow, isDefault := r.catalog.contextWindow(cfg, key)
	records := make([]record.Record, 0, len(sess.records))
	for _, rec := range sess.records {
		records = append(records, r.redactRecord(cfg, rec))
	}
	detail := SessionDetail{
		ID:                   sess.meta.ID,
		Title:                r.sessionTitleLocked(cfg, sess),
		Workdir:              sess.meta.Workdir,
		Model:                sess.meta.Model,
		Shell:                sess.meta.Shell,
		ParentID:             sess.meta.ParentID,
		Agent:                sess.meta.Agent,
		Status:               sessionStatus(sess),
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
		CreatedAt:            sess.meta.CreatedAt,
		UpdatedAt:            sess.meta.UpdatedAt,
		Records:              records,
		QueuedInputs:         r.queuedInputsLocked(cfg, sess),
	}
	if sess.active != nil {
		detail.ActiveRun = r.redactRunView(cfg, sess.active.view())
	}
	return detail
}

func (r *Runtime) queuedInputsLocked(cfg store.Config, sess *session) []QueuedInput {
	out := make([]QueuedInput, 0)
	for _, item := range sess.mailbox {
		switch item.kind {
		case mailboxChildResult:
			continue
		case mailboxUser:
			out = append(out, QueuedInput{
				ID:   item.id,
				Kind: InputKindChat,
				Text: r.redactRunText(cfg, "", item.text),
				Seq:  item.arrivalSeq,
			})
		case mailboxCompact:
			out = append(out, QueuedInput{
				ID:   item.id,
				Kind: InputKindCompact,
				Text: r.redactRunText(cfg, "", item.text),
				Seq:  item.arrivalSeq,
			})
		}
	}
	return out
}

func (r *Runtime) publishMailboxLocked(sess *session) {
	cfg, _ := r.config.CurrentWithGeneration()
	queue := r.queuedInputsLocked(cfg, sess)
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "mailbox", QueuedInputs: &queue})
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

func (r *Runtime) appendRecordLocked(sess *session, rec record.Record) (record.Record, int, error) {
	cfg, _ := r.config.CurrentWithGeneration()
	rec = r.redactRecord(cfg, rec)
	normalized, seq, err := r.store.AppendRecord(sess.meta.ID, rec)
	if err != nil {
		return record.Record{}, 0, err
	}
	if seq != len(sess.records) {
		return record.Record{}, 0, fmt.Errorf("append record seq %d, expected %d", seq, len(sess.records))
	}
	sess.records = append(sess.records, normalized)
	if normalized.Kind == record.KindMeta && normalized.Meta != nil {
		next := metaFromRecordPayload(*normalized.Meta)
		next.UpdatedAt = normalized.TS
		sess.meta = next
	} else {
		sess.meta.UpdatedAt = normalized.TS
	}
	recCopy := normalized
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "record", Record: &recCopy})
	return normalized, seq, nil
}

func (r *Runtime) startNextLocked(sess *session) error {
	for sess.active == nil && !sess.deleting && !r.closed {
		if len(sess.mailbox) == 0 {
			return nil
		}
		item := sess.mailbox[0]
		sess.mailbox = sess.mailbox[1:]
		switch item.kind {
		case mailboxUser:
			r.publishMailboxLocked(sess)
			if _, _, err := r.appendRecordLocked(sess, userRecord(item.text, time.Now().UTC())); err != nil {
				return err
			}
			kind := RunKindChat
			if sess.meta.ParentID != "" || sess.meta.Agent != "" {
				kind = RunKindChild
			}
			if err := r.startAgentRunLocked(sess, kind, ""); err != nil {
				return err
			}
		case mailboxCompact:
			r.publishMailboxLocked(sess)
			if _, _, err := r.appendRecordLocked(sess, compactRequestRecord(item.text, time.Now().UTC())); err != nil {
				return err
			}
			if err := r.startCompactRunLocked(sess, item.text); err != nil {
				return err
			}
		case mailboxChildResult:
			delivered := deliveredResultKeys(sess.records)
			if _, ok := delivered[resultKey{childID: item.childID, resultSeq: item.resultSeq}]; ok {
				continue
			}
			child, ok := r.sessions[item.childID]
			if !ok || child.deleting {
				continue
			}
			result, ok := findDerivedResult(child, item.resultSeq)
			if !ok {
				continue
			}
			wake := autoWakeAllowed(sess.records)
			childAgent := child.meta.Agent
			childTitle := r.sessionTitleRaw(child)
			rec := record.Record{
				Kind: record.KindSystem,
				TS:   time.Now().UTC(),
				System: &record.System{
					Variant: record.SystemSubagentResult,
					Result: &record.SubagentResult{
						Child:     child.meta.ID,
						ResultSeq: result.ResultSeq,
						Agent:     childAgent,
						Title:     childTitle,
						Status:    result.Status,
						Content:   result.Content,
						Bytes:     len(result.Content),
					},
				},
			}
			if _, _, err := r.appendRecordLocked(sess, rec); err != nil {
				return err
			}
			if wake {
				if err := r.startAgentRunLocked(sess, RunKindWake, ""); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *Runtime) startAgentRunLocked(sess *session, kind, instructions string) error {
	if r.closed {
		return subagentsUnavailableError()
	}
	if sess.deleting || sess.active != nil {
		return fmt.Errorf("session %q is not idle", sess.meta.ID)
	}
	ctx, cancel := context.WithCancel(r.bgCtx)
	run := &run{
		id:           newRunID(),
		kind:         kind,
		cancel:       cancel,
		startedAt:    time.Now().UTC(),
		instructions: instructions,
	}
	sess.active = run
	cfg, _ := r.config.CurrentWithGeneration()
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "run", Run: r.redactRunView(cfg, run.view())})
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer cancel()
		if err := r.executeRun(ctx, sess, run); err != nil {
			log.Printf("warning: run %s on session %s: %v", run.id, sess.meta.ID, err)
			return
		}
	}()
	return nil
}

func (r *Runtime) startCompactRunLocked(sess *session, instructions string) error {
	if r.closed {
		return subagentsUnavailableError()
	}
	if sess.deleting || sess.active != nil {
		return fmt.Errorf("session %q is not idle", sess.meta.ID)
	}
	ctx, cancel := context.WithCancel(r.bgCtx)
	run := &run{
		id:           newRunID(),
		kind:         RunKindCompact,
		cancel:       cancel,
		startedAt:    time.Now().UTC(),
		instructions: instructions,
	}
	sess.active = run
	cfg, _ := r.config.CurrentWithGeneration()
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "run", Run: r.redactRunView(cfg, run.view())})
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer cancel()
		if err := r.executeRun(ctx, sess, run); err != nil {
			log.Printf("warning: run %s on session %s: %v", run.id, sess.meta.ID, err)
			return
		}
	}()
	return nil
}

func (r *Runtime) executeRun(ctx context.Context, sess *session, run *run) error {
	if run.kind == RunKindCompact {
		return r.executeCompactRun(ctx, sess, run)
	}
	return r.executeAgentRun(ctx, sess, run)
}

func (r *Runtime) runCancelRequested(sess *session, run *run) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sess.active == run && run.cancelRequested
}

func (r *Runtime) snapshotAgentRun(sess *session, run *run) (store.SessionMeta, []record.Record, store.Config, uint64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess.active != run {
		return store.SessionMeta{}, nil, store.Config{}, 0, false
	}
	meta := sess.meta
	records := slices.Clone(sess.records)
	run.initialRecordCount = len(records)
	run.virtualNextSeq = len(records)
	run.seqMap = nil
	cfg, gen := r.config.CurrentWithGeneration()
	return meta, records, cfg, gen, true
}

func (r *Runtime) executeAgentRun(ctx context.Context, sess *session, run *run) error {
	meta, records, cfg, gen, ok := r.snapshotAgentRun(sess, run)
	if !ok {
		return nil
	}
	req, modelKey, err := r.buildRequestForMeta(ctx, cfg, gen, meta, records)
	if err != nil {
		if ctx.Err() != nil || r.runCancelRequested(sess, run) {
			return r.finishRun(sess, run, outcomeCanceled, "canceled")
		}
		redacted := r.redactRunError(cfg, modelKey, err)
		return r.finishRun(sess, run, outcomeFailed, fmt.Sprintf("build request: %v", redacted))
	}
	req.OnModel = func(rec record.Record) (int, error) {
		return r.persistAgentRecord(sess, run, rec, recordCallbackModel)
	}
	req.OnTool = func(rec record.Record) (int, error) {
		return r.persistAgentRecord(sess, run, rec, recordCallbackTool)
	}
	req.OnCompaction = func(rec record.Record) (int, error) {
		return r.persistAgentRecord(sess, run, rec, recordCallbackCompaction)
	}
	_, runErr := r.agent.Run(ctx, req, func(ev agent.Event) {
		r.handleRunEvent(sess, run, cfg, modelKey, ev)
	})
	if runErr != nil {
		if ctx.Err() != nil || r.runCancelRequested(sess, run) {
			return r.finishRun(sess, run, outcomeCanceled, "canceled")
		}
		redacted := r.redactRunError(cfg, modelKey, runErr)
		return r.finishRun(sess, run, outcomeFailed, fmt.Sprintf("run agent: %v", redacted))
	}
	if r.runCancelRequested(sess, run) {
		return r.finishRun(sess, run, outcomeCanceled, "canceled")
	}
	return r.finishRun(sess, run, outcomeCompleted, "")
}

func (r *Runtime) executeCompactRun(ctx context.Context, sess *session, run *run) error {
	r.mu.Lock()
	if sess.active != run {
		r.mu.Unlock()
		return nil
	}
	meta := sess.meta
	records := slices.Clone(sess.records)
	cfg, gen := r.config.CurrentWithGeneration()
	r.mu.Unlock()

	sessionKey := strings.TrimSpace(meta.Model)
	rm, err := r.catalog.resolve(ctx, cfg, gen, sessionKey)
	if err != nil {
		if ctx.Err() != nil || r.runCancelRequested(sess, run) {
			return r.finishRun(sess, run, outcomeCanceled, "canceled")
		}
		return r.finishRun(sess, run, outcomeFailed, r.redactRunError(cfg, sessionKey, err).Error())
	}
	compactionModel, err := r.resolveCompactionModel(ctx, cfg, gen, rm)
	if err != nil {
		if ctx.Err() != nil || r.runCancelRequested(sess, run) {
			return r.finishRun(sess, run, outcomeCanceled, "canceled")
		}
		return r.finishRun(sess, run, outcomeFailed, r.redactRunError(cfg, rm.Key, err).Error())
	}
	request, err := r.newCompactRequest(meta.ID, cfg, compactionModel, records, agent.TriggerManual, run.instructions)
	if err != nil {
		return r.finishRun(sess, run, outcomeFailed, r.redactRunError(cfg, rm.Key, err).Error())
	}
	r.handleRunEvent(sess, run, cfg, rm.Key, agent.Event{Type: agent.EventCompactionStart, Trigger: agent.TriggerManual})
	res, err := agent.Compact(ctx, request)
	if err != nil {
		if ctx.Err() != nil || r.runCancelRequested(sess, run) {
			return r.finishRun(sess, run, outcomeCanceled, "canceled")
		}
		redacted := r.redactRunError(cfg, rm.Key, err)
		msg := redacted.Error()
		if !errors.Is(err, ErrNothingToCompact) {
			msg = "compaction failed: " + msg
		}
		return r.finishRun(sess, run, outcomeFailed, msg)
	}

	r.mu.Lock()
	if sess.deleting || sess.active != run {
		r.mu.Unlock()
		if sess.deleting {
			return r.finishRun(sess, run, outcomeCanceled, "canceled")
		}
		return nil
	}
	if run.cancelRequested {
		r.mu.Unlock()
		return r.finishRun(sess, run, outcomeCanceled, "canceled")
	}
	res = r.redactCompactionResult(cfg, res)
	snapshotLen := len(records)
	if res.FirstKept == snapshotLen && len(sess.records) != snapshotLen {
		res.FirstKept = len(sess.records)
	}
	if res.FirstKept < 0 || res.FirstKept > len(sess.records) {
		r.mu.Unlock()
		return r.finishRun(sess, run, outcomeFailed, fmt.Sprintf("compaction first_kept %d outside active window", res.FirstKept))
	}
	compactionRec := record.Record{Kind: record.KindCompaction, TS: time.Now().UTC(), Compaction: &res}
	_, seq, persistErr := r.appendRecordLocked(sess, compactionRec)
	if persistErr != nil {
		r.mu.Unlock()
		msg := fmt.Sprintf("compaction failed: persist compaction: %v", r.redactRunError(cfg, rm.Key, persistErr))
		return r.finishRun(sess, run, outcomeFailed, msg)
	}
	run.terminalSeq = seq
	r.mu.Unlock()

	resCopy := res
	r.handleRunEvent(sess, run, cfg, rm.Key, agent.Event{Type: agent.EventCompactionEnd, Trigger: agent.TriggerManual, Compaction: &resCopy})
	return r.finishRun(sess, run, outcomeCompleted, "")
}

func (r *Runtime) finishRun(sess *session, run *run, outcome int, errMsg string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.finishRunLocked(sess, run, outcome, errMsg)
}

func (r *Runtime) clearActiveRunLocked(sess *session, run *run) {
	if run != nil {
		run.cancel = nil
	}
	sess.active = nil
	r.publishLocked(sess.meta.ID, SessionEvent{Type: "run"})
}

func (r *Runtime) finishRunLocked(sess *session, run *run, outcome int, errMsg string) error {
	if sess.active != run {
		return nil
	}
	if sess.deleting {
		r.clearActiveRunLocked(sess, run)
		return nil
	}
	if r.closed && !run.cancelRequested {
		r.clearActiveRunLocked(sess, run)
		return nil
	}
	now := time.Now().UTC()
	var firstErr error
	canceled := outcome == outcomeCanceled || run.cancelRequested
	switch {
	case canceled:
		if run.terminalSeq > 0 {
			if _, _, err := r.appendRecordLocked(sess, systemMessageRecord(record.SystemCanceled, "canceled", now)); err != nil && firstErr == nil {
				firstErr = err
			}
		} else {
			if err := r.closeUnansweredToolsLocked(sess, record.ClosedToolContent(true, ""), now); err != nil && firstErr == nil {
				firstErr = err
			}
			_, seq, err := r.appendRecordLocked(sess, systemMessageRecord(record.SystemCanceled, "canceled", now))
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				run.terminalSeq = seq
			}
		}
	case outcome == outcomeCompleted:
		if run.terminalSeq == 0 {
			msg := strings.TrimSpace(errMsg)
			if msg == "" {
				msg = "run agent: missing final assistant message"
			}
			if err := r.closeUnansweredToolsLocked(sess, record.ClosedToolContent(false, msg), now); err != nil && firstErr == nil {
				firstErr = err
			}
			_, seq, err := r.appendRecordLocked(sess, systemMessageRecord(record.SystemError, msg, now))
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				run.terminalSeq = seq
			}
		}
	default:
		if run.terminalSeq == 0 {
			msg := strings.TrimSpace(errMsg)
			if msg == "" {
				msg = "run failed"
			}
			if err := r.closeUnansweredToolsLocked(sess, record.ClosedToolContent(false, msg), now); err != nil && firstErr == nil {
				firstErr = err
			}
			_, seq, err := r.appendRecordLocked(sess, systemMessageRecord(record.SystemError, msg, now))
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				run.terminalSeq = seq
			}
		}
	}
	r.clearActiveRunLocked(sess, run)
	if r.closed {
		return firstErr
	}
	if sess.meta.ParentID != "" {
		if parent, ok := r.sessions[sess.meta.ParentID]; ok && !parent.deleting {
			if err := r.deliverChildResultsLocked(parent); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	if err := r.deliverChildResultsLocked(sess); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := r.startNextLocked(sess); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (r *Runtime) closeUnansweredToolsLocked(sess *session, content string, ts time.Time) error {
	calls := unansweredToolCalls(sess.records)
	for _, call := range calls {
		rec := record.Record{
			Kind: record.KindTool,
			TS:   ts,
			Tool: &record.Tool{
				CallID:  call.ID,
				Name:    call.Name,
				Content: content,
				IsError: true,
			},
		}
		if _, _, err := r.appendRecordLocked(sess, rec); err != nil {
			return err
		}
	}
	return nil
}
