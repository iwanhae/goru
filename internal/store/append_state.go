package store

import "os"

type appendState struct {
	info       os.FileInfo
	seq        int
	validation sessionValidation
}

func sameFileIdentity(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return false
	}
	if !os.SameFile(a, b) {
		return false
	}
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (s *Store) appendStateFor(id string) (appendState, bool) {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	state, ok := s.appendStates[id]
	return state, ok
}

func (s *Store) setAppendState(id string, state appendState) {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	if s.appendStates == nil {
		s.appendStates = make(map[string]appendState)
	}
	s.appendStates[id] = state
}

func (s *Store) clearAppendState(id string) {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	delete(s.appendStates, id)
}
