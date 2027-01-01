package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"goru/internal/llm"
	"goru/internal/record"
)

const SessionSchemaVersion = 3

type SessionMeta struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Workdir   string    `json:"workdir,omitempty"`
	Model     string    `json:"model,omitempty"`
	Shell     string    `json:"shell,omitempty"`
	ParentID  string    `json:"parent_id,omitempty"`
	Depth     int       `json:"depth,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type SubagentResultStatus = record.SubagentResultStatus

const (
	SubagentStatusCompleted   = record.SubagentStatusCompleted
	SubagentStatusFailed      = record.SubagentStatusFailed
	SubagentStatusCanceled    = record.SubagentStatusCanceled
	SubagentStatusInterrupted = record.SubagentStatusInterrupted
)

type SubagentResult = record.SubagentResult

type MessageEntry struct {
	llm.Message
	SubagentResult *SubagentResult `json:"subagent_result,omitempty"`
	IsError        bool            `json:"is_error,omitempty"`
	DurationMs     int64           `json:"duration_ms,omitempty"`
	Usage          *llm.Usage      `json:"usage,omitempty"`
	Timestamp      time.Time       `json:"ts,omitempty"`
}

type CompactionEntry = record.CompactionEntry

type ResultRef = record.ResultRef

type TurnKind string

const (
	TurnChat     TurnKind = "chat"
	TurnCompact  TurnKind = "compact"
	TurnChild    TurnKind = "child"
	TurnContinue TurnKind = "continue"
)

type TurnState string

const (
	TurnQueued      TurnState = "queued"
	TurnRunning     TurnState = "running"
	TurnCompleted   TurnState = "completed"
	TurnFailed      TurnState = "failed"
	TurnCanceled    TurnState = "canceled"
	TurnInterrupted TurnState = "interrupted"
)

func (s TurnState) Terminal() bool {
	return s == TurnCompleted || s == TurnFailed || s == TurnCanceled || s == TurnInterrupted
}

type TurnRecord struct {
	ID          string    `json:"id"`
	Kind        TurnKind  `json:"kind"`
	State       TurnState `json:"state"`
	Input       string    `json:"input,omitempty"`
	ResultEntry int       `json:"result_entry,omitempty"`
	Error       string    `json:"error,omitempty"`
	QueuedAt    time.Time `json:"queued_at,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	EndedAt     time.Time `json:"ended_at,omitempty"`
}

type Commit struct {
	Meta       *SessionMeta     `json:"meta,omitempty"`
	Turn       *TurnRecord      `json:"turn,omitempty"`
	Messages   []MessageEntry   `json:"messages,omitempty"`
	Compaction *CompactionEntry `json:"compaction,omitempty"`
	Consumed   []ResultRef      `json:"consumed,omitempty"`
}

type StoredSession struct {
	Meta        SessionMeta
	Messages    []MessageEntry
	Compactions []CompactionEntry
	Turns       []TurnRecord
	Consumed    []ResultRef
}

const (
	recordTypeMeta   = "meta"
	recordTypeCommit = "commit"
)

const tailScanChunkBytes = 64 << 10

type sessionRecord struct {
	Type       string           `json:"type"`
	Schema     int              `json:"schema,omitempty"`
	TS         time.Time        `json:"ts,omitempty"`
	Meta       *SessionMeta     `json:"meta,omitempty"`
	Turn       *TurnRecord      `json:"turn,omitempty"`
	Messages   []MessageEntry   `json:"messages,omitempty"`
	Compaction *CompactionEntry `json:"compaction,omitempty"`
	Consumed   []ResultRef      `json:"consumed,omitempty"`
}

func isValidSessionID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isHex := (c >= 'a' && c <= 'f') || (c >= '0' && c <= '9')
		if !isHex {
			return false
		}
	}
	return true
}

