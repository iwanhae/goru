//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var (
	goruBinOnce sync.Once
	goruBinPath string
	goruBinErr  error

	lintBinOnce sync.Once
	lintBinPath string
	lintBinErr  error

	tempDirsMu sync.Mutex
	tempDirs   []string
)

func trackTempDir(path string) {
	tempDirsMu.Lock()
	defer tempDirsMu.Unlock()
	tempDirs = append(tempDirs, path)
}

func removeTrackedTempDirs() {
	tempDirsMu.Lock()
	defer tempDirsMu.Unlock()
	for _, path := range tempDirs {
		if err := os.RemoveAll(path); err != nil {
			fmt.Fprintf(os.Stderr, "e2e: remove temp dir %s: %v\n", path, err)
		}
	}
	tempDirs = nil
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func closeQuietly(c io.Closer) {
	if c == nil {
		return
	}
	_ = c.Close()
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not find repo root with go.mod from %s", dir)
		}
		dir = parent
	}
}

func ensureGoruBinary(t *testing.T) string {
	t.Helper()
	repoRoot := findRepoRoot(t)
	goruBinOnce.Do(func() {
		tmpDir, err := os.MkdirTemp("", "goru-e2e-bin-*")
		if err != nil {
			goruBinErr = fmt.Errorf("create temp bin dir: %w", err)
			return
		}
		trackTempDir(tmpDir)
		outPath := filepath.Join(tmpDir, "goru")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "build", "-o", outPath, ".")
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			goruBinErr = fmt.Errorf("build goru binary: %w\n%s", err, string(out))
			return
		}
		goruBinPath = outPath
	})
	if goruBinErr != nil {
		t.Fatalf("%v", goruBinErr)
	}
	return goruBinPath
}

func ensureGorulintBinary(t *testing.T) string {
	t.Helper()
	repoRoot := findRepoRoot(t)
	lintBinOnce.Do(func() {
		tmpDir, err := os.MkdirTemp("", "goru-e2e-lint-*")
		if err != nil {
			lintBinErr = fmt.Errorf("create temp lint bin dir: %w", err)
			return
		}
		trackTempDir(tmpDir)
		outPath := filepath.Join(tmpDir, "gorulint")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "build", "-o", outPath, "./tools/gorulint")
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			lintBinErr = fmt.Errorf("build gorulint binary: %w\n%s", err, string(out))
			return
		}
		lintBinPath = outPath
	})
	if lintBinErr != nil {
		t.Fatalf("%v", lintBinErr)
	}
	return lintBinPath
}

func allocateFreeAddr(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close temp listener: %v", err)
	}
	return addr
}

const requireCoverageEnv = "GORU_REQUIRE_PERMISSION_COVERAGE"

func requireCoverage() (bool, error) {
	switch mode := os.Getenv(requireCoverageEnv); mode {
	case "":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be 1 or unset, got %q", requireCoverageEnv, mode)
	}
}

func skipUnlessCoverageIsRequired(t *testing.T, reason string) {
	t.Helper()
	required, err := requireCoverage()
	if err != nil {
		t.Fatal(err)
	}
	if required {
		t.Fatalf("%s=1 forbids skipping this test: %s", requireCoverageEnv, reason)
	}
	t.Skip(reason)
}

type ServerOptions struct {
	GoruHome           string
	Workdir            string
	Addr               string
	Config             *ConfigSpec
	RawConfig          string
	SkipWriteConfig    bool
	ExtraEnv           []string
	OverridePATH       string
	ExpectStartupFail  bool
	RetryWhenPortTaken bool
}

type TestServer struct {
	Addr     string
	BaseURL  string
	GoruHome string
	Workdir  string
	Client   *http.Client

	cmd          *exec.Cmd
	logs         *lockedBuffer
	stopped      chan struct{}
	exitErr      error
	exitCode     int
	readyErr     error
	stopOnce     sync.Once
	extraEnv     []string
	overridePATH string
}

func buildServerEnv(goruHome string, extraEnv []string, overridePATH string) []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+len(extraEnv)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "GORU_HOME=") {
			continue
		}
		if overridePATH != "" && strings.HasPrefix(kv, "PATH=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GORU_HOME="+goruHome)
	if overridePATH != "" {
		env = append(env, "PATH="+overridePATH)
	}
	env = append(env, extraEnv...)
	return env
}

