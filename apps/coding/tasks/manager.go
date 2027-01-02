package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"goru/apps/coding/config"
	"goru/core/session"
	"goru/core/tool"
)

const (
	maxTraceEntries = 8
	snippetMaxRunes = 160
)

type Caller struct {
	ID      string
	Workdir string
	Shell   string
	Model   string
	Depth   int
}

type callerKey struct{}

func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

func CallerFromContext(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok && strings.TrimSpace(c.ID) != ""
}

type Meta struct {
	ID        string    `json:"id"`
	OwnerID   string    `json:"owner_id"`
	Agent     string    `json:"agent"`
	Title     string    `json:"title"`
	Workdir   string    `json:"workdir"`
	Shell     string    `json:"shell"`
	Model     string    `json:"model"`
	Depth     int       `json:"depth"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type MetaStore interface {
	LoadAll() ([]Meta, error)
	Save(meta Meta) error
}

type dirMetaStore struct {
	dir string
}

func NewDirMetaStore(dir string) (MetaStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("tasks: meta store dir is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("tasks: create dir %s: %w", dir, err)
	}
	return &dirMetaStore{dir: dir}, nil
}

func (s *dirMetaStore) LoadAll() ([]Meta, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("tasks: read dir: %w", err)
	}
	var metas []Meta
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".meta.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("tasks: read %s: %w", entry.Name(), err)
		}
		var meta Meta
		if err := json.Unmarshal(data, &meta); err != nil {
			return nil, fmt.Errorf("tasks: parse %s: %w", entry.Name(), err)
		}
		if meta.ID != "" {
			metas = append(metas, meta)
		}
	}
	return metas, nil
}

func (s *dirMetaStore) Save(meta Meta) error {
	return config.WriteJSONAtomic(filepath.Join(s.dir, meta.ID+".meta.json"), meta)
}

type CreateRequest struct {
	Description  string
	Prompt       string
	SubagentType string
	Workdir      string
	Shell        string
	Model        string
}

type CreateResult struct {
	ID       string
	Workdir  string
	Shell    string
	Model    string
	Depth    int
	MaxDepth int
}

type ListEntry struct {
	ID     string
	Status string
	Agent  string
	Title  string
}

type TraceEntry struct {
	Step       int
	Tool       string
	Arguments  string
	Outcome    string
	DurationMs int64
	Snippet    string
}

type Inspection struct {
	ID              string
	Agent           string
	Title           string
	Status          string
	Workdir         string
	Shell           string
	Model           string
	Depth           int
	MaxDepth        int
	Step            int
	MaxSteps        int
	StartedAt       time.Time
	Activity        string
	PendingMessages int
	InFlight        *session.InFlightTool
	LastActivity    time.Time
	LastStatus      string
	OutputBytes     int
	LastError       string
	Trace           []TraceEntry
}

type RunConfigResolver func(ctx context.Context, meta Meta, role config.EffectiveSubagent) (session.RunConfig, error)
type DeliverFunc func(ownerID string, text string)

type ManagerConfig struct {
	StoreFactory  func(id string) (session.Store, error)
	MetaStore     MetaStore
	Config        func() config.Config
	ValidateShell func(string) error
	Resolve       RunConfigResolver
	Deliver       DeliverFunc
}

type taskEntry struct {
	meta          Meta
	sess          *session.Session
	deliveryEpoch uint64
}

type Manager struct {
	storeFactory  func(id string) (session.Store, error)
	metaStore     MetaStore
	cfg           func() config.Config
	validateShell func(string) error
	resolve       RunConfigResolver
	deliver       DeliverFunc

	mu    sync.Mutex
	tasks map[string]*taskEntry
}

func NewManager(cfg ManagerConfig) (*Manager, error) {
	switch {
	case cfg.StoreFactory == nil:
		return nil, errors.New("tasks: store factory is required")
	case cfg.Config == nil:
		return nil, errors.New("tasks: config source is required")
	case cfg.Resolve == nil:
		return nil, errors.New("tasks: run config resolver is required")
	}
	m := &Manager{
		storeFactory:  cfg.StoreFactory,
		metaStore:     cfg.MetaStore,
		cfg:           cfg.Config,
		validateShell: cfg.ValidateShell,
		resolve:       cfg.Resolve,
		deliver:       cfg.Deliver,
		tasks:         make(map[string]*taskEntry),
	}
	if m.metaStore != nil {
		metas, err := m.metaStore.LoadAll()
		if err != nil {
			return nil, err
		}
		for _, meta := range metas {
			m.tasks[meta.ID] = &taskEntry{meta: meta}
		}
	}
	return m, nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	sessions := make([]*session.Session, 0, len(m.tasks))
	for _, e := range m.tasks {
		if e.sess != nil {
			sessions = append(sessions, e.sess)
		}
	}
	m.mu.Unlock()

	for _, sess := range sessions {
		sess.Close()
	}
}

func (m *Manager) Create(ctx context.Context, caller Caller, req CreateRequest) (CreateResult, error) {
	cfg := m.cfg()
	maxDepth := cfg.Agent.Subagents.MaxDepth
	if caller.Depth >= maxDepth {
		return CreateResult{}, fmt.Errorf("cannot create subagent: maximum depth %d reached", maxDepth)
	}

	roleName := strings.TrimSpace(req.SubagentType)
	if roleName == "" {
		roleName = config.GeneralSubagentName
	}
	role, ok := config.LookupEffectiveSubagent(cfg, roleName)
	if !ok {
		return CreateResult{}, fmt.Errorf("unknown subagent_type %q", roleName)
	}

	workdir := caller.Workdir
	if req.Workdir != "" {
		candidate := req.Workdir
		if !filepath.IsAbs(candidate) && workdir != "" {
			candidate = filepath.Join(workdir, candidate)
		}
		abs, err := filepath.Abs(candidate)
		if err != nil {
			return CreateResult{}, fmt.Errorf("resolve workdir: %w", err)
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return CreateResult{}, fmt.Errorf("workdir %q is not an existing directory", req.Workdir)
		}
		workdir = abs
	}

	shellChoice := caller.Shell
	if req.Shell != "" {
		if req.Shell != "auto" && m.validateShell != nil {
			if err := m.validateShell(req.Shell); err != nil {
				return CreateResult{}, fmt.Errorf("shell %q is not available: %w", req.Shell, err)
			}
		}
		shellChoice = req.Shell
	}

	modelRef := strings.TrimSpace(req.Model)
	if modelRef == "" {
		modelRef = strings.TrimSpace(role.Model)
	}
	if modelRef == "" {
		modelRef = caller.Model
	}

	now := time.Now().UTC()
	meta := Meta{
		ID:        newTaskID(),
		OwnerID:   caller.ID,
		Agent:     role.Name,
		Title:     req.Description,
		Workdir:   workdir,
		Shell:     shellChoice,
		Model:     modelRef,
		Depth:     caller.Depth + 1,
		CreatedAt: now,
		UpdatedAt: now,
	}

	runCfg, err := m.resolve(ctx, meta, role)
	if err != nil {
		return CreateResult{}, err
	}

	if err := m.saveMeta(meta); err != nil {
		return CreateResult{}, err
	}

	entry := &taskEntry{meta: meta}
	sess, err := m.openSession(ctx, entry)
	if err != nil {
		return CreateResult{}, err
	}

	m.mu.Lock()
	m.tasks[meta.ID] = entry
	epoch := entry.deliveryEpoch
	m.mu.Unlock()

	runCfg.OnRunComplete = m.makeOnComplete(entry, epoch)
	if _, err := sess.Submit(ctx, session.Input{Kind: session.InputUser, Text: req.Prompt}, runCfg); err != nil {
		return CreateResult{}, err
	}

	return CreateResult{
		ID:       meta.ID,
		Workdir:  meta.Workdir,
		Shell:    meta.Shell,
		Model:    meta.Model,
		Depth:    meta.Depth,
		MaxDepth: maxDepth,
	}, nil
}

func (m *Manager) Send(ctx context.Context, caller Caller, taskID, message string) error {
	entry, err := m.lookupOwned(caller.ID, taskID)
	if err != nil {
		return err
	}
	return m.submitToTask(ctx, entry, session.Input{Kind: session.InputUser, Text: message})
}

func (m *Manager) submitToTask(ctx context.Context, entry *taskEntry, input session.Input) error {
	cfg := m.cfg()
	m.mu.Lock()
	meta := entry.meta
	epoch := entry.deliveryEpoch
	m.mu.Unlock()

	role, ok := config.LookupEffectiveSubagent(cfg, meta.Agent)
	if !ok {
		role, _ = config.LookupEffectiveSubagent(cfg, config.GeneralSubagentName)
	}
	runCfg, err := m.resolve(ctx, meta, role)
	if err != nil {
		return err
	}
	sess, err := m.ensureOpen(ctx, entry)
	if err != nil {
		return err
	}
	runCfg.OnRunComplete = m.makeOnComplete(entry, epoch)
	_, err = sess.Submit(ctx, input, runCfg)
	return err
}

func (m *Manager) Stop(_ context.Context, caller Caller, taskID string) (bool, error) {
	entry, err := m.lookupOwned(caller.ID, taskID)
	if err != nil {
		return false, err
	}
	return m.cancelSubtree(entry.meta.ID, false), nil
}

func (m *Manager) CancelByOwner(ownerID string) {
	m.mu.Lock()
	var owned []string
	for id, e := range m.tasks {
		if e.meta.OwnerID == ownerID {
			owned = append(owned, id)
		}
	}
	m.mu.Unlock()
	for _, id := range owned {
		m.cancelSubtree(id, true)
	}
}

func (m *Manager) cancelSubtree(taskID string, suppress bool) bool {
	m.mu.Lock()
	var children []string
	for id, e := range m.tasks {
		if e.meta.OwnerID == taskID {
			children = append(children, id)
		}
	}
	entry := m.tasks[taskID]
	var sess *session.Session
	if entry != nil {
		if suppress {
			entry.deliveryEpoch++
		}
		sess = entry.sess
	}
	m.mu.Unlock()

	stopped := false
	for _, childID := range children {
		if m.cancelSubtree(childID, true) {
			stopped = true
		}
	}
	if sess != nil && sess.Cancel() {
		stopped = true
	}
	return stopped
}

func (m *Manager) List(_ context.Context, caller Caller) []ListEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ListEntry
	for _, e := range m.tasks {
		if e.meta.OwnerID != caller.ID {
			continue
		}
		status := session.StatusIdle
		if e.sess != nil {
			status = e.sess.Status()
		}
		out = append(out, ListEntry{
			ID:     e.meta.ID,
			Status: status,
			Agent:  e.meta.Agent,
			Title:  e.meta.Title,
		})
	}
	slices.SortFunc(out, func(a, b ListEntry) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (m *Manager) Inspect(ctx context.Context, caller Caller, taskID string) (Inspection, error) {
	entry, err := m.lookupOwned(caller.ID, taskID)
	if err != nil {
		return Inspection{}, err
	}
	sess, err := m.ensureOpen(ctx, entry)
	if err != nil {
		return Inspection{}, err
	}
	snap := sess.Snapshot()
	cfg := m.cfg()

	m.mu.Lock()
	meta := entry.meta
	m.mu.Unlock()

	insp := Inspection{
		ID:       meta.ID,
		Agent:    meta.Agent,
		Title:    meta.Title,
		Status:   snap.Status,
		Workdir:  meta.Workdir,
		Shell:    meta.Shell,
		Model:    meta.Model,
		Depth:    meta.Depth,
		MaxDepth: cfg.Agent.Subagents.MaxDepth,
		Trace:    deriveTrace(snap.Records, maxTraceEntries),
	}
	if snap.ActiveRun != nil {
		insp.Step = snap.ActiveRun.Step
		insp.MaxSteps = snap.ActiveRun.MaxSteps
		insp.StartedAt = snap.ActiveRun.StartedAt
		insp.Activity = formatRunActivity(snap.ActiveRun)
		insp.PendingMessages = len(snap.QueuedInputs)
		if snap.ActiveRun.InFlight != nil {
			inFlight := *snap.ActiveRun.InFlight
			inFlight.Arguments = tool.TrimHeadUTF8(inFlight.Arguments, 160)
			insp.InFlight = &inFlight
		}
	} else if len(snap.Records) > 0 {
		insp.LastActivity = snap.Records[len(snap.Records)-1].TS
		insp.LastStatus, insp.OutputBytes, insp.LastError = deriveLastOutcome(snap.Records)
	}
	return insp, nil
}

func formatRunActivity(run *session.ActiveRun) string {
	switch run.Phase {
	case session.PhaseTool:
		if run.InFlight != nil && run.InFlight.Tool != "" {
			return "running " + run.InFlight.Tool
		}
		return "running tool"
	case session.PhaseCompacting:
		return "compacting"
	case session.PhaseThinking:
		return "thinking"
	default:
		return ""
	}
}

func (m *Manager) lookupOwned(ownerID, taskID string) (*taskEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tasks[taskID]
	if !ok || e.meta.OwnerID != ownerID {
		return nil, fmt.Errorf("subagent %q not found", taskID)
	}
	return e, nil
}

func (m *Manager) ensureOpen(ctx context.Context, entry *taskEntry) (*session.Session, error) {
	m.mu.Lock()
	if entry.sess != nil {
		sess := entry.sess
		m.mu.Unlock()
		return sess, nil
	}
	m.mu.Unlock()
	return m.openSession(ctx, entry)
}

func (m *Manager) openSession(ctx context.Context, entry *taskEntry) (*session.Session, error) {
	st, err := m.storeFactory(entry.meta.ID)
	if err != nil {
		return nil, err
	}
	sess, err := session.Open(ctx, entry.meta.ID, st)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if entry.sess != nil {
		existing := entry.sess
		m.mu.Unlock()
		sess.Close()
		return existing, nil
	}
	entry.sess = sess
	m.mu.Unlock()
	return sess, nil
}
