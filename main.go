package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/server"
	"goru/internal/tool"
)

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return fallback
}

func main() {
	addr := flag.String("addr", envOr("GORU_ADDR", ":8080"), "HTTP listen address")
	workdir := flag.String("workdir", envOr("GORU_WORKDIR", "."), "Working directory for tools")
	baseURL := flag.String("base-url", envOr("OPENAI_BASE_URL", "http://localhost:11434/v1"), "OpenAI-compatible API base URL")
	apiKey := flag.String("api-key", os.Getenv("OPENAI_API_KEY"), "API key (optional for local servers)")
	model := flag.String("model", envOr("GORU_MODEL", "qwen2.5-coder"), "Model name")
	maxSteps := flag.Int("max-steps", envIntOr("GORU_MAX_STEPS", 0), "Maximum agent loop steps per turn (0 = unlimited)")
	flag.Parse()

	absWorkdir, err := filepath.Abs(*workdir)
	if err != nil {
		log.Fatalf("resolve workdir: %v", err)
	}

	provider := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL: *baseURL,
		APIKey:  *apiKey,
	})

	registry := tool.NewRegistry(
		tool.NewReadTool(absWorkdir),
		tool.NewWriteTool(absWorkdir),
		tool.NewEditTool(absWorkdir),
		tool.NewBashTool(absWorkdir),
	)
	if rgPath, err := exec.LookPath("rg"); err == nil {
		registry.Register(tool.NewRGTool(absWorkdir, rgPath))
	}

	ag := agent.New(agent.Config{
		Provider: provider,
		Registry: registry,
		Model:    *model,
		Workdir:  absWorkdir,
		MaxSteps: *maxSteps,
	})

	handler := server.New(server.Config{
		Agent:    ag,
		Registry: registry,
		Model:    *model,
		BaseURL:  *baseURL,
		Workdir:  absWorkdir,
		MaxSteps: *maxSteps,
	})

	httpServer := &http.Server{
		Addr:    *addr,
		Handler: handler,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("goru listening on %s", *addr)
		log.Printf("  model:    %s", *model)
		log.Printf("  base-url: %s", *baseURL)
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