func writeConfigFileAtomic(path string, data []byte) error {
	var prevMod time.Time
	if info, err := os.Stat(path); err == nil {
		prevMod = info.ModTime()
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	if !prevMod.IsZero() {
		nextMod := time.Now().Add(15 * time.Millisecond)
		if !nextMod.After(prevMod) {
			nextMod = prevMod.Add(15 * time.Millisecond)
		}
		if err := os.Chtimes(path, nextMod, nextMod); err != nil {
			return err
		}
	}
	return nil
}

func startServer(t *testing.T, opts ServerOptions) *TestServer {
	t.Helper()
	if opts.Addr == "" {
		opts.Addr = allocateFreeAddr(t)
		opts.RetryWhenPortTaken = true
	}
	ts := launchServer(t, opts)
	if opts.ExpectStartupFail {
		return ts
	}
	if ts.readyErr != nil && opts.RetryWhenPortTaken && strings.Contains(ts.Logs(), "address already in use") {
		t.Logf("port %s was taken between allocation and start; retrying on a fresh port", ts.Addr)
		opts.Addr = allocateFreeAddr(t)
		ts = launchServer(t, opts)
	}
	if ts.readyErr != nil {
		t.Fatalf("goru did not become ready on %s: %v\ngoru logs:\n%s", ts.Addr, ts.readyErr, ts.Logs())
	}
	return ts
}

func launchServer(t *testing.T, opts ServerOptions) *TestServer {
	t.Helper()
	binPath := ensureGoruBinary(t)

	goruHome := opts.GoruHome
	if goruHome == "" {
		goruHome = t.TempDir()
	}
	if err := os.MkdirAll(goruHome, 0o750); err != nil {
		t.Fatalf("create GORU_HOME: %v", err)
	}

	workdir := opts.Workdir
	if workdir == "" {
		workdir = t.TempDir()
	}
	if err := os.MkdirAll(workdir, 0o750); err != nil {
		t.Fatalf("create workdir: %v", err)
	}
	resolvedHome, err := filepath.EvalSymlinks(goruHome)
	if err != nil {
		t.Fatalf("resolve GORU_HOME %s: %v", goruHome, err)
	}
	goruHome = resolvedHome
	resolvedWorkdir, err := filepath.EvalSymlinks(workdir)
	if err != nil {
		t.Fatalf("resolve workdir %s: %v", workdir, err)
	}
	workdir = resolvedWorkdir

	addr := opts.Addr

	cfgPath := filepath.Join(goruHome, "config.json")
	if !opts.SkipWriteConfig {
		switch {
		case opts.RawConfig != "":
			if err := os.WriteFile(cfgPath, []byte(opts.RawConfig), 0o600); err != nil {
				t.Fatalf("write raw config.json: %v", err)
			}
		case opts.Config != nil:
			cfgCopy := *opts.Config
			if cfgCopy.Version == 0 {
				cfgCopy.Version = 1
			}
			if cfgCopy.Server.Addr == "" {
				cfgCopy.Server.Addr = addr
			}
			raw, err := json.MarshalIndent(cfgCopy, "", "  ")
			if err != nil {
				t.Fatalf("marshal config.json: %v", err)
			}
			if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
				t.Fatalf("write config.json: %v", err)
			}
		default:
			t.Fatalf("startServer requires Config, RawConfig, or SkipWriteConfig")
		}
	}

	cmd := exec.CommandContext(context.Background(), binPath)
	cmd.Dir = workdir
	cmd.Env = buildServerEnv(goruHome, opts.ExtraEnv, opts.OverridePATH)
	logs := &lockedBuffer{}
	cmd.Stdout = logs
	cmd.Stderr = logs

	if err := cmd.Start(); err != nil {
		t.Fatalf("start goru binary: %v", err)
	}

	ts := &TestServer{
		Addr:         addr,
		BaseURL:      "http://" + addr,
		GoruHome:     goruHome,
		Workdir:      workdir,
		Client:       &http.Client{Timeout: 30 * time.Second},
		cmd:          cmd,
		logs:         logs,
		stopped:      make(chan struct{}),
		extraEnv:     append([]string(nil), opts.ExtraEnv...),
		overridePATH: opts.OverridePATH,
	}

	go func() {
		err := cmd.Wait()
		ts.exitErr = err
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				ts.exitCode = exitErr.ExitCode()
			} else {
				ts.exitCode = -1
			}
		}
		close(ts.stopped)
	}()

	t.Cleanup(func() {
		ts.stopInternal()
		if t.Failed() {
			t.Logf("goru logs (%s):\n%s", ts.Addr, ts.logs.String())
		}
	})

	if opts.ExpectStartupFail {
		select {
		case <-ts.stopped:
			return ts
		case <-time.After(10 * time.Second):
			ts.stopInternal()
			t.Fatalf("expected goru startup failure, but process stayed alive:\n%s", ts.logs.String())
		}
	}

	ts.readyErr = ts.waitReady()
	return ts
}

