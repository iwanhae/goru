package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"goru/core/llm"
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
	id         string
	kind       string
	cancel     context.CancelFunc
	step       int
	maxSteps   int
	phase      RunPhase
	inFlight   *InFlightTool
	startedAt  time.Time
	text       string
	chatCfg    RunConfig
	compactCfg CompactionConfig
}

type mailboxItem struct {
	id         string
	kind       string
	inputKind  InputKind
	text       string
	arrivalSeq uint64
	chatCfg    RunConfig
	compactCfg CompactionConfig
}

type Session struct {
	id    string
	store Store

	mu           sync.Mutex
	records      []record.Record
	validator    *record.SequenceValidator
	active       *activeRunState
	mailbox      []mailboxItem
	subs         map[chan Event]struct{}
	nextInputSeq uint64
	closed       bool
	bgCtx        context.Context
	bgCancel     context.CancelFunc
	closeOnce    sync.Once
	wg           sync.WaitGroup
}

func Open(ctx context.Context, id string, store Store) (*Session, error) {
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
		id:        strings.TrimSpace(id),
		store:     store,
		records:   records,
		validator: validator,
		subs:      make(map[chan Event]struct{}),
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
	missing := s.validator.PendingToolCalls()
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
	if s.validator.HasOpenRun() {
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
		for ch := range s.subs {
			close(ch)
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
	return s.statusLocked()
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
	ch := make(chan Event, subscriberBuffer)
	s.subs[ch] = struct{}{}
	snap := Snapshot{
		Records:      slices.Clone(s.records),
		Status:       s.statusLocked(),
		ActiveRun:    s.activeRunLocked(),
		QueuedInputs: s.queuedInputsLocked(),
	}
	return &Subscription{
		Snapshot: snap,
		Events:   ch,
		Close: func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if _, ok := s.subs[ch]; ok {
				delete(s.subs, ch)
				close(ch)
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
	return s.enqueueOrStart(ctx, mailboxItem{
		kind:      RunKindChat,
		inputKind: kind,
		text:      applyRedactor(cfg.Redact, input.Text),
		chatCfg:   cfg,
	})
}

func (s *Session) Compact(ctx context.Context, instructions string, cfg CompactionConfig) (AcceptedInput, error) {
	if cfg.Provider == nil {
		return AcceptedInput{}, errors.New("session: provider is required")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return AcceptedInput{}, errors.New("session: model is required")
	}
	return s.enqueueOrStart(ctx, mailboxItem{
		kind:       RunKindCompact,
		text:       applyRedactor(cfg.Redact, strings.TrimSpace(instructions)),
		compactCfg: cfg,
	})
}

func (s *Session) enqueueOrStart(ctx context.Context, item mailboxItem) (AcceptedInput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return AcceptedInput{}, ErrClosed
	}
	s.nextInputSeq++
	item.arrivalSeq = s.nextInputSeq
	item.id = newID("in_")

	if s.active != nil {
		s.mailbox = append(s.mailbox, item)
		q := s.queuedInputsLocked()
		s.publishLocked(Event{Type: EventMailbox, QueuedInputs: &q})
		return AcceptedInput{
			ID:    item.id,
			Kind:  item.kind,
			Text:  item.text,
			Seq:   item.arrivalSeq,
			State: InputStateQueued,
		}, nil
	}

	if _, err := s.commitWithContextLocked(ctx, item.initialRecord(), nil); err != nil {
		return AcceptedInput{}, err
	}
	s.startRunLocked(item)
	return AcceptedInput{
		ID:    item.id,
		Kind:  item.kind,
		Text:  item.text,
		Seq:   item.arrivalSeq,
		State: InputStateRunning,
	}, nil
}

func (m mailboxItem) initialRecord() record.Record {
	if m.kind == RunKindCompact {
		return record.Record{
			Kind: record.KindSystem,
			TS:   time.Now().UTC(),
			System: &record.System{
				Variant:      record.SystemCompactRequest,
				Instructions: m.text,
			},
		}
	}
	return inputRecord(m.inputKind, m.text)
}

func (m mailboxItem) redactor() func(string) string {
	if m.kind == RunKindCompact {
		return m.compactCfg.Redact
	}
	return m.chatCfg.Redact
}

func (s *Session) Cancel() bool {
	s.mu.Lock()
	hadQueued := len(s.mailbox) > 0
	if hadQueued {
		s.mailbox = nil
		empty := []QueuedInput{}
		s.publishLocked(Event{Type: EventMailbox, QueuedInputs: &empty})
	}
	var cancel context.CancelFunc
	hadActive := s.active != nil
	if s.active != nil {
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
	var inFlight *InFlightTool
	if s.active.inFlight != nil {
		cp := *s.active.inFlight
		inFlight = &cp
	}
	return &ActiveRun{
		ID:        s.active.id,
		Kind:      s.active.kind,
		Step:      s.active.step,
		MaxSteps:  s.active.maxSteps,
		Phase:     s.active.phase,
		InFlight:  inFlight,
		StartedAt: s.active.startedAt,
	}
}

func (s *Session) queuedInputsLocked() []QueuedInput {
	out := make([]QueuedInput, 0, len(s.mailbox))
	for _, item := range s.mailbox {
		out = append(out, QueuedInput{
			ID:   item.id,
			Kind: item.kind,
			Text: item.text,
			Seq:  item.arrivalSeq,
		})
	}
	return out
}

func (s *Session) publishLocked(ev Event) {
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
			delete(s.subs, ch)
			close(ch)
		}
	}
}

func (s *Session) commitWithContextLocked(ctx context.Context, rec record.Record, redact func(string) string) (int, error) {
	rec = RedactRecord(redact, rec)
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
	s.publishLocked(Event{Type: EventRecord, Record: &recCopy})
	return seq, nil
}

func (s *Session) commit(rec record.Record, redact func(string) string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commitWithContextLocked(s.bgCtx, rec, redact)
}

func (s *Session) startRunLocked(item mailboxItem) {
	runCtx, cancel := context.WithCancel(s.bgCtx)
	ar := &activeRunState{
		id:         newID("run_"),
		kind:       item.kind,
		cancel:     cancel,
		maxSteps:   item.chatCfg.MaxSteps,
		startedAt:  time.Now().UTC(),
		text:       item.text,
		chatCfg:    item.chatCfg,
		compactCfg: item.compactCfg,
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
	var onComplete func(RunSummary)
	if ar.kind == RunKindCompact {
		summary = s.executeCompact(runCtx, ar)
		onComplete = ar.compactCfg.OnRunComplete
	} else {
		summary = s.executeChat(runCtx, ar)
		onComplete = ar.chatCfg.OnRunComplete
	}

	s.mu.Lock()
	if s.active == ar {
		s.active = nil
		s.publishLocked(Event{Type: EventRun})
	}
	s.startNextLocked()
	s.mu.Unlock()

	if onComplete != nil {
		onComplete(summary)
	}
}

func (s *Session) startNextLocked() {
	for !s.closed && s.active == nil && len(s.mailbox) > 0 {
		item := s.mailbox[0]
		s.mailbox = s.mailbox[1:]
		q := s.queuedInputsLocked()
		s.publishLocked(Event{Type: EventMailbox, QueuedInputs: &q})

		if _, err := s.commitWithContextLocked(s.bgCtx, item.initialRecord(), nil); err != nil {
			err = llm.RedactErrorWith(err, item.redactor())
			ev := AgentEvent{Type: AgentEventError, Error: err.Error()}
			s.publishLocked(Event{Type: EventAgent, Event: &ev})
			continue
		}
		s.startRunLocked(item)
		return
	}
}

func (s *Session) emitAgent(ar *activeRunState, ev AgentEvent) {
	s.mu.Lock()
	if s.active == ar {
		switch ev.Type {
		case AgentEventStepStart:
			ar.step = ev.Step
			ar.maxSteps = ev.MaxSteps
			ar.phase = PhaseThinking
			s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
		case AgentEventToolCall:
			ar.phase = PhaseTool
			ar.inFlight = &InFlightTool{
				Tool:      ev.ToolName,
				Arguments: ev.Arguments,
				StartedAt: time.Now().UTC(),
			}
			s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
		case AgentEventToolResult:
			if ar.inFlight != nil || ar.phase != PhaseThinking {
				ar.inFlight = nil
				ar.phase = PhaseThinking
				s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
			}
		case AgentEventDone, AgentEventError:
			if ar.inFlight != nil {
				ar.inFlight = nil
				s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
			}
		case AgentEventCompactionStart:
			ar.phase = PhaseCompacting
			s.publishLocked(Event{Type: EventRun, Run: s.activeRunLocked()})
		}
	}
	evCopy := ev
	s.publishLocked(Event{Type: EventAgent, Event: &evCopy})
	s.mu.Unlock()
}
