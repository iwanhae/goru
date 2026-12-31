package runtime

import (
	"context"
	"slices"
	"sync"
	"time"

	"goru/internal/agent"
	"goru/internal/tool"
)

const subagentDispatchPollInterval = 50 * time.Millisecond

type subagentJobKind int

const (
	jobChildTurn subagentJobKind = iota
	jobParentResume
)

type pendingNotification struct {
	formatted string
	isError   bool
}

type subagentJob struct {
	kind           subagentJobKind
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
	claimed        []pendingNotification
	suppressResume bool
}

type childState struct {
	id           string
	parentID     string
	agent        string
	title        string
	job          *subagentJob
	mailbox      []string
	last         string
	lastError    string
	lastActivity time.Time
}

type subagentScheduler struct {
	mu         sync.Mutex
	wake       chan struct{}
	done       chan struct{}
	started    bool
	closed     bool
	queue      []*subagentJob
	active     int
	children   map[string]*childState
	inbox      map[string][]pendingNotification
	resumeJobs map[string]*subagentJob
}

type scheduledStart struct {
	job    *subagentJob
	ctx    context.Context
	cancel context.CancelFunc
}

func newSubagentScheduler() *subagentScheduler {
	return &subagentScheduler{
		wake:       make(chan struct{}, 1),
		done:       make(chan struct{}),
		children:   make(map[string]*childState),
		inbox:      make(map[string][]pendingNotification),
		resumeJobs: make(map[string]*subagentJob),
	}
}

func (s *subagentScheduler) signalLocked() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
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
			for _, start := range starts {
				go r.runScheduledJob(start.ctx, start.cancel, start.job)
			}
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

