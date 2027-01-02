package config

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"sync"
	"time"
)

var ErrRevisionConflict = errors.New("config revision conflict")

type ConfigReloadError struct {
	Path string
	Err  error
}

func (e *ConfigReloadError) Error() string {
	return fmt.Sprintf("reload config %s: %v", e.Path, e.Err)
}

type ConfigManager struct {
	path        string
	initialAddr string

	mu         sync.RWMutex
	cfg        Config
	gen        uint64
	modTime    time.Time
	size       int64
	badSeen    bool
	badModTime time.Time
	badSize    int64
	badErr     error
}

func NewConfigManager(path string, initial Config) (*ConfigManager, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat config %s: %w", path, err)
	}
	return &ConfigManager{
		path:        path,
		initialAddr: initial.Server.Addr,
		cfg:         cloneConfig(initial),
		gen:         1,
		modTime:     info.ModTime(),
		size:        info.Size(),
	}, nil
}

func (m *ConfigManager) InitialServerAddr() string {
	return m.initialAddr
}

func (m *ConfigManager) Current() Config {
	cfg, _ := m.current()
	return cfg
}

func sameFileState(info os.FileInfo, modTime time.Time, size int64) bool {
	return info.ModTime().Equal(modTime) && info.Size() == size
}

func (m *ConfigManager) current() (Config, uint64) {
	info, err := os.Stat(m.path)
	if err != nil {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return cloneConfig(m.cfg), m.gen
	}

	m.mu.RLock()
	unchanged := sameFileState(info, m.modTime, m.size) || (m.badSeen && sameFileState(info, m.badModTime, m.badSize))
	if unchanged {
		cfg := cloneConfig(m.cfg)
		gen := m.gen
		m.mu.RUnlock()
		return cfg, gen
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	latest, statErr := os.Stat(m.path)
	if statErr == nil {
		_ = m.syncLocked(latest)
	}
	return cloneConfig(m.cfg), m.gen
}

func (m *ConfigManager) syncLocked(info os.FileInfo) error {
	if sameFileState(info, m.modTime, m.size) {
		return nil
	}
	if m.badSeen && sameFileState(info, m.badModTime, m.badSize) {
		return m.badErr
	}
	nextCfg, loadErr := loadConfigFile(m.path)
	if loadErr != nil {
		m.badSeen = true
		m.badModTime = info.ModTime()
		m.badSize = info.Size()
		m.badErr = loadErr
		log.Printf("config reload failed (keeping previous config): %v", loadErr)
		return loadErr
	}
	m.badSeen = false
	m.badErr = nil
	m.modTime = info.ModTime()
	m.size = info.Size()
	if nextCfg.Server.Addr != m.initialAddr {
		log.Printf("config reloaded: server.addr changed (%q -> %q); restart required to apply new listen address", m.initialAddr, nextCfg.Server.Addr)
	} else {
		log.Printf("config reloaded from %s", m.path)
	}
	m.cfg = nextCfg
	m.gen++
	return nil
}

func (m *ConfigManager) CurrentWithGeneration() (Config, uint64) {
	return m.current()
}

func (m *ConfigManager) Update(baseRevision uint64, mutate func(*Config) error) (Config, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.prepareUpdateLocked(); err != nil {
		return Config{}, 0, err
	}
	if baseRevision != m.gen {
		return Config{}, 0, ErrRevisionConflict
	}
	return m.applyUpdateLocked(mutate)
}

func (m *ConfigManager) UpdateLatest(mutate func(*Config) error) (Config, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.prepareUpdateLocked(); err != nil {
		return Config{}, 0, err
	}
	return m.applyUpdateLocked(mutate)
}

func (m *ConfigManager) prepareUpdateLocked() error {
	info, err := os.Stat(m.path)
	if err != nil {
		return fmt.Errorf("stat config %s: %w", m.path, err)
	}
	if err := m.syncLocked(info); err != nil {
		return &ConfigReloadError{Path: m.path, Err: err}
	}
	return nil
}

func (m *ConfigManager) applyUpdateLocked(mutate func(*Config) error) (Config, uint64, error) {
	clone := cloneConfig(m.cfg)
	if err := mutate(&clone); err != nil {
		return Config{}, 0, err
	}
	if err := normalizeAndValidate(&clone); err != nil {
		return Config{}, 0, err
	}
	written, err := writeConfigAtomic(m.path, clone)
	if err != nil {
		return Config{}, 0, err
	}
	m.cfg = clone
	m.modTime = written.ModTime()
	m.size = written.Size()
	m.gen++
	m.badSeen = false
	m.badErr = nil
	return cloneConfig(m.cfg), m.gen, nil
}

func cloneConfig(in Config) Config {
	out := in
	if in.Agent.Compaction.Enabled != nil {
		v := *in.Agent.Compaction.Enabled
		out.Agent.Compaction.Enabled = &v
	}
	out.Providers = maps.Clone(in.Providers)
	for name, provider := range in.Providers {
		if provider.OAuth != nil {
			cred := *provider.OAuth
			provider.OAuth = &cred
			out.Providers[name] = provider
		}
	}
	out.Models = maps.Clone(in.Models)
	out.Agent.Subagents = cloneSubagents(in.Agent.Subagents)
	return out
}
