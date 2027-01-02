package session

import (
	"context"
	"slices"
	"sync"

	"goru/core/record"
)

type Store interface {
	Load(ctx context.Context) ([]record.Record, error)
	Commit(ctx context.Context, rec record.Record) error
}

type memoryStore struct {
	mu      sync.Mutex
	records []record.Record
}

func MemoryStore() Store {
	return &memoryStore{}
}

func (m *memoryStore) Load(context.Context) ([]record.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.records), nil
}

func (m *memoryStore) Commit(_ context.Context, rec record.Record) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records = append(m.records, rec)
	return nil
}
