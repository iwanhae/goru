package jsonl

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"goru/core/record"
)

type Store struct {
	path string

	mu              sync.Mutex
	pendingTruncate *int64
	needsNewline    bool
}

func New(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("jsonl store: path is required")
	}
	return &Store{path: path}, nil
}

func (s *Store) Path() string {
	return s.path
}

func (s *Store) Load(_ context.Context) ([]record.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.Open(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.pendingTruncate = nil
			s.needsNewline = false
			return nil, nil
		}
		return nil, fmt.Errorf("jsonl store: open %s: %w", s.path, err)
	}
	defer func() { _ = f.Close() }()

	records, validEnd, hadTorn, missingNL, err := readRecords(f, s.path)
	if err != nil {
		return nil, err
	}
	if hadTorn {
		end := validEnd
		s.pendingTruncate = &end
		s.needsNewline = false
	} else {
		s.pendingTruncate = nil
		s.needsNewline = missingNL
	}
	return records, nil
}

func (s *Store) Commit(_ context.Context, rec record.Record) error {
	raw, err := record.Encode(rec)
	if err != nil {
		return fmt.Errorf("jsonl store: encode record: %w", err)
	}
	raw = append(raw, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("jsonl store: create dir %s: %w", dir, err)
	}

	_, statErr := os.Stat(s.path)
	existed := statErr == nil

	if s.pendingTruncate != nil {
		f, err := os.OpenFile(s.path, os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("jsonl store: open for truncate %s: %w", s.path, err)
		}
		truncErr := f.Truncate(*s.pendingTruncate)
		syncErr := f.Sync()
		closeErr := f.Close()
		if truncErr != nil {
			return fmt.Errorf("jsonl store: truncate %s: %w", s.path, truncErr)
		}
		if syncErr != nil {
			return fmt.Errorf("jsonl store: sync after truncate %s: %w", s.path, syncErr)
		}
		if closeErr != nil {
			return fmt.Errorf("jsonl store: close after truncate %s: %w", s.path, closeErr)
		}
		s.pendingTruncate = nil
	}

	payload := raw
	if s.needsNewline {
		payload = append([]byte{'\n'}, raw...)
	}

	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("jsonl store: open %s: %w", s.path, err)
	}
	_, writeErr := f.Write(payload)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		return fmt.Errorf("jsonl store: write %s: %w", s.path, writeErr)
	}
	if syncErr != nil {
		return fmt.Errorf("jsonl store: sync %s: %w", s.path, syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("jsonl store: close %s: %w", s.path, closeErr)
	}
	s.needsNewline = false
	if !existed {
		if err := syncDir(dir); err != nil {
			return err
		}
	}
	return nil
}

func readRecords(r io.Reader, path string) ([]record.Record, int64, bool, bool, error) {
	reader := bufio.NewReader(r)
	var records []record.Record
	var offset int64
	lineNum := 0

	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, 0, false, false, fmt.Errorf("jsonl store: read %s: %w", path, err)
		}
		if len(line) == 0 && errors.Is(err, io.EOF) {
			break
		}
		lineNum++
		hasNewline := len(line) > 0 && line[len(line)-1] == '\n'
		trimmed := bytes.TrimSpace(line)
		if !hasNewline {
			if len(trimmed) == 0 {
				break
			}
			rec, decErr := record.Decode(trimmed)
			if decErr != nil {
				log.Printf("warning: jsonl store: dropping incomplete torn trailing line %d in %s: %v", lineNum, path, decErr)
				return records, offset, true, false, nil
			}
			records = append(records, rec)
			offset += int64(len(line))
			return records, offset, false, true, nil
		}
		if len(trimmed) == 0 {
			offset += int64(len(line))
			if errors.Is(err, io.EOF) {
				break
			}
			continue
		}
		rec, decErr := record.Decode(trimmed)
		if decErr != nil {
			return nil, 0, false, false, fmt.Errorf("jsonl store: %s line %d: %w", path, lineNum, decErr)
		}
		records = append(records, rec)
		offset += int64(len(line))
		if errors.Is(err, io.EOF) {
			break
		}
	}
	return records, offset, false, false, nil
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("jsonl store: open dir %s for sync: %w", dir, err)
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return fmt.Errorf("jsonl store: sync dir %s: %w", dir, syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("jsonl store: close dir %s: %w", dir, closeErr)
	}
	return nil
}
