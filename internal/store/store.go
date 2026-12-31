package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	defaultHomeEnv   = "GORU_HOME"
	defaultDirName   = ".goru"
	configFileName   = "config.json"
	sessionsDirName  = "sessions"
	shellSpillRelDir = "tmp/shell"
)

func DefaultHomeDir() (string, error) {
	if v := strings.TrimSpace(os.Getenv(defaultHomeEnv)); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, defaultDirName), nil
}

type Store struct {
	homeDir      string
	locksMu      sync.Mutex
	sessionLocks map[string]*sync.Mutex
}

func Open(homeDir string) (*Store, error) {
	if strings.TrimSpace(homeDir) == "" {
		return nil, fmt.Errorf("store: home directory is required")
	}
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return nil, fmt.Errorf("resolve store home dir: %w", err)
	}

	s := &Store{
		homeDir:      absHome,
		sessionLocks: make(map[string]*sync.Mutex),
	}

	for _, dir := range []string{s.homeDir, s.SessionsDir(), s.ShellSpillDir()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create store dir %s: %w", dir, err)
		}
	}
	if err := s.recoverStagedDeletes(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) recoverStagedDeletes() error {
	entries, err := os.ReadDir(s.SessionsDir())
	if err != nil {
		return fmt.Errorf("read sessions dir: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".jsonl.deleting") {
			continue
		}
		id := strings.TrimSuffix(name, ".jsonl.deleting")
		if !isValidSessionID(id) {
			continue
		}
		staged := filepath.Join(s.SessionsDir(), name)
		original := filepath.Join(s.SessionsDir(), id+".jsonl")
		if _, statErr := os.Stat(original); statErr == nil {
			if err := os.Remove(staged); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove stale staged session %s: %w", staged, err)
			}
			continue
		}
		if err := os.Rename(staged, original); err != nil {
			return fmt.Errorf("restore staged session %s: %w", staged, err)
		}
	}
	return nil
}

func (s *Store) HomeDir() string {
	return s.homeDir
}

func (s *Store) ConfigPath() string {
	return filepath.Join(s.homeDir, configFileName)
}

func (s *Store) SessionsDir() string {
	return filepath.Join(s.homeDir, sessionsDirName)
}

func (s *Store) ShellSpillDir() string {
	return filepath.Join(s.homeDir, filepath.FromSlash(shellSpillRelDir))
}

func (s *Store) sessionLock(id string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	mu, ok := s.sessionLocks[id]
	if !ok {
		mu = &sync.Mutex{}
		s.sessionLocks[id] = mu
	}
	return mu
}

func (s *Store) deleteSessionLock(id string, mu *sync.Mutex) {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	if s.sessionLocks[id] == mu {
		delete(s.sessionLocks, id)
	}
}