func (s *Store) sessionPath(id string) (string, error) {
	if !isValidSessionID(id) {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	return filepath.Join(s.SessionsDir(), id+".jsonl"), nil
}

func cloneResultRefs(refs []ResultRef) []ResultRef {
	if len(refs) == 0 {
		return nil
	}
	return append([]ResultRef(nil), refs...)
}

func (s *Store) CreateSession(meta SessionMeta) error {
	p, err := s.sessionPath(meta.ID)
	if err != nil {
		return err
	}
	shell, err := normalizeSessionShell(meta.Shell)
	if err != nil {
		return err
	}
	meta.Shell = shell
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = time.Now().UTC()
	}
	if meta.UpdatedAt.IsZero() {
		meta.UpdatedAt = meta.CreatedAt
	}
	mu := s.sessionLock(meta.ID)
	mu.Lock()
	defer mu.Unlock()

	rec := sessionRecord{
		Type:   recordTypeMeta,
		Schema: SessionSchemaVersion,
		TS:     time.Now().UTC(),
		Meta:   &meta,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal session meta: %w", err)
	}
	line = append(line, '\n')
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create session file %s: %w", p, err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return fmt.Errorf("write session file %s: %w", p, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return fmt.Errorf("sync session file %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close session file %s: %w", p, err)
	}
	return syncDir(s.SessionsDir())
}

func ApplyCommitMeta(meta *SessionMeta, commit Commit) {
	if commit.Meta != nil {
		*meta = *commit.Meta
	}
	for _, entry := range commit.Messages {
		if entry.Timestamp.After(meta.UpdatedAt) {
			meta.UpdatedAt = entry.Timestamp
		}
	}
	if commit.Compaction != nil && commit.Compaction.Timestamp.After(meta.UpdatedAt) {
		meta.UpdatedAt = commit.Compaction.Timestamp
	}
	if meta.UpdatedAt.IsZero() {
		meta.UpdatedAt = meta.CreatedAt
	}
}

func normalizeCommit(id string, commit Commit, now time.Time) (Commit, error) {
	if commit.Meta != nil && commit.Meta.ID != "" && commit.Meta.ID != id {
		return Commit{}, fmt.Errorf("session id mismatch: %q != %q", id, commit.Meta.ID)
	}
	if commit.Meta == nil && commit.Turn == nil && len(commit.Messages) == 0 && commit.Compaction == nil && len(commit.Consumed) == 0 {
		return Commit{}, fmt.Errorf("empty session commit for %s", id)
	}
	if commit.Turn != nil {
		if strings.TrimSpace(commit.Turn.ID) == "" {
			return Commit{}, fmt.Errorf("turn id is required in session commit for %s", id)
		}
		if strings.TrimSpace(string(commit.Turn.Kind)) == "" || strings.TrimSpace(string(commit.Turn.State)) == "" {
			return Commit{}, fmt.Errorf("turn kind and state are required for turn %q in session %s", commit.Turn.ID, id)
		}
	}
	normalized := Commit{}
	if commit.Meta != nil {
		meta := *commit.Meta
		if meta.ID == "" {
			meta.ID = id
		}
		shell, err := normalizeSessionShell(meta.Shell)
		if err != nil {
			return Commit{}, err
		}
		meta.Shell = shell
		normalized.Meta = &meta
	}
	if commit.Turn != nil {
		turn := *commit.Turn
		if turn.QueuedAt.IsZero() && turn.State == TurnQueued {
			turn.QueuedAt = now
		}
		if turn.StartedAt.IsZero() && turn.State == TurnRunning {
			turn.StartedAt = now
		}
		if turn.EndedAt.IsZero() && turn.State.Terminal() {
			turn.EndedAt = now
		}
		normalized.Turn = &turn
	}
	if len(commit.Messages) > 0 {
		msgs := make([]MessageEntry, len(commit.Messages))
		for i, entry := range commit.Messages {
			if entry.Timestamp.IsZero() {
				entry.Timestamp = now
			}
			msgs[i] = entry
		}
		normalized.Messages = msgs
	}
	if commit.Compaction != nil {
		cp := *commit.Compaction
		if cp.Timestamp.IsZero() {
			cp.Timestamp = now
		}
		normalized.Compaction = &cp
	}
	if len(commit.Consumed) > 0 {
		normalized.Consumed = cloneResultRefs(commit.Consumed)
	}
	return normalized, nil
}

