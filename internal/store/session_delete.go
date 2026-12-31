package store

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
)

func (s *Store) DeleteSession(id string) error {
	return s.DeleteSessions([]string{id})
}

func (s *Store) DeleteSessions(ids []string) error {
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	slices.Sort(unique)
	type stagedFile struct {
		id   string
		src  string
		tmp  string
		mu   *sync.Mutex
		data []byte
		mode os.FileMode
	}
	staged := make([]stagedFile, 0, len(unique))
	unlockAll := func() {
		for i := len(staged) - 1; i >= 0; i-- {
			s.deleteSessionLock(staged[i].id, staged[i].mu)
			staged[i].mu.Unlock()
		}
	}
	rollback := func() {
		for i := len(staged) - 1; i >= 0; i-- {
			if staged[i].tmp != "" {
				_ = os.Rename(staged[i].tmp, staged[i].src)
			}
		}
		unlockAll()
	}
	for _, id := range unique {
		src, err := s.sessionPath(id)
		if err != nil {
			rollback()
			return err
		}
		mu := s.sessionLock(id)
		mu.Lock()
		staged = append(staged, stagedFile{id: id, src: src, mu: mu})
	}
	missing := 0
	for i := range staged {
		entry := &staged[i]
		info, err := os.Stat(entry.src)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				missing++
				continue
			}
			rollback()
			return fmt.Errorf("stat session file %s: %w", entry.src, err)
		}
		if !info.Mode().IsRegular() {
			rollback()
			return fmt.Errorf("session path %s is not a regular file", entry.src)
		}
		data, err := os.ReadFile(entry.src)
		if err != nil {
			rollback()
			return fmt.Errorf("read session file %s: %w", entry.src, err)
		}
		entry.data = data
		entry.mode = info.Mode().Perm()
		entry.tmp = entry.src + ".deleting"
		if err := os.Rename(entry.src, entry.tmp); err != nil {
			entry.tmp = ""
			rollback()
			return fmt.Errorf("stage session file %s: %w", entry.src, err)
		}
	}
	for i := range staged {
		entry := &staged[i]
		if entry.tmp == "" {
			continue
		}
		if err := os.Remove(entry.tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			restoreErr := error(nil)
			for j := 0; j < i; j++ {
				prev := &staged[j]
				if prev.tmp == "" {
					continue
				}
				if writeErr := os.WriteFile(prev.src, prev.data, prev.mode); writeErr != nil && restoreErr == nil {
					restoreErr = writeErr
				}
			}
			for j := i; j < len(staged); j++ {
				rest := &staged[j]
				if rest.tmp == "" {
					continue
				}
				if renameErr := os.Rename(rest.tmp, rest.src); renameErr != nil && restoreErr == nil {
					restoreErr = renameErr
				}
			}
			unlockAll()
			if restoreErr != nil {
				return fmt.Errorf("remove session file %s: %w", entry.tmp, errors.Join(err, restoreErr))
			}
			return fmt.Errorf("remove session file %s: %w", entry.tmp, err)
		}
	}
	unlockAll()
	if missing == len(staged) {
		return os.ErrNotExist
	}
	return nil
}