func (r *Runtime) dispatchLocked(concurrency int) []scheduledStart {
	s := r.scheduler
	var starts []scheduledStart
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
		ctx, cancel := context.WithCancel(r.bgCtx)
		job.cancel = cancel
		s.active++
		starts = append(starts, scheduledStart{job: job, ctx: ctx, cancel: cancel})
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
			state.job = nil
			state.mailbox = nil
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

func (r *Runtime) runScheduledJob(ctx context.Context, cancel context.CancelFunc, job *subagentJob) {
	switch job.kind {
	case jobChildTurn:
		r.runChildJob(ctx, cancel, job)
	case jobParentResume:
		r.runParentResumeJob(ctx, cancel, job)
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

func (r *Runtime) finishChildJob(job *subagentJob, outcome childTurnOutcome) {
	s := r.scheduler
	s.mu.Lock()
	s.active--
	job.running = false
	job.cancel = nil
	job.claimed = nil
	if s.closed {
		s.signalLocked()
		s.mu.Unlock()
		return
	}
	state := s.children[job.target]
	if state == nil || state.job != job {
		s.signalLocked()
		s.mu.Unlock()
		return
	}
	if job.canceled || outcome.canceled {
		state.job = nil
		state.mailbox = nil
		s.signalLocked()
		s.mu.Unlock()
		return
	}
	now := time.Now().UTC()
	state.lastActivity = now
	if outcome.failed {
		state.lastError = boundLastError(outcome.errText)
		s.addNotificationLocked(r, state, outcome.errText, true)
	} else {
		state.last = trimTailUTF8(outcome.content, idleLastMaxBytes)
		state.lastError = ""
	}
	if len(state.mailbox) > 0 {
		nextMessage := state.mailbox[0]
		state.mailbox = state.mailbox[1:]
		next := &subagentJob{
			kind:     jobChildTurn,
			target:   job.target,
			parent:   job.parent,
			message:  nextMessage,
			queuedAt: now,
		}
		state.job = next
		s.queue = append(s.queue, next)
	} else {
		state.job = nil
		if !outcome.failed {
			s.addNotificationLocked(r, state, outcome.content, false)
		}
	}
	s.signalLocked()
	s.mu.Unlock()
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
	case agent.EventToolCall:
		job.activity = formatToolActivity(ev.ToolName, ev.Arguments)
	case agent.EventToolResult:
		job.activity = formatToolFinished(ev.ToolName)
	case agent.EventReasoningDelta, agent.EventAssistantDelta:
		job.latest = trimTailUTF8(job.latest+ev.Text, liveLatestMaxBytes)
	case agent.EventError:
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
	s.signalLocked()
	started, done := s.started, s.done
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if started {
		<-done
	}
}

func (r *Runtime) cancelSubagentWork(ids []string) []context.CancelFunc {
	s := r.scheduler
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}
	var cancels []context.CancelFunc
	seen := make(map[*subagentJob]struct{})
	addCancel := func(job *subagentJob) {
		if job == nil {
			return
		}
		job.canceled = true
		if _, ok := seen[job]; ok {
			return
		}
		seen[job] = struct{}{}
		if job.running && job.cancel != nil {
			cancels = append(cancels, job.cancel)
			job.cancel = nil
		}
	}
	s.mu.Lock()
	kept := s.queue[:0]
	for _, job := range s.queue {
		if _, ok := idSet[job.target]; ok {
			addCancel(job)
			continue
		}
		kept = append(kept, job)
	}
	s.queue = kept
	for _, id := range ids {
		if state := s.children[id]; state != nil {
			addCancel(state.job)
			state.job = nil
			state.mailbox = nil
		}
		if job := s.resumeJobs[id]; job != nil {
			addCancel(job)
			job.claimed = nil
			delete(s.resumeJobs, id)
		}
		s.inbox[id] = nil
	}
	s.signalLocked()
	s.mu.Unlock()
	return cancels
}

func (r *Runtime) purgeSubagentSessions(ids []string) []context.CancelFunc {
	s := r.scheduler
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}
	var cancels []context.CancelFunc
	seen := make(map[*subagentJob]struct{})
	addCancel := func(job *subagentJob) {
		if job == nil {
			return
		}
		job.canceled = true
		if _, ok := seen[job]; ok {
			return
		}
		seen[job] = struct{}{}
		if job.cancel != nil {
			cancels = append(cancels, job.cancel)
			job.cancel = nil
		}
	}
	s.mu.Lock()
	kept := s.queue[:0]
	for _, job := range s.queue {
		if _, ok := idSet[job.target]; ok {
			job.canceled = true
			if job.running {
				addCancel(job)
			}
			continue
		}
		kept = append(kept, job)
	}
	s.queue = kept
	for _, id := range ids {
		if state := s.children[id]; state != nil {
			addCancel(state.job)
			delete(s.children, id)
		}
		if job := s.resumeJobs[id]; job != nil {
			addCancel(job)
			delete(s.resumeJobs, id)
		}
		delete(s.inbox, id)
	}
	s.signalLocked()
	s.mu.Unlock()
	return cancels
}

func (r *Runtime) sessionStatus(id string, running bool) string {
	if running {
		return string(tool.SubagentRunning)
	}
	s := r.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	if state := s.children[id]; state != nil && state.job != nil {
		if state.job.running {
			return string(tool.SubagentRunning)
		}
		return string(tool.SubagentQueued)
	}
	if s.resumeJobs[id] != nil {
		return string(tool.SubagentQueued)
	}
	return string(tool.SubagentIdle)
}

func (r *Runtime) purgeSessionsAndCancel(ids []string) {
	cancels := r.purgeSubagentSessions(ids)
	for _, cancel := range cancels {
		cancel()
	}
}

func (r *Runtime) directChildIDs(parentID string) []string {
	r.mu.RLock()
	children := make([]string, 0)
	for id, sess := range r.sessions {
		if id == parentID {
			continue
		}
		sess.mu.Lock()
		parent := sess.meta.ParentID
		sess.mu.Unlock()
		if parent == parentID {
			children = append(children, id)
		}
	}
	r.mu.RUnlock()
	slices.Sort(children)
	return children
}

func (r *Runtime) descendantIDs(rootID string) []string {
	seen := map[string]struct{}{rootID: {}}
	var out []string
	frontier := []string{rootID}
	for len(frontier) > 0 {
		parent := frontier[0]
		frontier = frontier[1:]
		for _, child := range r.directChildIDs(parent) {
			if _, ok := seen[child]; ok {
				continue
			}
			seen[child] = struct{}{}
			out = append(out, child)
			frontier = append(frontier, child)
		}
	}
	slices.Sort(out)
	return out
}
