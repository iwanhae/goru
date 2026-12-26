package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"goru/internal/agent"
	"goru/internal/server"
	"goru/internal/store"
	"goru/internal/tool"
)

func main() {
	homeDir, err := store.DefaultHomeDir()
	if err != nil {
		log.Fatalf("resolve home dir: %v", err)
	}

	st, err := store.Open(homeDir)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}

	cfg, created, err := st.EnsureConfig()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	cfgMgr, err := store.NewConfigManager(st.ConfigPath(), cfg)
	if err != nil {
		log.Fatalf("init config manager: %v", err)
	}

	absWorkdir, err := os.Getwd()
	if err != nil {
		log.Fatalf("resolve workdir: %v", err)
	}

	if err := st.PruneBashSpills(time.Duration(cfg.Tools.Bash.SpillRetentionDays) * 24 * time.Hour); err != nil {
		log.Printf("warning: failed to prune bash spill logs: %v", err)
	}

	registry := tool.NewRegistry(
		tool.NewReadTool(absWorkdir),
		tool.NewWriteTool(absWorkdir),
		tool.NewEditTool(absWorkdir),
		tool.NewBashToolWithOptions(tool.BashOptions{
			Workdir:           absWorkdir,
			SpillDir:          st.BashSpillDir(),
			DefaultTimeoutSec: func() int { return cfgMgr.Current().Tools.Bash.DefaultTimeoutSec },
			MaxTimeoutSec:     func() int { return cfgMgr.Current().Tools.Bash.MaxTimeoutSec },
		}),
	)
	if rgPath, err := exec.LookPath("rg"); err == nil {
		registry.Register(tool.NewRGTool(absWorkdir, rgPath))
	}

	ag := agent.New(agent.Config{
		Registry:           registry,
		Workdir:            absWorkdir,
		HomeDir:            st.HomeDir(),
		MaxSteps:           cfg.Agent.MaxSteps,
		SystemPrompt:       cfg.Agent.SystemPrompt,
		AppendSystemPrompt: cfg.Agent.AppendSystemPrompt,
	})

	handler := server.New(server.Config{
		Agent:         ag,
		Registry:      registry,
		Store:         st,
		ConfigManager: cfgMgr,
		HomeDir:       st.HomeDir(),
		Workdir:       absWorkdir,
	})

	httpServer := &http.Server{
		Addr:    cfg.Server.Addr,
		Handler: handler,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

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
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
}
