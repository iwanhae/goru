package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"goru/internal/agent"
	"goru/internal/store"
	"goru/internal/tool"
)

const subagentDispatchPollInterval = 50 * time.Millisecond

type subagentJobKind int

const (
	jobChildTurn subagentJobKind = iota
	jobParentResume
)

type pendingNotification struct {
	runID  string
	result store.SubagentResult
}

type queuedRun struct {
	runID    string
	message  string
	queuedAt time.Time
}

type subagentJob struct {
	kind           subagentJobKind
	runID          string
	target         string
	parent         string
	message        string
	queuedAt       time.Time
	startedAt      time.Time
	running        bool
	waiting        bool
	canceled       bool
	cancel         context.CancelFunc
	step           int
	maxSteps       int
	activity       string
	latest         string
	inFlight       *tool.SubagentToolInFlight
	trace          []tool.SubagentTraceEntry
	claimed        []pendingNotification
	suppressResume bool
}

type childState struct {
	id           string
	parentID     string
	agent        string
	title        string
	job          *subagentJob
	mailbox      []queuedRun
	pending      []pendingNotification
	lastStatus   store.SubagentResultStatus
	last         string
	lastError    string
	outputBytes  int
	trace        []tool.SubagentTraceEntry
	lastActivity time.Time
}

func newRunID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "run_" + hex.EncodeToString(b[:]), nil
}

type subagentScheduler struct {
	mu           sync.Mutex
	wg           sync.WaitGroup
	wake         chan struct{}
	done         chan struct{}
	stateChanged chan struct{}
	started      bool
	closed       bool
	queue        []*subagentJob
	active       int
	children     map[string]*childState
	inbox        map[string][]pendingNotification
	resumeJobs   map[string]*subagentJob
}

type scheduledStart struct {
	job    *subagentJob
	ctx    context.Context
	cancel context.CancelFunc
}

func newSubagentScheduler() *subagentScheduler {
	return &subagentScheduler{
		wake:         make(chan struct{}, 1),
		done:         make(chan struct{}),
		stateChanged: make(chan struct{}),
		children:     make(map[string]*childState),
		inbox:        make(map[string][]pendingNotification),
		resumeJobs:   make(map[string]*subagentJob),
	}
}

func (s *subagentScheduler) signalLocked() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *subagentScheduler) notifyStateChangedLocked() {
	close(s.stateChanged)
	s.stateChanged = make(chan struct{})
}

func (s *subagentScheduler) ensureStarted(r *Runtime) {
	if s.started {
		return
	}
	s.started = true
	go r.subagentDispatchLoop()
}

func (s *subagentScheduler) hasRunnableLocked() bool {
	for _, job := range s.queue {
		if !job.canceled && !job.waiting {
			return true
		}
	}
	return false
}

func (r *Runtime) sessionState(id string) (exists bool, busy bool) {
	r.mu.RLock()
	sess := r.sessions[id]
	r.mu.RUnlock()
	if sess == nil {
		return false, false
	}
	sess.mu.Lock()
	busy = sess.running
	sess.mu.Unlock()
	return true, busy
}

func (r *Runtime) sessionRegistered(id string) bool {
	exists, _ := r.sessionState(id)
	return exists
}

func (r *Runtime) sessionBlocked(id string) bool {
	r.mu.RLock()
	blocked := r.blocked[id]
	r.mu.RUnlock()
	return blocked
}

func (r *Runtime) subagentDispatchLoop() {
	s := r.scheduler
	defer close(s.done)
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		runnable := s.hasRunnableLocked()
		s.mu.Unlock()
		if runnable {
			cfg, _ := r.config.CurrentWithGeneration()
			concurrency := cfg.Agent.Subagents.Concurrency
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return
			}
			starts := r.dispatchLocked(concurrency)
			stillRunnable := s.hasRunnableLocked()
			s.mu.Unlock()
			r.startScheduledJobs(starts)
			if stillRunnable {
				select {
				case <-s.wake:
				case <-r.bgCtx.Done():
					return
				case <-time.After(subagentDispatchPollInterval):
				}
				continue
			}
		}
		select {
		case <-s.wake:
		case <-r.bgCtx.Done():
			return
		}
	}
}

func (r *Runtime) startScheduledJobs(starts []scheduledStart) {
	s := r.scheduler
	for _, start := range starts {
		go func(start scheduledStart) {
			defer s.wg.Done()
			if err := r.runScheduledJob(start.ctx, start.cancel, start.job); err != nil {
				log.Printf("warning: scheduled subagent job: %v", err)
				return
			}
		}(start)
	}
}