func (s *Store) AppendCommit(id string, commit Commit) (Commit, error) {
	now := time.Now().UTC()
	normalized, err := normalizeCommit(id, commit, now)
	if err != nil {
		return Commit{}, err
	}
	p, err := s.sessionPath(id)
	if err != nil {
		return Commit{}, err
	}
	rec := sessionRecord{
		Type:       recordTypeCommit,
		TS:         now,
		Meta:       normalized.Meta,
		Turn:       normalized.Turn,
		Messages:   normalized.Messages,
		Compaction: normalized.Compaction,
		Consumed:   normalized.Consumed,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return Commit{}, fmt.Errorf("marshal session commit: %w", err)
	}
	line = append(line, '\n')

	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()
	f, err := os.OpenFile(p, os.O_RDWR, 0o600)
	if err != nil {
		return Commit{}, fmt.Errorf("open session file %s: %w", p, err)
	}
	if err := repairTornTail(f); err != nil {
		_ = f.Close()
		return Commit{}, err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		return Commit{}, fmt.Errorf("seek session file %s: %w", p, err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return Commit{}, fmt.Errorf("append session commit %s: %w", p, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return Commit{}, fmt.Errorf("sync session file %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return Commit{}, fmt.Errorf("close session file %s: %w", p, err)
	}
	return normalized, nil
}

func repairTornTail(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat session file %s: %w", f.Name(), err)
	}
	size := info.Size()
	if size == 0 {
		return nil
	}
	chunk := make([]byte, min(size, tailScanChunkBytes))
	for end := size; end > 0; {
		start := max(int64(0), end-tailScanChunkBytes)
		window := chunk[:end-start]
		if _, err := f.ReadAt(window, start); err != nil {
			return fmt.Errorf("inspect tail of session file %s: %w", f.Name(), err)
		}
		newline := bytes.LastIndexByte(window, '\n')
		if newline >= 0 {
			cut := start + int64(newline) + 1
			if cut == size {
				return nil
			}
			if err := f.Truncate(cut); err != nil {
				return fmt.Errorf("drop torn record from %s: %w", f.Name(), err)
			}
			log.Printf("warning: dropped a torn trailing record (%d bytes) from session file %s", size-cut, f.Name())
			return nil
		}
		end = start
	}
	return fmt.Errorf("session file %s holds one unterminated record of %d bytes; refusing to append after it", f.Name(), size)
}

func (s *Store) loadSession(id string) (*StoredSession, error) {
	p, err := s.sessionPath(id)
	if err != nil {
		return nil, err
	}
	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()
	return loadSessionFile(id, p)
}

func decodeSessionRecord(trimmed []byte) (sessionRecord, error) {
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var rec sessionRecord
	if err := dec.Decode(&rec); err != nil {
		return sessionRecord{}, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return sessionRecord{}, fmt.Errorf("trailing data after JSON record")
	}
	return rec, nil
}

func loadSessionFile(id, path string) (*StoredSession, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	reader := bufio.NewReader(f)
	ss := &StoredSession{
		Meta:        SessionMeta{ID: id},
		Messages:    []MessageEntry{},
		Compactions: []CompactionEntry{},
	}
	turnsByID := make(map[string]int)
	consumedSeen := make(map[ResultRef]struct{})
	seenMeta := false
	lineNo := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		lineNo++
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				if len(bytes.TrimSpace(line)) > 0 {
					log.Printf("warning: dropping the unterminated last record of session %s on line %d; loaded %d messages before it", id, lineNo, len(ss.Messages))
				}
				break
			}
			return nil, fmt.Errorf("read session %s: %w", id, readErr)
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		rec, err := decodeSessionRecord(trimmed)
		if err != nil {
			return nil, fmt.Errorf("session %s line %d: %w", id, lineNo, err)
		}
		if !seenMeta {
			if rec.Type != recordTypeMeta || rec.Meta == nil {
				return nil, fmt.Errorf("session %s line %d: first record must be schema %d meta", id, lineNo, SessionSchemaVersion)
			}
			if rec.Schema != SessionSchemaVersion {
				return nil, fmt.Errorf("session %s line %d: unsupported schema %d (want %d)", id, lineNo, rec.Schema, SessionSchemaVersion)
			}
			ss.Meta = *rec.Meta
			if ss.Meta.ID == "" {
				ss.Meta.ID = id
			}
			shell, err := normalizeSessionShell(ss.Meta.Shell)
			if err != nil {
				return nil, fmt.Errorf("session %s line %d: %w", id, lineNo, err)
			}
			ss.Meta.Shell = shell
			seenMeta = true
			continue
		}
		switch rec.Type {
		case recordTypeCommit:
			if rec.Meta != nil {
				ss.Meta = *rec.Meta
				if ss.Meta.ID == "" {
					ss.Meta.ID = id
				}
				shell, err := normalizeSessionShell(ss.Meta.Shell)
				if err != nil {
					return nil, fmt.Errorf("session %s line %d: %w", id, lineNo, err)
				}
				ss.Meta.Shell = shell
			}
			if rec.Turn != nil {
				turn := *rec.Turn
				if idx, ok := turnsByID[turn.ID]; ok {
					ss.Turns[idx] = turn
				} else {
					turnsByID[turn.ID] = len(ss.Turns)
					ss.Turns = append(ss.Turns, turn)
				}
			}
			for i := range rec.Messages {
				entry := rec.Messages[i]
				if entry.Timestamp.IsZero() {
					return nil, fmt.Errorf("session %s line %d: message timestamp is required", id, lineNo)
				}
				ss.Messages = append(ss.Messages, entry)
			}
			if rec.Compaction != nil {
				cp := *rec.Compaction
				if cp.Timestamp.IsZero() {
					return nil, fmt.Errorf("session %s line %d: compaction timestamp is required", id, lineNo)
				}
				ss.Compactions = append(ss.Compactions, cp)
			}
			ApplyCommitMeta(&ss.Meta, Commit{Messages: rec.Messages, Compaction: rec.Compaction})
			for _, ref := range rec.Consumed {
				if _, ok := consumedSeen[ref]; ok {
					continue
				}
				consumedSeen[ref] = struct{}{}
				ss.Consumed = append(ss.Consumed, ref)
			}

		default:
			return nil, fmt.Errorf("session %s line %d: unknown record type %q", id, lineNo, rec.Type)
		}
	}
	if !seenMeta {
		return nil, fmt.Errorf("session %s: missing schema %d meta record", id, SessionSchemaVersion)
	}
	ApplyCommitMeta(&ss.Meta, Commit{})
	return ss, nil
}

func (s *Store) LoadSessions() ([]*StoredSession, error) {
	entries, err := os.ReadDir(s.SessionsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return []*StoredSession{}, nil
		}
		return nil, fmt.Errorf("read sessions dir: %w", err)
	}
	out := make([]*StoredSession, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".jsonl")
		if !isValidSessionID(id) {
			continue
		}
		p := filepath.Join(s.SessionsDir(), entry.Name())
		mu := s.sessionLock(id)
		mu.Lock()
		ss, loadErr := loadSessionFile(id, p)
		mu.Unlock()
		if loadErr != nil {
			return nil, fmt.Errorf("load session %s: %w", id, loadErr)
		}
		out = append(out, ss)
	}
	return out, nil
}
