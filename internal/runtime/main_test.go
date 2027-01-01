package runtime

import (
	"fmt"
	"os"
	"testing"

	"goru/internal/store"
)

func loadStoredSession(st *store.Store, id string) (*store.StoredSession, error) {
	sessions, err := st.LoadSessions()
	if err != nil {
		return nil, err
	}
	for _, session := range sessions {
		if session.Meta.ID == id {
			return session, nil
		}
	}
	return nil, fmt.Errorf("session %q not found", id)
}

func TestMain(m *testing.M) {
	if _, err := requireCoverage(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}
