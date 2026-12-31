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

	if err := tool.PruneBashSpills(st.BashSpillDir(), time.Duration(cfg.Tools.Bash.SpillRetentionDays)*24*time.Hour); err != nil {
		log.Printf("warning: failed to prune bash spill logs: %v", err)
	}

	registry, err := buildRegistry(absWorkdir, st, cfgMgr)
	if err != nil {
		return err
	}
	ag, err := agent.New(agent.Config{
		Registry: registry,
		Workdir:  absWorkdir,
		HomeDir:  st.HomeDir(),
	})
	if err != nil {
		return err
	}

	rt, err := runtime.New(runtime.Config{
		Store:           st,
		ConfigManager:   cfgMgr,
		Agent:           ag,
		Registry:        registry,
		Workdir:         absWorkdir,
		ProviderFactory: runtime.DefaultProviderFactory,
	})
	if err != nil {
		return err
	}

	handler, err := server.New(rt, cfg.Server.Addr)
	if err != nil {
		return err
	}

	runCtx, cancelRuns := context.WithCancel(context.Background())
	defer cancelRuns()
	httpServer := newHTTPServer(cfg.Server.Addr, handler, runCtx)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		log.Printf("goru listening on %s", cfg.Server.Addr)
		log.Printf("  home:     %s", st.HomeDir())
		if created {
			log.Printf("  config:   %s (created default)", st.ConfigPath())
		} else {
			log.Printf("  config:   %s", st.ConfigPath())
		}
		log.Printf("  workdir:  %s", absWorkdir)
		log.Printf("  tools:    %s", strings.Join(registry.Names(), ", "))
		serveErr <- httpServer.ListenAndServe()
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
	bash, err := tool.NewBashToolWithOptions(tool.BashOptions{
		Workdir:           workdir,
		SpillDir:          st.BashSpillDir(),
		DefaultTimeoutSec: func() int { return cfgMgr.Current().Tools.Bash.DefaultTimeoutSec },
		MaxTimeoutSec:     func() int { return cfgMgr.Current().Tools.Bash.MaxTimeoutSec },
	})
	if err != nil {
		return nil, err
	}
	registry := tool.NewRegistry(
		tool.NewReadTool(workdir),
		tool.NewWriteTool(workdir),
		tool.NewEditTool(workdir),
		bash,
	)
	if rgPath, err := exec.LookPath("rg"); err == nil {
		registry.Register(tool.NewRGTool(workdir, rgPath))
	}
	return registry, nil
}
