package store

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"goru/internal/record"
)

const sessionSchemaVersion = record.SchemaVersion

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

type StoredSession struct {
	Meta    SessionMeta
	Records []record.Record
}

const tailScanChunkBytes = 64 << 10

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

func metaFromRecord(m record.Meta) SessionMeta {
	return SessionMeta{
		ID:        m.ID,
		Title:     m.Title,
		Workdir:   m.Workdir,
		Model:     m.Model,
		Shell:     m.Shell,
		ParentID:  m.Parent,
		Depth:     m.Depth,
		Agent:     m.Agent,
		CreatedAt: m.CreatedAt,
	}
}

func metaToRecord(m SessionMeta, schema *int) record.Meta {
	return record.Meta{
		Schema:    schema,
		ID:        m.ID,
		Title:     m.Title,
		Workdir:   m.Workdir,
		Model:     m.Model,
		Shell:     m.Shell,
		Parent:    m.ParentID,
		Depth:     m.Depth,
		Agent:     m.Agent,
		CreatedAt: m.CreatedAt,
	}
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
	schema := sessionSchemaVersion
	rec := record.Record{
		Kind: record.KindMeta,
		TS:   meta.CreatedAt,
		Meta: ptrMeta(metaToRecord(meta, &schema)),
	}
	line, err := record.Encode(rec)
	if err != nil {
		return fmt.Errorf("marshal session meta: %w", err)
	}
	line = append(line, '\n')

	mu := s.sessionLock(meta.ID)
	mu.Lock()
	defer mu.Unlock()

	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create session file %s: %w", p, err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		s.clearAppendState(meta.ID)
		return fmt.Errorf("write session file %s: %w", p, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		s.clearAppendState(meta.ID)
		return fmt.Errorf("sync session file %s: %w", p, err)
	}
	writtenInfo, statErr := f.Stat()
	if err := f.Close(); err != nil {
		s.clearAppendState(meta.ID)
		return fmt.Errorf("close session file %s: %w", p, err)
	}
	if err := syncDir(s.SessionsDir()); err != nil {
		s.clearAppendState(meta.ID)
		return err
	}
	s.cacheCreatedSession(meta.ID, rec, writtenInfo, statErr)
	return nil
}

func (s *Store) cacheCreatedSession(id string, rec record.Record, info os.FileInfo, infoErr error) {
	if infoErr != nil {
		s.clearAppendState(id)
		return
	}
	var validation sessionValidation
	validation.id = id
	if _, err := validation.apply(rec, 0); err != nil {
		s.clearAppendState(id)
		return
	}
	s.setAppendState(id, appendState{info: info, seq: 1, validation: validation})
}

func ptrMeta(meta record.Meta) *record.Meta {
	return &meta
}

type sessionValidation struct {
	id       string
	seenMeta bool
	headMeta record.Meta
	sequence record.SequenceValidator
}

func (v sessionValidation) clone() sessionValidation {
	out := v
	out.sequence = v.sequence.Clone()
	return out
}

func (v *sessionValidation) apply(rec record.Record, seq int) (record.Record, error) {
	if !v.seenMeta {
		if rec.Kind != record.KindMeta || rec.Meta == nil || rec.Meta.Schema == nil {
			return record.Record{}, fmt.Errorf("first record must be schema %d meta", sessionSchemaVersion)
		}
		if *rec.Meta.Schema != sessionSchemaVersion {
			return record.Record{}, fmt.Errorf("unsupported schema %d (want %d)", *rec.Meta.Schema, sessionSchemaVersion)
		}
		if rec.Meta.ID != v.id {
			return record.Record{}, fmt.Errorf("session id mismatch: %q != %q", rec.Meta.ID, v.id)
		}
		shell, err := normalizeSessionShell(rec.Meta.Shell)
		if err != nil {
			return record.Record{}, err
		}
		rec.Meta.Shell = shell
		v.headMeta = *rec.Meta
		v.seenMeta = true
	} else if rec.Kind == record.KindMeta {
		if rec.Meta.Schema != nil {
			return record.Record{}, errors.New("schema is only allowed on line 0")
		}
		if rec.Meta.ID != v.headMeta.ID {
			return record.Record{}, fmt.Errorf("session id mismatch: %q != %q", rec.Meta.ID, v.headMeta.ID)
		}
		if !rec.Meta.CreatedAt.Equal(v.headMeta.CreatedAt) {
			return record.Record{}, fmt.Errorf("meta created_at mismatch: %v != %v", rec.Meta.CreatedAt, v.headMeta.CreatedAt)
		}
		shell, err := normalizeSessionShell(rec.Meta.Shell)
		if err != nil {
			return record.Record{}, err
		}
		rec.Meta.Shell = shell
	}
	if rec.Kind == record.KindCompaction && rec.Compaction.FirstKept > seq {
		return record.Record{}, fmt.Errorf("compaction first_kept %d exceeds record seq %d", rec.Compaction.FirstKept, seq)
	}
	if err := v.sequence.Apply(rec); err != nil {
		return record.Record{}, err
	}
	return rec, nil
}