func (r *Runtime) dispatchLocked(concurrency int) []scheduledStart {
	s := r.scheduler
	var starts []scheduledStart
	if s.closed {
		return starts
	}
	for s.active < concurrency {
		idx := s.firstRunnableIndexLocked()
		if idx < 0 {
			break
		}
		job := s.queue[idx]
		s.queue = append(s.queue[:idx], s.queue[idx+1:]...)
		if job.canceled {
			continue
		}
		exists, busy := r.sessionState(job.target)
		if !exists {
			job.canceled = true
			s.dropMissingTargetLocked(job)
			s.notifyStateChangedLocked()
			continue
		}
		if busy {
			job.waiting = true
			s.queue = append(s.queue, job)
			_, stillBusy := r.sessionState(job.target)
			if !stillBusy {
				job.waiting = false
				s.signalLocked()
			}
			continue
		}
		job.running = true
		job.waiting = false
		job.startedAt = time.Now().UTC()
		job.step = 0
		job.maxSteps = 0
		job.activity = ""
		job.latest = ""
		job.inFlight = nil
		job.trace = nil
		ctx, cancel := context.WithCancel(r.bgCtx)
		job.cancel = cancel
		s.active++
		s.wg.Add(1)
		starts = append(starts, scheduledStart{job: job, ctx: ctx, cancel: cancel})
		s.notifyStateChangedLocked()
	}
	return starts
}

func (s *subagentScheduler) firstRunnableIndexLocked() int {
	for i, job := range s.queue {
		if !job.canceled && !job.waiting {
			return i
		}
	}
	return -1
}

func (s *subagentScheduler) dropMissingTargetLocked(job *subagentJob) {
	s.removeQueuedLocked(job)
	switch job.kind {
	case jobChildTurn:
		if state := s.children[job.target]; state != nil && state.job == job {
			delete(s.children, job.target)
		}
	case jobParentResume:
		if s.resumeJobs[job.target] == job {
			delete(s.resumeJobs, job.target)
		}
		s.inbox[job.target] = nil
		job.claimed = nil
	}
}

func (s *subagentScheduler) removeQueuedLocked(job *subagentJob) bool {
	for i, queued := range s.queue {
		if queued == job {
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			return true
		}
	}
	return false
}

func (r *Runtime) runScheduledJob(ctx context.Context, cancel context.CancelFunc, job *subagentJob) error {
	switch job.kind {
	case jobChildTurn:
		return r.runChildJob(ctx, cancel, job)
	case jobParentResume:
		return r.runParentResumeJob(ctx, cancel, job)
	default:
		return fmt.Errorf("unknown subagent job kind %d", job.kind)
	}
}

func (r *Runtime) waitChildJob(job *subagentJob) {
	s := r.scheduler
	s.mu.Lock()
	job.running = false
	job.cancel = nil
	s.active--
	if !s.closed && !job.canceled {
		if state := s.children[job.target]; state != nil && state.job == job {
			job.waiting = true
			s.queue = append(s.queue, job)
			if exists, busy := r.sessionState(job.target); !exists || !busy {
				job.waiting = false
			}
		}
	}
	s.signalLocked()
	s.mu.Unlock()
}

func (r *Runtime) finishChildJob(job *subagentJob, outcome childTurnOutcome) error {
	s := r.scheduler
	s.mu.Lock()
	s.active--
	job.running = false
	job.cancel = nil
	job.claimed = nil
	if s.closed {
		s.signalLocked()
		s.mu.Unlock()
		return nil
	}
	state := s.children[job.target]
	if state == nil || state.job != job {
		s.signalLocked()
		s.mu.Unlock()
		return nil
	}
	if job.canceled || outcome.canceled {
		state.job = nil
		state.mailbox = nil
		state.pending = nil
		s.notifyStateChangedLocked()
		s.signalLocked()
		s.mu.Unlock()
		return nil
	}
	now := time.Now().UTC()
	state.lastActivity = now
	state.trace = cloneTrace(job.trace)

	var ev store.SubagentEvent
	var notif pendingNotification
	hasMailbox := len(state.mailbox) > 0
	if outcome.failed {
		errText := outcome.errText
		if strings.TrimSpace(errText) == "" {
			errText = "subagent failed"
		}
		summary, truncated := truncateNotificationContent(errText, job.target)
		boundedErr := boundLastError(errText)
		state.lastStatus = store.SubagentStatusFailed
		state.lastError = boundedErr
		state.outputBytes = 0
		ev = store.SubagentEvent{
			Type:        store.SubagentEventFinished,
			RunID:       job.runID,
			Status:      store.SubagentStatusFailed,
			Content:     summary,
			OutputBytes: len(errText),
			Truncated:   truncated,
			Error:       boundedErr,
			Timestamp:   now,
		}
		notif = pendingNotification{
			runID: job.runID,
			result: store.SubagentResult{
				TaskID:      state.id,
				Agent:       state.agent,
				Title:       state.title,
				Status:      store.SubagentStatusFailed,
				Content:     summary,
				OutputBytes: len(errText),
				Truncated:   truncated,
				IsError:     true,
			},
		}
		state.pending = append(state.pending, notif)
	} else {
		summary, truncated := truncateNotificationContent(outcome.content, job.target)
		state.lastStatus = store.SubagentStatusCompleted
		state.last = trimTailUTF8(outcome.content, idleLastMaxBytes)
		state.lastError = ""
		state.outputBytes = len(outcome.content)
		ev = store.SubagentEvent{
			Type:        store.SubagentEventFinished,
			RunID:       job.runID,
			Status:      store.SubagentStatusCompleted,
			Content:     summary,
			OutputBytes: len(outcome.content),
			Truncated:   truncated,
			Timestamp:   now,
		}
		notif = pendingNotification{
			runID: job.runID,
			result: store.SubagentResult{
				TaskID:      state.id,
				Agent:       state.agent,
				Title:       state.title,
				Status:      store.SubagentStatusCompleted,
				Content:     summary,
				OutputBytes: len(outcome.content),
				Truncated:   truncated,
			},
		}
	}

	eventsToPersist := []store.SubagentEvent{ev}
	if hasMailbox && !outcome.failed {
		eventsToPersist = append(eventsToPersist, store.SubagentEvent{
			Type:      store.SubagentEventDelivered,
			RunID:     job.runID,
			Timestamp: now,
		})
	}
	var persistErr error
	if job.runID != "" {
		if err := r.store.AppendSubagentEvents(job.target, eventsToPersist...); err != nil {
			persistErr = fmt.Errorf("persist subagent finish events for %s: %w", job.target, err)
		}
	}

	if hasMailbox {
		nextRun := state.mailbox[0]
		state.mailbox = state.mailbox[1:]
		next := &subagentJob{
			kind:     jobChildTurn,
			runID:    nextRun.runID,
			target:   job.target,
			parent:   job.parent,
			message:  nextRun.message,
			queuedAt: nextRun.queuedAt,
		}
		state.job = next
		s.queue = append(s.queue, next)
	} else {
		state.job = nil
		if !outcome.failed {
			state.pending = append(state.pending, notif)
		}
		s.flushPendingLocked(r, state)
	}
	s.notifyStateChangedLocked()
	s.signalLocked()
	s.mu.Unlock()
	return persistErr
}

