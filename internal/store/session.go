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
	"sort"
	"strings"
	"time"

	"goru/internal/llm"
)

// SessionMeta stores persisted metadata for a session.
type SessionMeta struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Workdir      string    `json:"workdir,omitempty"`
	Model        string    `json:"model,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	MessageCount int       `json:"message_count"`
}

// MessageEntry extends llm.Message with persisted execution metadata.
type MessageEntry struct {
	llm.Message
	IsError    bool      `json:"is_error,omitempty"`
	DurationMs int64     `json:"duration_ms,omitempty"`
	Timestamp  time.Time `json:"ts,omitempty"`
}

// StoredSession holds a session's metadata and full message history.
type StoredSession struct {
	Meta     SessionMeta
	Messages []MessageEntry
}

type jsonlRecord struct {
	Type    string        `json:"type"`
	Meta    *SessionMeta  `json:"meta,omitempty"`
	Message *MessageEntry `json:"message,omitempty"`
	TS      time.Time     `json:"ts,omitempty"`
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

// CreateSession writes the initial metadata record for a new session.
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

	rec := jsonlRecord{
		Type: "meta",
		Meta: &meta,
		TS:   time.Now().UTC(),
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

// UpdateSessionMeta appends an updated metadata snapshot to the session JSONL file.
func (s *Store) UpdateSessionMeta(id string, meta SessionMeta) error {
	if meta.ID == "" {
		meta.ID = id
	}
	if meta.ID != id {
		return fmt.Errorf("session id mismatch: %q != %q", id, meta.ID)
	}
	p, err := s.sessionPath(id)
	if err != nil {
		return err
	}

	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()

	rec := jsonlRecord{
		Type: "meta",
		Meta: &meta,
		TS:   time.Now().UTC(),
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal session meta: %w", err)
	}
	line = append(line, '\n')

	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open session file %s: %w", p, err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("append session meta %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close session file %s: %w", p, err)
	}
	return nil
}

// AppendMessages appends one or more message entries to the session JSONL file in a single open.
func (s *Store) AppendMessages(id string, entries ...MessageEntry) error {
	if len(entries) == 0 {
		return nil
	}
	p, err := s.sessionPath(id)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	now := time.Now().UTC()
	for i := range entries {
		entry := entries[i]
		if entry.Timestamp.IsZero() {
			entry.Timestamp = now
		}
		rec := jsonlRecord{
			Type:    "message",
			Message: &entry,
			TS:      entry.Timestamp,
		}
		line, err := json.Marshal(rec)
		if err != nil {
			return fmt.Errorf("marshal message entry: %w", err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}

	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()

	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open session file %s: %w", p, err)
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return fmt.Errorf("append session messages %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close session file %s: %w", p, err)
	}
	return nil
}

// LoadSession reads a session JSONL file using bufio.Reader (no 64KB line limit).
// A corrupt/truncated final line at EOF is ignored with a warning log.
func (s *Store) LoadSession(id string) (*StoredSession, error) {
	p, err := s.sessionPath(id)
	if err != nil {
		return nil, err
	}

	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()

	return loadSessionFile(id, p, true)
}

func loadSessionFile(id, path string, includeMessages bool) (*StoredSession, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	reader := bufio.NewReader(f)
	ss := &StoredSession{
		Meta: SessionMeta{ID: id},
	}
	if includeMessages {
		ss.Messages = []MessageEntry{}
	}

	msgCount := 0
	var lastMsgTS time.Time
	lineNo := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		lineNo++
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var rec jsonlRecord
			if err := json.Unmarshal(trimmed, &rec); err != nil {
				if errors.Is(readErr, io.EOF) {
					log.Printf("warning: ignoring truncated trailing line in session %s (line %d): %v", id, lineNo, err)
					break
				}
				return nil, fmt.Errorf("parse session %s line %d: %w", id, lineNo, err)
			}
			switch rec.Type {
			case "meta":
				if rec.Meta != nil {
					ss.Meta = *rec.Meta
					if ss.Meta.ID == "" {
						ss.Meta.ID = id
					}
				}
			case "message":
				if rec.Message != nil {
					msgCount++
					ts := rec.Message.Timestamp
					if ts.IsZero() {
						ts = rec.TS
					}
					if ts.After(lastMsgTS) {
						lastMsgTS = ts
					}
					if includeMessages {
						ss.Messages = append(ss.Messages, *rec.Message)
					}
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("read session %s: %w", id, readErr)
		}
	}

	ss.Meta.MessageCount = msgCount
	if lastMsgTS.After(ss.Meta.UpdatedAt) {
		ss.Meta.UpdatedAt = lastMsgTS
	}
	if ss.Meta.UpdatedAt.IsZero() {
		ss.Meta.UpdatedAt = ss.Meta.CreatedAt
	}
	return ss, nil
}

// ListSessions scans sessions/*.jsonl and returns metadata sorted by UpdatedAt desc.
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
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		id := strings.TrimSuffix(name, ".jsonl")
		if !isValidSessionID(id) {
			continue
		}
		p := filepath.Join(s.SessionsDir(), name)
		mu := s.sessionLock(id)
		mu.Lock()
		ss, loadErr := loadSessionFile(id, p, false)
		mu.Unlock()
		if loadErr != nil {
			log.Printf("warning: skipping unreadable session %s: %v", id, loadErr)
			continue
		}
		out = append(out, ss.Meta)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// DeleteSession deletes a session's JSONL file from disk.
func (s *Store) DeleteSession(id string) error {
	p, err := s.sessionPath(id)
	if err != nil {
		return err
	}
	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()

	if err := os.Remove(p); err != nil {
		return err
	}
	return nil
}
