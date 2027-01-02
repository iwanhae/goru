package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"goru/core/record"
)

const (
	maxRepeatedToolCalls   = 5
	maxLiveToolOutputBytes = 1 << 20
	subscriberBuffer       = 256
	lastStepPrompt         = "You have reached the maximum step limit. Tools are disabled for this final step. Summarize what you completed, what remains, and what to do next."
)

var liveOutputPausedNote = fmt.Sprintf("\n[live output paused after %d MiB; tool_result carries the tail]", maxLiveToolOutputBytes>>20)

type activeRunState struct {
	id              string
	kind            string
	cancel          context.CancelFunc
	cancelRequested bool
	step            int
	maxSteps        int
	activity        string
	startedAt       time.Time
	instructions    string
	cfg             RunConfig
}

type mailboxItem struct {
	id           string
	kind         string
	inputKind    InputKind
	text         string
	instructions string
	arrivalSeq   uint64
	cfg          RunConfig
}

type subscriber struct {
	ch     chan Event
	closed bool
}

type Session struct {
	store Store

	mu           sync.Mutex
	records      []record.Record
	validator    *record.SequenceValidator
	active       *activeRunState
	mailbox      []mailboxItem
	subs         map[*subscriber]struct{}
	nextInputSeq uint64
	closed       bool
	bgCtx        context.Context
	bgCancel     context.CancelFunc
	closeOnce    sync.Once
	wg           sync.WaitGroup
}

func Open(ctx context.Context, store Store) (*Session, error) {
	if store == nil {
		return nil, errors.New("session: store is required")
	}
	loaded, err := store.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("session: load records: %w", err)
	}
	validator := record.NewSequenceValidator()
	records := make([]record.Record, 0, len(loaded))
	for i, rec := range loaded {
		if err := validator.Apply(rec); err != nil {
			return nil, fmt.Errorf("session: invalid record at seq %d: %w", i, err)
		}
		records = append(records, rec)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	s := &Session{
		store:     store,
		records:   records,
		validator: validator,
		subs:      make(map[*subscriber]struct{}),
		bgCtx:     bgCtx,
		bgCancel:  bgCancel,
	}
	if err := s.recover(ctx); err != nil {
		bgCancel()
		return nil, fmt.Errorf("session: recover: %w", err)
	}
	return s, nil
}

func (s *Session) recover(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	missing := unansweredToolCalls(s.records)
	if len(missing) > 0 {
		content := record.NotRunToolContent("interrupted by restart")
		for _, call := range missing {
			rec := record.Record{
				Kind: record.KindTool,
				TS:   time.Now().UTC(),
				Tool: &record.Tool{
					CallID:  call.ID,
					Name:    call.Name,
					Content: content,
					IsError: true,
				},
			}
			if _, err := s.commitWithContextLocked(ctx, rec, nil); err != nil {
				return err
			}
		}
	}
	if hasOpenRun(s.records) {
		rec := record.Record{
			Kind: record.KindSystem,
			TS:   time.Now().UTC(),
			System: &record.System{
				Variant: record.SystemInterrupted,
				Message: "run interrupted by restart",
			},
		}
		if _, err := s.commitWithContextLocked(ctx, rec, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		var cancel context.CancelFunc
		if s.active != nil {
			cancel = s.active.cancel
		}
		s.mailbox = nil
		for sub := range s.subs {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
		}
		clear(s.subs)
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		s.bgCancel()
		s.wg.Wait()
	})
}

func (s *Session) Records() []record.Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.records)
}

func (s *Session) Status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil {
		return StatusRunning
	}
	return StatusIdle
}

func (s *Session) ActiveRun() *ActiveRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeRunLocked()
}

func (s *Session) QueuedInputs() []QueuedInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queuedInputsLocked()
}

func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{
		Records:      slices.Clone(s.records),
		Status:       s.statusLocked(),
		ActiveRun:    s.activeRunLocked(),
		QueuedInputs: s.queuedInputsLocked(),
	}
}

