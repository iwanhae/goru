package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func (s *Store) EnsureConfig() (Config, bool, error) {
	cfgPath := s.ConfigPath()
	_, err := os.Stat(cfgPath)
	if err == nil {
		cfg, loadErr := s.LoadConfig()
		return cfg, false, loadErr
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Config{}, false, fmt.Errorf("stat config %s: %w", cfgPath, err)
	}

	cfg := DefaultConfig()
	if err := normalizeAndValidate(&cfg); err != nil {
		return Config{}, false, err
	}
	if _, err := writeConfigAtomic(cfgPath, cfg); err != nil {
		return Config{}, false, err
	}
	return cfg, true, nil
}

func (s *Store) LoadConfig() (Config, error) {
	return loadConfigFile(s.ConfigPath())
}

func loadConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	cfg := DefaultConfig()
	cfg.Providers = nil
	cfg.Models = nil
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := normalizeAndValidate(&cfg); err != nil {
		return Config{}, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, nil
}

func writeConfigAtomic(path string, cfg Config) (os.FileInfo, error) {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.json.tmp")
	if err != nil {
		return nil, fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return nil, fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return nil, fmt.Errorf("chmod temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return nil, fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("close temp config: %w", err)
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("stat temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("rename config %s: %w", path, err)
	}
	if err := syncDir(dir); err != nil {
		return nil, err
	}
	return info, nil
}
