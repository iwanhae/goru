//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestTier1_Server_FirstRunAutoCreatesConfig(t *testing.T) {
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	probe, err := (&net.ListenConfig{}).Listen(probeCtx, "tcp", "127.0.0.1:8080")
	probeCancel()
	if err != nil {
		skipUnlessCoverageIsRequired(t, fmt.Sprintf("port 8080 is already in use, the first-run default cannot be exercised: %v", err))
	}
	_ = probe.Close()

	goruHome := t.TempDir()
	ts := startServer(t, ServerOptions{
		GoruHome:        goruHome,
		Addr:            "127.0.0.1:8080",
		SkipWriteConfig: true,
	})

	cfgPath := filepath.Join(goruHome, "config.json")
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("expected auto-created config.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.json mode 0600, got %o", info.Mode().Perm())
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read auto-created config.json: %v", err)
	}
	var diskCfg ConfigSpec
	if err := json.Unmarshal(raw, &diskCfg); err != nil {
		t.Fatalf("parse auto-created config.json: %v", err)
	}
	if diskCfg.Version != 1 {
		t.Fatalf("expected config version 1, got %d", diskCfg.Version)
	}
	if diskCfg.Server.Addr != "127.0.0.1:8080" {
		t.Fatalf("expected loopback-only default server.addr 127.0.0.1:8080, got %q", diskCfg.Server.Addr)
	}

	if code := ts.Stop(t); code != 0 {
		t.Fatalf("expected clean exit code 0 on SIGTERM, got %d", code)
	}
}

func TestTier1_Server_StartupFailsFastOnCorruptOrInvalidConfig(t *testing.T) {
	t.Parallel()
	t.Run("corrupt json", func(t *testing.T) {
		t.Parallel()
		goruHome := t.TempDir()
		corruptRaw := `{"version": 1, "broken": [`
		ts := startServer(t, ServerOptions{
			GoruHome:          goruHome,
			RawConfig:         corruptRaw,
			ExpectStartupFail: true,
		})
		if ts.ExitCode() == 0 {
			t.Fatalf("expected non-zero exit code on corrupt config.json")
		}
		afterRaw, err := os.ReadFile(filepath.Join(goruHome, "config.json"))
		if err != nil {
			t.Fatalf("read config.json after failed startup: %v", err)
		}
		if string(afterRaw) != corruptRaw {
			t.Fatalf("corrupt config.json was overwritten on failed startup: got %q", string(afterRaw))
		}
	})

	t.Run("unknown compaction model", func(t *testing.T) {
		t.Parallel()
		mock := newMockOpenAI(t)
		cfg := defaultMockConfig(mock.BaseURL())
		cfg.Agent.Compaction.Model = "nonexistent/model"
		ts := startServer(t, ServerOptions{
			Config:            cfg,
			ExpectStartupFail: true,
		})
		if ts.ExitCode() == 0 {
			t.Fatalf("expected startup failure on unknown agent.compaction.model")
		}
	})
}

func TestTier1_Server_ShutdownTerminatesRunningBashJobs(t *testing.T) {
	mock := newMockOpenAI(t)
	started := make(chan struct{})
	mock.Enqueue(
		mockToolResp("job", "bash", `{"command":"echo $$ > job.shell.pid; touch job.started; sleep 45 & echo $! > job.child.pid; wait","timeout":60}`, &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}),
		MockResponse{ContentChunks: []string{"never finishes"}, StartedCh: started, BlockUntilCanceled: true},
	)
	workdir := t.TempDir()
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream := StartChatStreamAsync(ctx, ts, sess.ID, "start a long job")
	waitForFile(t, filepath.Join(workdir, "job.started"), 5*time.Second)
	shellPID := waitForPIDFile(t, filepath.Join(workdir, "job.shell.pid"), 5*time.Second)
	childPID := waitForPIDFile(t, filepath.Join(workdir, "job.child.pid"), 5*time.Second)

	if code := ts.Stop(t); code != 0 {
		t.Fatalf("expected a clean shutdown while a bash job runs, got exit code %d:\n%s", code, ts.Logs())
	}
	select {
	case <-stream.Done:
	case <-time.After(10 * time.Second):
		t.Fatal("client stream stayed open after the server shut down")
	}
	waitForProcessGone(t, "bash shell", shellPID, 5*time.Second)
	waitForProcessGone(t, "bash child", childPID, 5*time.Second)
}

func TestTier1_Server_OmitsRGToolWhenAbsentFromPATH(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{
		Config:       defaultMockConfig(mock.BaseURL()),
		OverridePATH: t.TempDir(),
	})
	status, _, raw := ts.DoRequest(t, http.MethodGet, "/api/config", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET /api/config status=%d body=%s", status, string(raw))
	}
	var cfg struct {
		Tools []string `json:"tools"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if slices.Contains(cfg.Tools, "rg") {
		t.Fatalf("rg must be omitted when absent from PATH, got %v", cfg.Tools)
	}
	for _, want := range []string{"read", "write", "edit", "bash"} {
		if !slices.Contains(cfg.Tools, want) {
			t.Fatalf("expected core tool %q registered, got %v", want, cfg.Tools)
		}
	}
}

func TestTier1_Server_GracefulShutdownOnSIGTERM(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	start := time.Now()
	code := ts.Stop(t)
	if code != 0 {
		t.Fatalf("expected exit code 0 on SIGTERM, got %d", code)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("expected graceful shutdown within 5s, took %v", elapsed)
	}
}
