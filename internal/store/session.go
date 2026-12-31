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

type SubagentEventType string

const (
	SubagentEventQueued    SubagentEventType = "queued"
	SubagentEventStarted   SubagentEventType = "started"
	SubagentEventFinished  SubagentEventType = "finished"
	SubagentEventDelivered SubagentEventType = "delivered"
)

type SubagentEvent struct {
	Type        SubagentEventType    `json:"type"`
	RunID       string               `json:"run_id"`
	Message     string               `json:"message,omitempty"`
	Status      SubagentResultStatus `json:"status,omitempty"`
	Content     string               `json:"content,omitempty"`
	OutputBytes int                  `json:"output_bytes,omitempty"`
	Truncated   bool                 `json:"truncated,omitempty"`
	Error       string               `json:"error,omitempty"`
	Timestamp   time.Time            `json:"ts"`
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

const (
	recordTypeMeta          = "meta"
	recordTypeMessage       = "message"
	recordTypeMessages      = "messages"
	recordTypeTurn          = "turn"
	recordTypeCompaction    = "compaction"
	recordTypeSubagentEvent = "subagent_event"
)

const tailScanChunkBytes = 64 << 10

type StoredSession struct {
	Meta           SessionMeta
	Messages       []MessageEntry
	Compactions    []CompactionEntry
	SubagentEvents []SubagentEvent
}

type jsonlRecord struct {
	Type          string           `json:"type"`
	Meta          *SessionMeta     `json:"meta,omitempty"`
	Message       *MessageEntry    `json:"message,omitempty"`
	Messages      []MessageEntry   `json:"messages,omitempty"`
	Compaction    *CompactionEntry `json:"compaction,omitempty"`
	SubagentEvent *SubagentEvent   `json:"subagent_event,omitempty"`
	TS            time.Time        `json:"ts,omitempty"`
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

	rec, err := metaRecord(meta.ID, meta, time.Now().UTC())
	if err != nil {
		return err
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

func (s *Store) appendRecords(id string, records ...jsonlRecord) error {
	if len(records) == 0 {
		return nil
	}
	p, err := s.sessionPath(id)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	for _, rec := range records {
		line, err := json.Marshal(rec)
		if err != nil {
			return fmt.Errorf("marshal session record %q: %w", rec.Type, err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}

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
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return fmt.Errorf("append session records %s: %w", p, err)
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

func metaRecord(id string, meta SessionMeta, now time.Time) (jsonlRecord, error) {
	if meta.ID != "" && meta.ID != id {
		return jsonlRecord{}, fmt.Errorf("session id mismatch: %q != %q", id, meta.ID)
	}
	if meta.ID == "" {
		meta.ID = id
	}
	return jsonlRecord{
		Type: recordTypeMeta,
		Meta: &meta,
		TS:   now,
	}, nil
}

func messagesRecord(entries []MessageEntry, now time.Time) jsonlRecord {
	stamped := make([]MessageEntry, len(entries))
	for i, entry := range entries {
		if entry.Timestamp.IsZero() {
			entry.Timestamp = now
		}
		stamped[i] = entry
	}
	return jsonlRecord{
		Type:     recordTypeMessages,
		Messages: stamped,
		TS:       stamped[0].Timestamp,
	}
}

func (s *Store) UpdateSessionMeta(id string, meta SessionMeta) error {
	rec, err := metaRecord(id, meta, time.Now().UTC())
	if err != nil {
		return err
	}
	return s.appendRecords(id, rec)
}

func (s *Store) AppendMessages(id string, entries ...MessageEntry) error {
	if len(entries) == 0 {
		return nil
	}
	return s.appendRecords(id, messagesRecord(entries, time.Now().UTC()))
}

func turnRecord(id string, meta SessionMeta, entries []MessageEntry, now time.Time) (jsonlRecord, error) {
	if meta.ID != "" && meta.ID != id {
		return jsonlRecord{}, fmt.Errorf("session id mismatch: %q != %q", id, meta.ID)
	}
	if meta.ID == "" {
		meta.ID = id
	}
	stamped := make([]MessageEntry, len(entries))
	for i, entry := range entries {
		if entry.Timestamp.IsZero() {
			entry.Timestamp = now
		}
		stamped[i] = entry
	}
	return jsonlRecord{
		Type:     recordTypeTurn,
		Meta:     &meta,
		Messages: stamped,
		TS:       stamped[0].Timestamp,
	}, nil
}

func (s *Store) AppendTurn(id string, meta *SessionMeta, entries ...MessageEntry) error {
	if len(entries) == 0 {
		return nil
	}
	now := time.Now().UTC()
	if meta != nil {
		rec, err := turnRecord(id, *meta, entries, now)
		if err != nil {
			return err
		}
		return s.appendRecords(id, rec)
	}
	return s.appendRecords(id, messagesRecord(entries, now))
}

func (s *Store) AppendCompaction(id string, entry CompactionEntry) error {
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	return s.appendRecords(id, jsonlRecord{
		Type:       recordTypeCompaction,
		Compaction: &entry,
		TS:         entry.Timestamp,
	})
}

func (s *Store) AppendSubagentEvents(id string, events ...SubagentEvent) error {
	if len(events) == 0 {
		return nil
	}
	now := time.Now().UTC()
	records := make([]jsonlRecord, len(events))
	for i, ev := range events {
		if ev.Timestamp.IsZero() {
			ev.Timestamp = now
		}
		evCopy := ev
		records[i] = jsonlRecord{
			Type:          recordTypeSubagentEvent,
			SubagentEvent: &evCopy,
			TS:            evCopy.Timestamp,
		}
	}
	return s.appendRecords(id, records...)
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

func loadSessionFile(id, path string) (*StoredSession, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	reader := bufio.NewReader(f)
	ss := &StoredSession{
		Meta:           SessionMeta{ID: id},
		Messages:       []MessageEntry{},
		Compactions:    []CompactionEntry{},
		SubagentEvents: []SubagentEvent{},
	}

	var lastMsgTS time.Time
	addMessage := func(entry *MessageEntry, fallbackTS time.Time) {
		ts := entry.Timestamp
		if ts.IsZero() {
			ts = fallbackTS
		}
		if ts.After(lastMsgTS) {
			lastMsgTS = ts
		}
		entry.Timestamp = ts
		ss.Messages = append(ss.Messages, *entry)
	}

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
		var rec jsonlRecord
		if err := json.Unmarshal(trimmed, &rec); err != nil {
			log.Printf("warning: stopping session %s at corrupt record on line %d; loaded %d messages before it: %v", id, lineNo, len(ss.Messages), err)
			break
		}
		switch rec.Type {
		case recordTypeMeta:
			if rec.Meta != nil {
				ss.Meta = *rec.Meta
				if ss.Meta.ID == "" {
					ss.Meta.ID = id
				}
			}
		case recordTypeMessage:
			if rec.Message != nil {
				addMessage(rec.Message, rec.TS)
			}
		case recordTypeMessages:
			for i := range rec.Messages {
				addMessage(&rec.Messages[i], rec.TS)
			}
		case recordTypeTurn:
			if rec.Meta != nil {
				ss.Meta = *rec.Meta
				if ss.Meta.ID == "" {
					ss.Meta.ID = id
				}
			}
			if rec.Message != nil {
				addMessage(rec.Message, rec.TS)
			}
			for i := range rec.Messages {
				addMessage(&rec.Messages[i], rec.TS)
			}
		case recordTypeCompaction:
			if rec.Compaction != nil {
				ts := rec.Compaction.Timestamp
				if ts.IsZero() {
					ts = rec.TS
				}
				if ts.After(lastMsgTS) {
					lastMsgTS = ts
				}
				rec.Compaction.Timestamp = ts
				ss.Compactions = append(ss.Compactions, *rec.Compaction)
			}
		case recordTypeSubagentEvent:
			if rec.SubagentEvent != nil {
				ts := rec.SubagentEvent.Timestamp
				if ts.IsZero() {
					ts = rec.TS
				}
				if ts.After(lastMsgTS) {
					lastMsgTS = ts
				}
				rec.SubagentEvent.Timestamp = ts
				ss.SubagentEvents = append(ss.SubagentEvents, *rec.SubagentEvent)
			}
		}
	}

	if lastMsgTS.After(ss.Meta.UpdatedAt) {
		ss.Meta.UpdatedAt = lastMsgTS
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
		ss, loadErr := loadSessionFile(id, p)
		mu.Unlock()
		if loadErr != nil {
			log.Printf("warning: skipping unreadable session %s: %v", id, loadErr)
			continue
		}
		out = append(out, ss.Meta)
	}
	return out, nil
}

func (s *Store) DeleteSession(id string) error {
	p, err := s.sessionPath(id)
	if err != nil {
		return err
	}
	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()

	err = os.Remove(p)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		s.deleteSessionLock(id, mu)
	}
	return err
}