func (s *Session) Subscribe() (*Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	sub := &subscriber{ch: make(chan Event, subscriberBuffer)}
	s.subs[sub] = struct{}{}
	snap := Snapshot{
		Records:      slices.Clone(s.records),
		Status:       s.statusLocked(),
		ActiveRun:    s.activeRunLocked(),
		QueuedInputs: s.queuedInputsLocked(),
	}
	return &Subscription{
		Snapshot: snap,
		Events:   sub.ch,
		Close: func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if _, ok := s.subs[sub]; ok {
				delete(s.subs, sub)
				if !sub.closed {
					sub.closed = true
					close(sub.ch)
				}
			}
		},
	}, nil
}

func (s *Session) Submit(ctx context.Context, input Input, cfg RunConfig) (AcceptedInput, error) {
	if strings.TrimSpace(input.Text) == "" {
		return AcceptedInput{}, ErrEmptyInput
	}
	kind := input.Kind
	if kind == "" {
		kind = InputUser
	}
	if err := validateRunConfig(cfg); err != nil {
		return AcceptedInput{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return AcceptedInput{}, ErrClosed
	}
	s.nextInputSeq++
	seq := s.nextInputSeq
	id := newID("in_")
	text := applyRedactor(cfg.Redact, input.Text)

	if s.active != nil {
		s.mailbox = append(s.mailbox, mailboxItem{
			id:         id,
			kind:       RunKindChat,
			inputKind:  kind,
			text:       text,
			arrivalSeq: seq,
			cfg:        cfg,
		})
		s.publishLocked(Event{Type: EventMailbox, QueuedInputs: s.queuedInputsLocked()})
		return AcceptedInput{
			ID:         id,
			Kind:       RunKindChat,
			Text:       text,
			ArrivalSeq: seq,
			State:      InputStateQueued,
		}, nil
	}

	rec := inputRecord(kind, text)
	if _, err := s.commitWithContextLocked(ctx, rec, cfg.Redact); err != nil {
		return AcceptedInput{}, err
	}
	s.startRunLocked(RunKindChat, "", cfg)
	return AcceptedInput{
		ID:         id,
		Kind:       RunKindChat,
		Text:       text,
		ArrivalSeq: seq,
		State:      InputStateRunning,
	}, nil
}

func (s *Session) Compact(ctx context.Context, instructions string, cfg RunConfig) (AcceptedInput, error) {
	if cfg.Provider == nil {
		return AcceptedInput{}, errors.New("session: provider is required")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return AcceptedInput{}, errors.New("session: model is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return AcceptedInput{}, ErrClosed
	}
	s.nextInputSeq++
	seq := s.nextInputSeq
	id := newID("in_")
	text := applyRedactor(cfg.Redact, strings.TrimSpace(instructions))

	if s.active != nil {
		s.mailbox = append(s.mailbox, mailboxItem{
			id:           id,
			kind:         RunKindCompact,
			text:         text,
			instructions: text,
			arrivalSeq:   seq,
			cfg:          cfg,
		})
		s.publishLocked(Event{Type: EventMailbox, QueuedInputs: s.queuedInputsLocked()})
		return AcceptedInput{
			ID:         id,
			Kind:       RunKindCompact,
			Text:       text,
			ArrivalSeq: seq,
			State:      InputStateQueued,
		}, nil
	}

	rec := record.Record{
		Kind: record.KindSystem,
		TS:   time.Now().UTC(),
		System: &record.System{
			Variant:      record.SystemCompactRequest,
			Instructions: text,
		},
	}
	if _, err := s.commitWithContextLocked(ctx, rec, cfg.Redact); err != nil {
		return AcceptedInput{}, err
	}
	s.startRunLocked(RunKindCompact, text, cfg)
	return AcceptedInput{
		ID:         id,
		Kind:       RunKindCompact,
		Text:       text,
		ArrivalSeq: seq,
		State:      InputStateRunning,
	}, nil
}

func (s *Session) Cancel() bool {
	s.mu.Lock()
	hadQueued := len(s.mailbox) > 0
	if hadQueued {
		s.mailbox = nil
		s.publishLocked(Event{Type: EventMailbox, QueuedInputs: []QueuedInput{}})
	}
	var cancel context.CancelFunc
	hadActive := s.active != nil
	if s.active != nil {
		s.active.cancelRequested = true
		cancel = s.active.cancel
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return hadActive || hadQueued
}

func (s *Session) statusLocked() string {
	if s.active != nil {
		return StatusRunning
	}
	return StatusIdle
}

func (s *Session) activeRunLocked() *ActiveRun {
	if s.active == nil {
		return nil
	}
	return &ActiveRun{
		ID:        s.active.id,
		Kind:      s.active.kind,
		Step:      s.active.step,
		MaxSteps:  s.active.maxSteps,
		Activity:  s.active.activity,
		StartedAt: s.active.startedAt,
	}
}

func (s *Session) queuedInputsLocked() []QueuedInput {
	out := make([]QueuedInput, 0, len(s.mailbox))
	for _, item := range s.mailbox {
		out = append(out, QueuedInput{
			ID:         item.id,
			Kind:       item.kind,
			Text:       item.text,
			ArrivalSeq: item.arrivalSeq,
		})
	}
	return out
}

func (s *Session) publishLocked(ev Event) {
	for sub := range s.subs {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			sub.closed = true
			close(sub.ch)
			delete(s.subs, sub)
		}
	}
}

func (s *Session) commitWithContextLocked(ctx context.Context, rec record.Record, redact func(string) string) (int, error) {
	rec = redactRecord(redact, rec)
	nextVal := s.validator.Clone()
	if err := nextVal.Apply(rec); err != nil {
		return -1, err
	}
	if err := s.store.Commit(ctx, rec); err != nil {
		return -1, err
	}
	seq := len(s.records)
	s.records = append(s.records, rec)
	*s.validator = nextVal
	recCopy := rec
	s.publishLocked(Event{Type: EventRecord, Seq: seq, Record: &recCopy})
	return seq, nil
}

func (s *Session) commit(rec record.Record, redact func(string) string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commitWithContextLocked(s.bgCtx, rec, redact)
}

func (s *Session) startRunLocked(kind, instructions string, cfg RunConfig) {
	runCtx, cancel := context.WithCancel(s.bgCtx)
	ar := &activeRunState{
		id:           newID("run_"),
		kind:         kind,
		cancel:       cancel,
		maxSteps:     cfg.MaxSteps,
		startedAt:    time.Now().UTC(),
		instructions: instructions,
		cfg:          cfg,
	}
	s.active = ar
	s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
	s.wg.Add(1)
	go s.executeRun(runCtx, ar)
}

func (s *Session) executeRun(runCtx context.Context, ar *activeRunState) {
	defer s.wg.Done()
	defer ar.cancel()

	var summary RunSummary
	summary.RunID = ar.id
	summary.Kind = ar.kind

	if ar.kind == RunKindCompact {
		summary = s.executeCompact(runCtx, ar)
	} else {
		summary = s.executeChat(runCtx, ar)
	}

	s.mu.Lock()
	if s.active == ar {
		s.active = nil
		s.publishLocked(Event{Type: EventRun})
	}
	onComplete := ar.cfg.OnRunComplete
	s.startNextLocked()
	s.mu.Unlock()

	if onComplete != nil {
		onComplete(summary)
	}
}

func (s *Session) startNextLocked() {
	if s.closed || s.active != nil || len(s.mailbox) == 0 {
		return
	}
	item := s.mailbox[0]
	s.mailbox = s.mailbox[1:]
	s.publishLocked(Event{Type: EventMailbox, QueuedInputs: s.queuedInputsLocked()})

	var rec record.Record
	if item.kind == RunKindCompact {
		rec = record.Record{
			Kind: record.KindSystem,
			TS:   time.Now().UTC(),
			System: &record.System{
				Variant:      record.SystemCompactRequest,
				Instructions: item.instructions,
			},
		}
	} else {
		rec = inputRecord(item.inputKind, item.text)
	}
	if _, err := s.commitWithContextLocked(s.bgCtx, rec, item.cfg.Redact); err != nil {
		return
	}
	s.startRunLocked(item.kind, item.instructions, item.cfg)
}

func (s *Session) emitAgent(ar *activeRunState, ev AgentEvent) {
	s.mu.Lock()
	if s.active == ar {
		switch ev.Type {
		case AgentEventStepStart:
			ar.step = ev.Step
			ar.maxSteps = ev.MaxSteps
			ar.activity = "thinking"
			s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
		case AgentEventToolCall:
			ar.activity = "running " + ev.ToolName
			s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
		case AgentEventCompactionStart:
			ar.activity = "compacting"
			s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
		}
	}
	evCopy := ev
	s.publishLocked(Event{Type: EventAgent, Agent: &evCopy})
	s.mu.Unlock()
}