func (r *Runtime) applyChildEvent(job *subagentJob, ev agent.Event) {
	s := r.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.children[job.target]
	if state == nil || state.job != job || job.canceled {
		return
	}
	switch ev.Type {
	case agent.EventStepStart:
		job.step = ev.Step
		job.maxSteps = ev.MaxSteps
		job.activity = ""
		job.latest = ""
		job.inFlight = nil
	case agent.EventToolCall:
		job.activity = formatToolActivity(ev.ToolName, ev.Arguments)
		job.inFlight = &tool.SubagentToolInFlight{
			Tool:      ev.ToolName,
			Arguments: compactTraceText(ev.Arguments, liveArgumentMaxBytes),
			StartedAt: r.now().UTC(),
		}
	case agent.EventToolResult:
		job.activity = formatToolFinished(ev.ToolName)
		args := ""
		if job.inFlight != nil && job.inFlight.Tool == ev.ToolName {
			args = job.inFlight.Arguments
		}
		job.inFlight = nil
		outcome := "ok"
		if ev.IsError {
			outcome = "error"
		}
		job.trace = appendTraceEntry(job.trace, tool.SubagentTraceEntry{
			Step:       job.step,
			Tool:       ev.ToolName,
			Arguments:  args,
			Outcome:    outcome,
			DurationMs: ev.DurationMs,
			Snippet:    compactTraceText(ev.Output, traceSnippetMaxBytes),
		})
	case agent.EventReasoningDelta, agent.EventAssistantDelta:
		job.latest = trimTailUTF8(job.latest+ev.Text, liveLatestMaxBytes)
	case agent.EventError:
		job.inFlight = nil
		job.activity = trimTailUTF8("error: "+ev.Error, liveActivityMaxBytes)
	}
}

func (r *Runtime) sessionIdle(id string) {
	s := r.scheduler
	s.mu.Lock()
	changed := false
	for _, job := range s.queue {
		if job.waiting && job.target == id {
			job.waiting = false
			changed = true
		}
	}
	if changed {
		s.signalLocked()
	}
	s.mu.Unlock()
}

func (s *subagentScheduler) close() {
	s.mu.Lock()
	if s.closed {
		started, done := s.started, s.done
		s.mu.Unlock()
		if started {
			<-done
		}
		return
	}
	s.closed = true
	var cancels []context.CancelFunc
	seen := make(map[*subagentJob]struct{})
	for _, job := range s.queue {
		job.canceled = true
	}
	s.queue = nil
	for _, state := range s.children {
		if state.job != nil {
			state.job.canceled = true
			if _, ok := seen[state.job]; !ok {
				seen[state.job] = struct{}{}
				if state.job.cancel != nil {
					cancels = append(cancels, state.job.cancel)
					state.job.cancel = nil
				}
			}
		}
		state.job = nil
		state.mailbox = nil
		state.pending = nil
	}
	for _, job := range s.resumeJobs {
		job.canceled = true
		job.claimed = nil
		if _, ok := seen[job]; !ok {
			seen[job] = struct{}{}
			if job.cancel != nil {
				cancels = append(cancels, job.cancel)
				job.cancel = nil
			}
		}
	}
	s.resumeJobs = make(map[string]*subagentJob)
	s.inbox = make(map[string][]pendingNotification)
	s.notifyStateChangedLocked()
	s.signalLocked()
	started, done := s.started, s.done
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if started {
		<-done
	}
	s.wg.Wait()
}
