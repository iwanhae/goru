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
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"goru/apps/coding/config"
	"goru/apps/coding/server"
	"goru/apps/coding/workspace"
	"goru/core/session"
	"goru/core/tool"
	"goru/store/jsonl"
	"goru/tools/fs"
	"goru/tools/shell"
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
	homeDir, err := config.DefaultHomeDir()
	if err != nil {
		return err
	}

	paths, err := config.OpenPaths(homeDir)
	if err != nil {
		return err
	}

	cfg, created, err := paths.EnsureConfig()
	if err != nil {
		return err
	}

	cfgMgr, err := config.NewConfigManager(paths.ConfigPath(), cfg)
	if err != nil {
		return err
	}

	absWorkdir, err := os.Getwd()
	if err != nil {
		return err
	}

	if err := shell.PruneShellSpills(paths.ShellSpillDir(), time.Duration(cfg.Tools.Shell.SpillRetentionDays)*24*time.Hour); err != nil {
		log.Printf("warning: failed to prune shell spill logs: %v", err)
	}

	shells := shell.Detect()
	registry, err := buildRegistry(absWorkdir, paths, cfgMgr)
	if err != nil {
		return err
	}

	ws, err := workspace.New(workspace.Config{
		Paths:           paths,
		ConfigManager:   cfgMgr,
		Registry:        registry,
		Shells:          shells,
		Workdir:         absWorkdir,
		ProviderFactory: workspace.DefaultProviderFactory,
		SessionStoreFactory: func(id string) (session.Store, error) {
			return jsonl.New(filepath.Join(paths.SessionsDir(), id+".jsonl"))
		},
		TaskStoreFactory: func(id string) (session.Store, error) {
			return jsonl.New(filepath.Join(paths.TasksDir(), id+".jsonl"))
		},
	})
	if err != nil {
		return err
	}
	defer ws.Close()

	handler, err := server.New(ws, cfg.Server.Addr)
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
		log.Printf("  home:     %s", paths.HomeDir)
		if created {
			log.Printf("  config:   %s (created default)", paths.ConfigPath())
		} else {
			log.Printf("  config:   %s", paths.ConfigPath())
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

func buildRegistry(workdir string, paths config.Paths, cfgMgr *config.ConfigManager) (*tool.Registry, error) {
	sh, err := shell.NewShellToolWithOptions(shell.ShellOptions{
		Workdir:           workdir,
		SpillDir:          paths.ShellSpillDir(),
		DefaultTimeoutSec: func() int { return cfgMgr.Current().Tools.Shell.DefaultTimeoutSec },
		MaxTimeoutSec:     func() int { return cfgMgr.Current().Tools.Shell.MaxTimeoutSec },
	})
	if err != nil {
		return nil, err
	}
	registry := tool.NewRegistry(
		fs.NewReadTool(workdir),
		fs.NewWriteTool(workdir),
		fs.NewEditTool(workdir),
		sh,
	)
	if rgPath, err := exec.LookPath("rg"); err == nil {
		registry.Register(fs.NewRGTool(workdir, rgPath))
	}
	return registry, nil
}
