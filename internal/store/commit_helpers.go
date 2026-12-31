package store

import (
	"fmt"
	"time"
)

func (s *Store) AppendMessages(id string, entries ...MessageEntry) error {
	if len(entries) == 0 {
		return nil
	}
	return s.AppendCommit(id, Commit{Messages: entries})
}

func (s *Store) AppendTurn(id string, meta *SessionMeta, entries ...MessageEntry) error {
	if meta != nil && meta.ID != "" && meta.ID != id {
		return fmt.Errorf("session id mismatch: %q != %q", id, meta.ID)
	}
	if len(entries) == 0 {
		return nil
	}
	now := time.Now().UTC()
	commit := Commit{Messages: entries}
	if meta != nil {
		metaCopy := *meta
		metaCopy.ID = id
		commit.Meta = &metaCopy
	}
	_ = now
	return s.AppendCommit(id, commit)
}

func (s *Store) AppendCompaction(id string, entry CompactionEntry) error {
	return s.AppendCommit(id, Commit{Compaction: &entry})
}
