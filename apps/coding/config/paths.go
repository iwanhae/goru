package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultHomeEnv   = "GORU_HOME"
	defaultDirName   = ".goru"
	configFileName   = "config.json"
	sessionsDirName  = "sessions"
	tasksDirName     = "tasks"
	shellSpillRelDir = "tmp/shell"
)

type Paths struct {
	HomeDir string
}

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

func OpenPaths(homeDir string) (Paths, error) {
	if strings.TrimSpace(homeDir) == "" {
		return Paths{}, fmt.Errorf("config: home directory is required")
	}
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return Paths{}, fmt.Errorf("resolve home dir: %w", err)
	}
	p := Paths{HomeDir: absHome}
	for _, dir := range []string{p.HomeDir, p.SessionsDir(), p.TasksDir(), p.ShellSpillDir()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return Paths{}, fmt.Errorf("create dir %s: %w", dir, err)
		}
	}
	return p, nil
}

func (p Paths) ConfigPath() string  { return filepath.Join(p.HomeDir, configFileName) }
func (p Paths) SessionsDir() string { return filepath.Join(p.HomeDir, sessionsDirName) }
func (p Paths) TasksDir() string    { return filepath.Join(p.HomeDir, tasksDirName) }
func (p Paths) ShellSpillDir() string {
	return filepath.Join(p.HomeDir, filepath.FromSlash(shellSpillRelDir))
}
