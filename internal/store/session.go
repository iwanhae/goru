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
)

const SessionSchemaVersion = 2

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

type SubagentResultStatus string

const (
	SubagentStatusCompleted   SubagentResultStatus = "completed"
	SubagentStatusFailed      SubagentResultStatus = "failed"
	SubagentStatusCanceled    SubagentResultStatus = "canceled"
	SubagentStatusInterrupted SubagentResultStatus = "interrupted"
)

const MessageKindSubagentResult = "subagent_result"

type SubagentResult struct {
	TaskID      string               `json:"task_id"`
	Agent       string               `json:"agent,omitempty"`
	Title       string               `json:"title,omitempty"`
	Status      SubagentResultStatus `json:"status"`
	Content     string               `json:"content,omitempty"`
	OutputBytes int                  `json:"output_bytes,omitempty"`
	Truncated   bool                 `json:"truncated,omitempty"`
	IsError     bool                 `json:"is_error,omitempty"`
}

type MessageEntry struct {
	llm.Message
	Kind           string          `json:"kind,omitempty"`
	SubagentResult *SubagentResult `json:"subagent_result,omitempty"`
	IsError        bool            `json:"is_error,omitempty"`
	DurationMs     int64           `json:"duration_ms,omitempty"`
	Usage          *llm.Usage      `json:"usage,omitempty"`
	Timestamp      time.Time       `json:"ts,omitempty"`
}

type CompactionEntry struct {
	ID             string    `json:"id"`
	Trigger        string    `json:"trigger"`
	FirstKeptIndex int       `json:"first_kept_index"`
	AtMessageIndex int       `json:"at_message_index"`
	TokensBefore   int       `json:"tokens_before"`
	Summary        string    `json:"summary"`
	ReadFiles      []string  `json:"read_files,omitempty"`
	ModifiedFiles  []string  `json:"modified_files,omitempty"`
	Timestamp      time.Time `json:"ts"`
}

type ResultRef struct {
	ChildID string `json:"child_id"`
	TurnID  string `json:"turn_id"`
}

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
	if err := f.Close(); err != nil {
		return fmt.Errorf("close session file %s: %w", p, err)
	}
	return nil
}

func (s *Store) normalizeCommit(id string, commit Commit) (sessionRecord, error) {
	if commit.Meta != nil && commit.Meta.ID != "" && commit.Meta.ID != id {
		return sessionRecord{}, fmt.Errorf("session id mismatch: %q != %q", id, commit.Meta.ID)
	}
	if commit.Meta == nil && commit.Turn == nil && len(commit.Messages) == 0 && commit.Compaction == nil && len(commit.Consumed) == 0 {
		return sessionRecord{}, fmt.Errorf("empty session commit for %s", id)
	}
	if commit.Turn != nil {
		if strings.TrimSpace(commit.Turn.ID) == "" {
			return sessionRecord{}, fmt.Errorf("turn id is required in session commit for %s", id)
		}
		if strings.TrimSpace(string(commit.Turn.Kind)) == "" || strings.TrimSpace(string(commit.Turn.State)) == "" {
			return sessionRecord{}, fmt.Errorf("turn kind and state are required for turn %q in session %s", commit.Turn.ID, id)
		}
	}
	now := time.Now().UTC()
	rec := sessionRecord{Type: recordTypeCommit, TS: now}
	if commit.Meta != nil {
		meta := *commit.Meta
		if meta.ID == "" {
			meta.ID = id
		}
		rec.Meta = &meta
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
		rec.Turn = &turn
	}
	if len(commit.Messages) > 0 {
		msgs := make([]MessageEntry, len(commit.Messages))
		for i, entry := range commit.Messages {
			if entry.Timestamp.IsZero() {
				entry.Timestamp = now
			}
			msgs[i] = entry
		}
		rec.Messages = msgs
	}
	if commit.Compaction != nil {
		cp := *commit.Compaction
		if cp.Timestamp.IsZero() {
			cp.Timestamp = now
		}
		rec.Compaction = &cp
	}
	if len(commit.Consumed) > 0 {
		rec.Consumed = cloneResultRefs(commit.Consumed)
	}
	return rec, nil
}

func (s *Store) AppendCommit(id string, commit Commit) error {
	rec, err := s.normalizeCommit(id, commit)
	if err != nil {
		return err
	}
	p, err := s.sessionPath(id)
	if err != nil {
		return err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal session commit: %w", err)
	}
	line = append(line, '\n')

	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()
	f, err := os.OpenFile(p, os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open session file %s: %w", p, err)
	}
	if err := repairTornTail(f); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		return fmt.Errorf("seek session file %s: %w", p, err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("append session commit %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close session file %s: %w", p, err)
	}
	return nil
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

func (s *Store) UpdateSessionMeta(id string, meta SessionMeta) error {
	if meta.ID != "" && meta.ID != id {
		return fmt.Errorf("session id mismatch: %q != %q", id, meta.ID)
	}
	meta.ID = id
	return s.AppendCommit(id, Commit{Meta: &meta})
}

func (s *Store) LoadSession(id string) (*StoredSession, error) {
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
					entry.Timestamp = rec.TS
				}
				if entry.Timestamp.After(ss.Meta.UpdatedAt) {
					ss.Meta.UpdatedAt = entry.Timestamp
				}
				ss.Messages = append(ss.Messages, entry)
			}
			if rec.Compaction != nil {
				cp := *rec.Compaction
				if cp.Timestamp.IsZero() {
					cp.Timestamp = rec.TS
				}
				if cp.Timestamp.After(ss.Meta.UpdatedAt) {
					ss.Meta.UpdatedAt = cp.Timestamp
				}
				ss.Compactions = append(ss.Compactions, cp)
			}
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
	if ss.Meta.UpdatedAt.IsZero() {
		ss.Meta.UpdatedAt = ss.Meta.CreatedAt
	}
	return ss, nil
}

func (s *Store) ListSessions() ([]SessionMeta, error) {
	entries, err := os.ReadDir(s.SessionsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return []SessionMeta{}, nil
		}
		return nil, fmt.Errorf("read sessions dir: %w", err)
	}
	out := make([]SessionMeta, 0, len(entries))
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
		out = append(out, ss.Meta)
	}
	return out, nil
}