func errorText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

func (ts *TestServer) waitReady() error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ts.stopped:
			return fmt.Errorf("goru exited before becoming ready (code=%d, err=%s):\n%s", ts.exitCode, errorText(ts.exitErr), ts.logs.String())
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.BaseURL+"/api/config", nil)
		if err == nil {
			resp, err := ts.Client.Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				cancel()
				if resp.StatusCode == http.StatusOK {
					return nil
				}
			} else {
				cancel()
			}
		} else {
			cancel()
		}
		time.Sleep(25 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for goru at %s", ts.BaseURL)
}

func envRef(name string) string {
	return "$" + name
}

func envBraceRef(name string) string {
	return "${" + name + "}"
}

func (ts *TestServer) stopInternal() {
	ts.stopOnce.Do(func() {
		select {
		case <-ts.stopped:
			return
		default:
		}
		if ts.cmd.Process != nil {
			_ = ts.cmd.Process.Signal(syscall.SIGTERM)
		}
		select {
		case <-ts.stopped:
		case <-time.After(5 * time.Second):
			if ts.cmd.Process != nil {
				_ = ts.cmd.Process.Kill()
			}
			<-ts.stopped
		}
	})
}

func (ts *TestServer) Stop(t *testing.T) int {
	t.Helper()
	ts.stopInternal()
	return ts.exitCode
}

func (ts *TestServer) Logs() string {
	return ts.logs.String()
}

func (ts *TestServer) ExitCode() int {
	<-ts.stopped
	return ts.exitCode
}

func (ts *TestServer) WriteConfigRaw(t *testing.T, raw string) {
	t.Helper()
	cfgPath := filepath.Join(ts.GoruHome, "config.json")
	if err := writeConfigFileAtomic(cfgPath, []byte(raw)); err != nil {
		t.Fatalf("write hot-reload config.json: %v", err)
	}
}

func (ts *TestServer) WriteConfigSpec(t *testing.T, spec ConfigSpec) {
	t.Helper()
	if spec.Version == 0 {
		spec.Version = 1
	}
	if spec.Server.Addr == "" {
		spec.Server.Addr = ts.Addr
	}
	raw, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		t.Fatalf("marshal hot-reload config: %v", err)
	}
	ts.WriteConfigRaw(t, string(raw))
}

func (ts *TestServer) Restart(t *testing.T, extraEnv ...string) *TestServer {
	t.Helper()
	code := ts.Stop(t)
	if code != 0 {
		t.Fatalf("expected clean exit code 0 before restart, got %d:\n%s", code, ts.Logs())
	}
	cfgPath := filepath.Join(ts.GoruHome, "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.json for restart: %v", err)
	}
	var cfg ConfigSpec
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal config.json for restart: %v", err)
	}
	cfg.Server = ServerConfigSpec{}
	env := ts.extraEnv
	if len(extraEnv) > 0 {
		env = extraEnv
	}
	return startServer(t, ServerOptions{
		GoruHome:     ts.GoruHome,
		Workdir:      ts.Workdir,
		Config:       &cfg,
		ExtraEnv:     env,
		OverridePATH: ts.overridePATH,
	})
}
