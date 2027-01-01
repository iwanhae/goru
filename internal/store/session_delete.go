package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	deletionManifestPrefix = "deletion-"
	deletionManifestSuffix = ".deletion.json"
)

type deletionManifest struct {
	IDs []string `json:"ids"`
}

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
	if len(unique) == 0 {
		return os.ErrNotExist
	}
	slices.Sort(unique)
	paths := make([]string, len(unique))
	for i, id := range unique {
		path, err := s.sessionPath(id)
		if err != nil {
			return err
		}
		paths[i] = path
	}
	locks := make([]*sync.Mutex, len(unique))
	for i, id := range unique {
		locks[i] = s.sessionLock(id)
		locks[i].Lock()
	}
	defer func() {
		for i := len(unique) - 1; i >= 0; i-- {
			s.clearAppendState(unique[i])
			s.deleteSessionLock(unique[i], locks[i])
			locks[i].Unlock()
		}
	}()
	missing := 0
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				missing++
				continue
			}
			return fmt.Errorf("stat session file %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("session path %s is not a regular file", path)
		}
	}
	if missing == len(unique) {
		return os.ErrNotExist
	}
	manifestPath, err := s.writeDeletionManifest(unique)
	if err != nil {
		return err
	}
	if err := s.deleteSessionFiles(unique); err != nil {
		return err
	}
	if err := os.Remove(manifestPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove deletion manifest %s: %w", manifestPath, err)
	}
	if err := syncDir(s.SessionsDir()); err != nil {
		return err
	}
	return nil
}

func (s *Store) writeDeletionManifest(ids []string) (string, error) {
	data, err := json.Marshal(deletionManifest{IDs: slices.Clone(ids)})
	if err != nil {
		return "", fmt.Errorf("marshal deletion manifest: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(s.SessionsDir(), deletionManifestPrefix+"*"+deletionManifestSuffix+".tmp")
	if err != nil {
		return "", fmt.Errorf("create deletion manifest: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return "", fmt.Errorf("write deletion manifest: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", fmt.Errorf("sync deletion manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close deletion manifest: %w", err)
	}
	manifestPath := strings.TrimSuffix(tmpPath, ".tmp")
	if err := os.Rename(tmpPath, manifestPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("install deletion manifest: %w", err)
	}
	if err := syncDir(s.SessionsDir()); err != nil {
		return "", err
	}
	return manifestPath, nil
}

func (s *Store) deleteSessionFiles(ids []string) error {
	for _, id := range ids {
		s.clearAppendState(id)
		path, err := s.sessionPath(id)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove session file %s: %w", path, err)
		}
	}
	return syncDir(s.SessionsDir())
}

func manifestPaths(sessionsDir string, entries []os.DirEntry) []string {
	var paths []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, deletionManifestPrefix) || !strings.HasSuffix(name, deletionManifestSuffix) {
			continue
		}
		paths = append(paths, filepath.Join(sessionsDir, name))
	}
	slices.Sort(paths)
	return paths
}

func (s *Store) recoverDeletionManifests() error {
	entries, err := os.ReadDir(s.SessionsDir())
	if err != nil {
		return fmt.Errorf("read sessions dir: %w", err)
	}
	for _, path := range manifestPaths(s.SessionsDir(), entries) {
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read deletion manifest %s: %w", path, err)
		}
		var manifest deletionManifest
		if err := json.Unmarshal(data, &manifest); err != nil {
			return fmt.Errorf("parse deletion manifest %s: %w", path, err)
		}
		for _, id := range manifest.IDs {
			if !isValidSessionID(id) {
				return fmt.Errorf("deletion manifest %s contains invalid session id %q", path, id)
			}
		}
		if err := s.deleteSessionFiles(manifest.IDs); err != nil {
			return fmt.Errorf("recover deletion manifest %s: %w", path, err)
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove deletion manifest %s: %w", path, err)
		}
		if err := syncDir(s.SessionsDir()); err != nil {
			return err
		}
	}
	return nil
}