func scanSessionForAppend(id string, f *os.File) (int, sessionValidation, error) {
	validation := sessionValidation{id: id}
	info, err := f.Stat()
	if err != nil {
		return 0, validation, fmt.Errorf("stat session file %s: %w", f.Name(), err)
	}
	if info.Size() == 0 {
		return 0, validation, fmt.Errorf("session file %s is missing schema %d meta record", f.Name(), sessionSchemaVersion)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, validation, fmt.Errorf("seek session file %s: %w", f.Name(), err)
	}
	reader := bufio.NewReader(f)
	seq := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return 0, validation, fmt.Errorf("read session file %s: %w", f.Name(), readErr)
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return 0, validation, fmt.Errorf("session file %s line %d: blank line", f.Name(), seq+1)
		}
		rec, err := record.Decode(trimmed)
		if err != nil {
			return 0, validation, fmt.Errorf("session file %s line %d: %w", f.Name(), seq+1, err)
		}
		if _, err := validation.apply(rec, seq); err != nil {
			return 0, validation, fmt.Errorf("session file %s line %d: %w", f.Name(), seq+1, err)
		}
		seq++
	}
	if !validation.seenMeta {
		if err := repairTornTail(f); err != nil {
			return 0, validation, err
		}
		return 0, validation, fmt.Errorf("session file %s is missing schema %d meta record", f.Name(), sessionSchemaVersion)
	}
	return seq, validation, nil
}

func (s *Store) AppendRecord(id string, rec record.Record) (record.Record, int, error) {
	p, err := s.sessionPath(id)
	if err != nil {
		return record.Record{}, 0, err
	}
	if rec.TS.IsZero() {
		rec.TS = time.Now().UTC()
	}
	if rec.Kind == record.KindMeta && rec.Meta != nil {
		if rec.Meta.Schema != nil {
			return record.Record{}, 0, errors.New("schema is only allowed on the first meta record")
		}
		metaCopy := *rec.Meta
		shell, err := normalizeSessionShell(metaCopy.Shell)
		if err != nil {
			return record.Record{}, 0, err
		}
		metaCopy.Shell = shell
		rec.Meta = &metaCopy
	}
	if err := rec.Validate(); err != nil {
		return record.Record{}, 0, fmt.Errorf("invalid record: %w", err)
	}
	line, err := record.Encode(rec)
	if err != nil {
		return record.Record{}, 0, fmt.Errorf("marshal session record: %w", err)
	}
	line = append(line, '\n')

	mu := s.sessionLock(id)
	mu.Lock()
	defer mu.Unlock()
	f, err := os.OpenFile(p, os.O_RDWR, 0o600)
	if err != nil {
		s.clearAppendState(id)
		return record.Record{}, 0, fmt.Errorf("open session file %s: %w", p, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		s.clearAppendState(id)
		return record.Record{}, 0, fmt.Errorf("stat session file %s: %w", p, err)
	}
	var seq int
	var validation sessionValidation
	if cached, ok := s.appendStateFor(id); ok && sameFileIdentity(cached.info, info) {
		working := cached.validation.clone()
		validated, err := working.apply(rec, cached.seq)
		if err != nil {
			_ = f.Close()
			return record.Record{}, 0, err
		}
		seq = cached.seq
		validation = working
		rec = validated
	} else {
		scannedSeq, scannedValidation, err := scanSessionForAppend(id, f)
		if err != nil {
			_ = f.Close()
			s.clearAppendState(id)
			return record.Record{}, 0, err
		}
		working := scannedValidation.clone()
		validated, err := working.apply(rec, scannedSeq)
		if err != nil {
			s.setAppendState(id, appendState{info: info, seq: scannedSeq, validation: scannedValidation})
			_ = f.Close()
			return record.Record{}, 0, err
		}
		seq = scannedSeq
		validation = working
		rec = validated
	}
	if err := repairTornTail(f); err != nil {
		_ = f.Close()
		s.clearAppendState(id)
		return record.Record{}, 0, err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		s.clearAppendState(id)
		return record.Record{}, 0, fmt.Errorf("seek session file %s: %w", p, err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		s.clearAppendState(id)
		return record.Record{}, 0, fmt.Errorf("append session record %s: %w", p, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		s.clearAppendState(id)
		return record.Record{}, 0, fmt.Errorf("sync session file %s: %w", p, err)
	}
	writtenInfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		s.clearAppendState(id)
		return record.Record{}, 0, fmt.Errorf("stat session file %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		s.clearAppendState(id)
		return record.Record{}, 0, fmt.Errorf("close session file %s: %w", p, err)
	}
	s.setAppendState(id, appendState{info: writtenInfo, seq: seq + 1, validation: validation})
	return rec, seq, nil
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

func loadSessionFile(id, path string) (*StoredSession, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	reader := bufio.NewReader(f)
	ss := &StoredSession{Records: []record.Record{}}
	validation := sessionValidation{id: id}
	lineNo := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			if len(bytes.TrimSpace(line)) > 0 {
				log.Printf("warning: dropping the unterminated last record of session %s on line %d; loaded %d records before it", id, lineNo+1, len(ss.Records))
			}
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("read session %s: %w", id, readErr)
		}
		seq := lineNo
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return nil, fmt.Errorf("session %s line %d: blank line", id, lineNo+1)
		}
		rec, err := record.Decode(trimmed)
		if err != nil {
			return nil, fmt.Errorf("session %s line %d: %w", id, lineNo+1, err)
		}
		rec, err = validation.apply(rec, seq)
		if err != nil {
			return nil, fmt.Errorf("session %s line %d: %w", id, lineNo+1, err)
		}
		if rec.Kind == record.KindMeta {
			ss.Meta = metaFromRecord(*rec.Meta)
		}
		ss.Records = append(ss.Records, rec)
		lineNo++
	}
	if !validation.seenMeta {
		return nil, fmt.Errorf("session %s: missing schema %d meta record", id, sessionSchemaVersion)
	}
	ss.Meta.CreatedAt = validation.headMeta.CreatedAt
	ss.Meta.UpdatedAt = ss.Records[len(ss.Records)-1].TS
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
