package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultHomeEnv  = "GORU_HOME"
	defaultDirName  = ".goru"
	configFileName  = "config.json"
	sessionsDirName = "sessions"
	bashSpillRelDir = "tmp/bash"
)

// DefaultHomeDir returns GORU_HOME if set, otherwise $HOME/.goru.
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

// Store manages persistent state under a goru home directory.
type Store struct {
	homeDir      string
	locksMu      sync.Mutex
	sessionLocks map[string]*sync.Mutex
}

// Open initializes the directory layout under homeDir and returns a Store.
func Open(homeDir string) (*Store, error) {
	if strings.TrimSpace(homeDir) == "" {
		return nil, fmt.Errorf("store home directory is required")
	}
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return nil, fmt.Errorf("resolve store home dir: %w", err)
	}

	s := &Store{
		homeDir:      absHome,
		sessionLocks: make(map[string]*sync.Mutex),
	}

	for _, dir := range []string{s.homeDir, s.SessionsDir(), s.BashSpillDir()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create store dir %s: %w", dir, err)
		}
	}

	return s, nil
}

// HomeDir returns the absolute path of the goru home directory.
func (s *Store) HomeDir() string {
	return s.homeDir
}

// ConfigPath returns the path to config.json.
func (s *Store) ConfigPath() string {
	return filepath.Join(s.homeDir, configFileName)
}

// SessionsDir returns the directory containing per-session JSONL files.
func (s *Store) SessionsDir() string {
	return filepath.Join(s.homeDir, sessionsDirName)
}

// BashSpillDir returns the directory storing bash tool output spill logs.
func (s *Store) BashSpillDir() string {
	return filepath.Join(s.homeDir, filepath.FromSlash(bashSpillRelDir))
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

// PruneBashSpills removes goru-bash-*.log files older than maxAge from BashSpillDir.
// A non-positive maxAge disables pruning.
func (s *Store) PruneBashSpills(maxAge time.Duration) error {
	if maxAge <= 0 {
		return nil
	}
	dir := s.BashSpillDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read bash spill dir: %w", err)
	}

	cutoff := time.Now().Add(-maxAge)
	var firstErr error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "goru-bash-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if info.ModTime().Before(cutoff) {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	return firstErr
}
