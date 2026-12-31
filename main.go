package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"goru/internal/agent"
	"goru/internal/runner"
	"goru/internal/runtime"
	"goru/internal/server"
	"goru/internal/store"
	"goru/internal/tool"
)

const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 2 * time.Minute
	shutdownTimeout   = 5 * time.Second
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("goru: %v", err)
	}
}

func run() error {
	homeDir, err := store.DefaultHomeDir()
	if err != nil {
		return err
	}

	st, err := store.Open(homeDir)
	if err != nil {
		return err
	}

	cfg, created, err := st.EnsureConfig()
	if err != nil {
		return err
	}

	cfgMgr, err := store.NewConfigManager(st.ConfigPath(), cfg)
	if err != nil {
		return err
	}

	absWorkdir, err := os.Getwd()
	if err != nil {
		return err
	}

	if err := tool.PruneShellSpills(st.ShellSpillDir(), time.Duration(cfg.Tools.Shell.SpillRetentionDays)*24*time.Hour); err != nil {
		log.Printf("warning: failed to prune shell spill logs: %v", err)
	}

	shells := runner.Detect()
	registry, err := buildRegistry(absWorkdir, st, cfgMgr)
	if err != nil {
		return err
	}
	ag, err := agent.New(agent.Config{
		Workdir: absWorkdir,
		HomeDir: st.HomeDir(),
	})
	if err != nil {
		return err
	}

	rt, err := runtime.New(runtime.Config{
		Store:           st,
		ConfigManager:   cfgMgr,
		Agent:           ag,
		Registry:        registry,
		Shells:          shells,
		Workdir:         absWorkdir,
		ProviderFactory: runtime.DefaultProviderFactory,
	})
	if err != nil {
		return err
	}
	defer rt.Close()

	handler, err := server.New(rt, cfg.Server.Addr)
	if err != nil {
		return err
	}

	runCtx, cancelRuns := context.WithCancel(context.Background())
	defer cancelRuns()
	httpServer := newHTTPServer(cfg.Server.Addr, handler, runCtx)

	var listenConfig net.ListenConfig
	ln, err := listenConfig.Listen(context.Background(), "tcp", cfg.Server.Addr)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shellNames := strings.Join(shells.Names(), ", ")
	if shellNames == "" {
		shellNames = "none"
	}
	serveErr := make(chan error, 1)
	go func() {
		log.Printf("goru listening on %s", ln.Addr())
		log.Printf("  home:     %s", st.HomeDir())
		if created {
			log.Printf("  config:   %s (created default)", st.ConfigPath())
		} else {
			log.Printf("  config:   %s", st.ConfigPath())
		}
		log.Printf("  workdir:  %s", absWorkdir)
		log.Printf("  tools:    %s", strings.Join(registry.Names(), ", "))
		log.Printf("  shells:   %s", shellNames)
		serveErr <- httpServer.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		stop()
		log.Println("shutting down...")
	case err := <-serveErr:
		stop()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}

	cancelRuns()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		_ = httpServer.Close()
		if serveErr := <-serveErr; serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return fmt.Errorf("shutdown timed out after %s: %w", shutdownTimeout, err)
	}
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func newHTTPServer(addr string, handler http.Handler, connCtx context.Context) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		BaseContext:       func(net.Listener) context.Context { return connCtx },
	}
}

func buildRegistry(workdir string, st *store.Store, cfgMgr *store.ConfigManager) (*tool.Registry, error) {
	shell, err := tool.NewShellToolWithOptions(tool.ShellOptions{
		Workdir:           workdir,
		SpillDir:          st.ShellSpillDir(),
		DefaultTimeoutSec: func() int { return cfgMgr.Current().Tools.Shell.DefaultTimeoutSec },
		MaxTimeoutSec:     func() int { return cfgMgr.Current().Tools.Shell.MaxTimeoutSec },
	})
	if err != nil {
		return nil, err
	}
	registry := tool.NewRegistry(
		tool.NewReadTool(workdir),
		tool.NewWriteTool(workdir),
		tool.NewEditTool(workdir),
		shell,
	)
	if rgPath, err := exec.LookPath("rg"); err == nil {
		registry.Register(tool.NewRGTool(workdir, rgPath))
	}
	taskTool, err := tool.NewTaskTool(func() []tool.SubagentAgent {
		effective := store.EffectiveSubagents(cfgMgr.Current())
		agents := make([]tool.SubagentAgent, len(effective))
		for i, agent := range effective {
			agents[i] = tool.SubagentAgent{Name: agent.Name, Description: agent.Description}
		}
		return agents
	}, func() int {
		return cfgMgr.Current().Agent.Subagents.MaxDepth
	})
	if err != nil {
		return nil, err
	}
	registry.Register(taskTool)
	registry.Register(tool.NewSendTool())
	registry.Register(tool.NewStopTool())
	registry.Register(tool.NewListTool())
	registry.Register(tool.NewInspectTool())
	registry.Register(tool.NewWaitTool())
	return registry, nil
}
