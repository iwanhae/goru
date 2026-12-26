package server

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

//go:embed all:web/dist
var webDist embed.FS

const (
	modelDiscoverTimeout = 3 * time.Second
	modelDiscoverTTL     = 30 * time.Second
	maxSessionTitleRunes = 60
)

// Config configures the HTTP server metadata and persistence backends.
type Config struct {
	Agent         *agent.Agent
	Registry      *tool.Registry
	Store         *store.Store
	ConfigManager *store.ConfigManager
	HomeDir       string
	Model         string
	BaseURL       string
	Workdir       string
	MaxSteps      int
}

// ModelOption describes a selectable model exposed via /api/config.
type ModelOption struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Provider             string `json:"provider"`
	Model                string `json:"model"`
	ContextWindow        int    `json:"context_window"`
	ContextWindowDefault bool   `json:"context_window_default,omitempty"`
	Discovered           bool   `json:"discovered,omitempty"`
}

// Session stores conversation history, metadata, and runtime cancellation state.
type Session struct {
	ID           string                  `json:"id"`
	Title        string                  `json:"title"`
	Workdir      string                  `json:"workdir,omitempty"`
	Model        string                  `json:"model,omitempty"`
	CreatedAt    time.Time               `json:"created_at"`
	UpdatedAt    time.Time               `json:"updated_at"`
	MessageCount int                     `json:"message_count"`
	Entries      []store.MessageEntry    `json:"messages"`
	Compactions  []store.CompactionEntry `json:"compactions"`

	loaded  bool
	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
}

type discoveredCacheEntry struct {
	models    []string
	fetchedAt time.Time
}

// Server exposes REST and SSE endpoints for interacting with the agent.
type Server struct {
	cfg        Config
	mux        *http.ServeMux
	staticFS   fs.FS
	fileServer http.Handler

	mu       sync.RWMutex
	sessions map[string]*Session

	provMu          sync.Mutex
	providerGen     uint64
	providers       map[string]llm.Provider
	discoveredCache map[string]discoveredCacheEntry
}

// New creates a configured Server implementing http.Handler.
func New(cfg Config) *Server {
	sub, err := fs.Sub(webDist, "web/dist")
	if err != nil {
		panic(fmt.Sprintf("embed web/dist: %v", err))
	}
	s := &Server{
		cfg:             cfg,
		mux:             http.NewServeMux(),
		staticFS:        sub,
		fileServer:      http.FileServer(http.FS(sub)),
		sessions:        make(map[string]*Session),
		providers:       make(map[string]llm.Provider),
		discoveredCache: make(map[string]discoveredCacheEntry),
	}

	if cfg.Store != nil {
		if metas, err := cfg.Store.ListSessions(); err != nil {
			log.Printf("warning: failed to list persisted sessions: %v", err)
		} else {
			for _, m := range metas {
				s.sessions[m.ID] = &Session{
					ID:           m.ID,
					Title:        m.Title,
					Workdir:      m.Workdir,
					Model:        m.Model,
					CreatedAt:    m.CreatedAt,
					UpdatedAt:    m.UpdatedAt,
					MessageCount: m.MessageCount,
					Entries:      []store.MessageEntry{},
					loaded:       false,
				}
			}
		}
	}

	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/config", s.handleConfig)
	s.mux.HandleFunc("PATCH /api/config/models", s.handleUpdateModelConfig)
	s.mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	s.mux.HandleFunc("POST /api/sessions", s.handleCreateSession)
	s.mux.HandleFunc("GET /api/sessions/{id}", s.handleGetSession)
	s.mux.HandleFunc("PATCH /api/sessions/{id}", s.handlePatchSession)
	s.mux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	s.mux.HandleFunc("POST /api/sessions/{id}/chat", s.handleChat)
	s.mux.HandleFunc("POST /api/sessions/{id}/compact", s.handleCompactSession)
	s.mux.HandleFunc("POST /api/sessions/{id}/cancel", s.handleCancel)
	s.mux.HandleFunc("GET /", s.handleStatic)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		http.NotFound(w, r)
		return
	}

	cleaned := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if cleaned == "" || cleaned == "." {
		s.serveIndexHTML(w)
		return
	}

	if info, err := fs.Stat(s.staticFS, cleaned); err == nil && !info.IsDir() {
		s.fileServer.ServeHTTP(w, r)
		return
	}

	s.serveIndexHTML(w)
}

func (s *Server) serveIndexHTML(w http.ResponseWriter) {
	data, err := fs.ReadFile(s.staticFS, "index.html")
	if err != nil {
		http.Error(w, "frontend assets not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) currentConfigAndProviders() (store.Config, map[string]llm.Provider, uint64, bool) {
	if s.cfg.ConfigManager == nil {
		return store.Config{}, nil, 0, false
	}
	cfg, gen := s.cfg.ConfigManager.CurrentWithGeneration()

	s.provMu.Lock()
	defer s.provMu.Unlock()
	if s.providerGen != gen {
		next := make(map[string]llm.Provider, len(cfg.Providers))
		for name, pcfg := range cfg.Providers {
			next[name] = llm.NewOpenAIProvider(llm.OpenAIConfig{
				BaseURL:          pcfg.BaseURL,
				APIKey:           store.ResolveAPIKey(pcfg.APIKey),
				HeaderTimeout:    time.Duration(pcfg.HeaderTimeoutSec) * time.Second,
				ChunkIdleTimeout: time.Duration(pcfg.ChunkIdleTimeoutSec) * time.Second,
			})
		}
		s.providers = next
		s.providerGen = gen
		s.discoveredCache = make(map[string]discoveredCacheEntry)
	}
	out := make(map[string]llm.Provider, len(s.providers))
	for k, v := range s.providers {
		out[k] = v
	}
	return cfg, out, gen, true
}

func resolveModelContextWindow(cfg store.Config, key string) (int, bool) {
	if mc, ok := cfg.Models[key]; ok && mc.ContextWindow > 0 {
		return mc.ContextWindow, false
	}
	return store.DefaultContextWindow, true
}

func (s *Server) listModelOptions(ctx context.Context, cfg store.Config, providers map[string]llm.Provider, forceRefresh bool) []ModelOption {
	options := make([]ModelOption, 0, len(cfg.Models))
	seen := make(map[string]struct{}, len(cfg.Models))

	aliases := make([]string, 0, len(cfg.Models))
	for alias := range cfg.Models {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)

	for _, alias := range aliases {
		mc := cfg.Models[alias]
		display := strings.TrimSpace(mc.Name)
		if display == "" {
			display = alias
		}
		ctxWin, isDefault := resolveModelContextWindow(cfg, alias)
		options = append(options, ModelOption{
			ID:                   alias,
			Name:                 display,
			Provider:             mc.Provider,
			Model:                mc.Model,
			ContextWindow:        ctxWin,
			ContextWindowDefault: isDefault,
		})
		seen[alias] = struct{}{}
	}

	provNames := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		provNames = append(provNames, name)
	}
	sort.Strings(provNames)

	now := time.Now()
	for _, provName := range provNames {
		pcfg := cfg.Providers[provName]
		if !pcfg.AutoDiscover {
			continue
		}
		prov := providers[provName]
		lister, ok := prov.(llm.ModelLister)
		if !ok {
			continue
		}

		var ids []string
		var useCache bool
		if !forceRefresh {
			s.provMu.Lock()
			if entry, exists := s.discoveredCache[provName]; exists && now.Sub(entry.fetchedAt) < modelDiscoverTTL {
				ids = entry.models
				useCache = true
			}
			s.provMu.Unlock()
		}

		if !useCache {
			dctx, cancel := context.WithTimeout(ctx, modelDiscoverTimeout)
			fetched, err := lister.ListModels(dctx)
			cancel()
			if err != nil {
				log.Printf("warning: model auto-discovery failed for provider %q (%s): %v", provName, pcfg.BaseURL, err)
				// Cache empty briefly on failure unless explicitly refreshed? Don't permanently hide once server starts.
				continue
			}
			ids = fetched
			s.provMu.Lock()
			s.discoveredCache[provName] = discoveredCacheEntry{
				models:    fetched,
				fetchedAt: time.Now(),
			}
			s.provMu.Unlock()
		}

		for _, mid := range ids {
			key := provName + "/" + mid
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			options = append(options, ModelOption{
				ID:                   key,
				Name:                 mid + " (" + provName + ")",
				Provider:             provName,
				Model:                mid,
				ContextWindow:        store.DefaultContextWindow,
				ContextWindowDefault: true,
				Discovered:           true,
			})
		}
	}

	return options
}

func (s *Server) effectiveDefaultModel(ctx context.Context, cfg store.Config, providers map[string]llm.Provider, models []ModelOption) string {
	if dm := strings.TrimSpace(cfg.Agent.DefaultModel); dm != "" {
		return dm
	}
	if len(models) > 0 {
		return models[0].ID
	}
	_ = ctx
	_ = providers
	return ""
}

type resolvedModel struct {
	Key      string
	Provider llm.Provider
	ModelID  string
	BaseURL  string
}

func (s *Server) resolveModel(ctx context.Context, cfg store.Config, providers map[string]llm.Provider, requestedKey string) (resolvedModel, error) {
	key := strings.TrimSpace(requestedKey)
	if key == "" {
		models := s.listModelOptions(ctx, cfg, providers, false)
		key = s.effectiveDefaultModel(ctx, cfg, providers, models)
	}
	if key == "" {
		return resolvedModel{}, fmt.Errorf("no model configured or discovered; define models in config.json or start a provider with auto_discover enabled")
	}

	if mc, ok := cfg.Models[key]; ok {
		prov, exists := providers[mc.Provider]
		if !exists {
			return resolvedModel{}, fmt.Errorf("model %q references unknown provider %q", key, mc.Provider)
		}
		return resolvedModel{
			Key:      key,
			Provider: prov,
			ModelID:  mc.Model,
			BaseURL:  cfg.Providers[mc.Provider].BaseURL,
		}, nil
	}

	provName, modelID, hasSlash := strings.Cut(key, "/")
	if hasSlash && modelID != "" {
		prov, exists := providers[provName]
		if !exists {
			return resolvedModel{}, fmt.Errorf("unknown provider %q in model %q", provName, key)
		}
		return resolvedModel{
			Key:      key,
			Provider: prov,
			ModelID:  modelID,
			BaseURL:  cfg.Providers[provName].BaseURL,
		}, nil
	}

	return resolvedModel{}, fmt.Errorf("unknown model %q", key)
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	tools := []string{}
	if s.cfg.Registry != nil {
		tools = s.cfg.Registry.Names()
	}

	homeDir := s.cfg.HomeDir
	if homeDir == "" && s.cfg.Store != nil {
		homeDir = s.cfg.Store.HomeDir()
	}

	cfg, providers, _, managed := s.currentConfigAndProviders()
	if !managed {
		writeJSON(w, http.StatusOK, map[string]any{
			"model":         s.cfg.Model,
			"default_model": s.cfg.Model,
			"base_url":      s.cfg.BaseURL,
			"workdir":       s.cfg.Workdir,
			"home_dir":      homeDir,
			"tools":         tools,
			"max_steps":     s.cfg.MaxSteps,
			"models":        []ModelOption{},
		})
		return
	}

	refresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	models := s.listModelOptions(r.Context(), cfg, providers, refresh)
	defaultModel := s.effectiveDefaultModel(r.Context(), cfg, providers, models)
	baseURL := ""
	if defaultModel != "" {
		if rm, err := s.resolveModel(r.Context(), cfg, providers, defaultModel); err == nil {
			baseURL = rm.BaseURL
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"model":         defaultModel,
		"default_model": defaultModel,
		"base_url":      baseURL,
		"workdir":       s.cfg.Workdir,
		"home_dir":      homeDir,
		"tools":         tools,
		"max_steps":     cfg.Agent.MaxSteps,
		"models":        models,
	})
}

func (s *Server) handleListSessions(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	list := make([]store.SessionMeta, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sess.mu.Lock()
		list = append(list, sess.metaLocked())
		sess.mu.Unlock()
	}
	s.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool {
		if list[i].UpdatedAt.Equal(list[j].UpdatedAt) {
			return list[i].CreatedAt.After(list[j].CreatedAt)
		}
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})
	writeJSON(w, http.StatusOK, list)
}

type createSessionRequest struct {
	Model string `json:"model"`
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
	}

	modelKey := strings.TrimSpace(req.Model)
	if cfg, providers, _, managed := s.currentConfigAndProviders(); managed {
		if modelKey == "" {
			models := s.listModelOptions(r.Context(), cfg, providers, false)
			modelKey = s.effectiveDefaultModel(r.Context(), cfg, providers, models)
		} else if _, err := s.resolveModel(r.Context(), cfg, providers, modelKey); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	now := time.Now().UTC()
	id := newSessionID()
	sess := &Session{
		ID:        id,
		Title:     "",
		Workdir:   s.cfg.Workdir,
		Model:     modelKey,
		CreatedAt: now,
		UpdatedAt: now,
		Entries:   []store.MessageEntry{},
		loaded:    true,
	}

	if s.cfg.Store != nil {
		if err := s.cfg.Store.CreateSession(sess.metaLocked()); err != nil {
			http.Error(w, fmt.Sprintf("failed to persist session: %v", err), http.StatusInternalServerError)
			return
		}
	}

	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()

	writeJSON(w, http.StatusCreated, sess)
}

func (s *Server) getSession(id string) (*Session, bool) {
	s.mu.RLock()
	sess, ok := s.sessions[id]
	s.mu.RUnlock()
	return sess, ok
}

func (s *Server) ensureLoaded(sess *Session) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.loaded || s.cfg.Store == nil {
		sess.loaded = true
		return nil
	}
	loaded, err := s.cfg.Store.LoadSession(sess.ID)
	if err != nil {
		return err
	}
	sess.Title = loaded.Meta.Title
	sess.Workdir = loaded.Meta.Workdir
	sess.Model = loaded.Meta.Model
	if !loaded.Meta.CreatedAt.IsZero() {
		sess.CreatedAt = loaded.Meta.CreatedAt
	}
	if !loaded.Meta.UpdatedAt.IsZero() {
		sess.UpdatedAt = loaded.Meta.UpdatedAt
	}
	sess.Entries = loaded.Messages
	sess.Compactions = loaded.Compactions
	if sess.Compactions == nil {
		sess.Compactions = []store.CompactionEntry{}
	}
	sess.MessageCount = len(loaded.Messages)
	sess.loaded = true
	return nil
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.getSession(r.PathValue("id"))
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if err := s.ensureLoaded(sess); err != nil {
		http.Error(w, fmt.Sprintf("failed to load session: %v", err), http.StatusInternalServerError)
		return
	}

	ctxWindow := store.DefaultContextWindow
	ctxWindowDefault := true
	sess.mu.Lock()
	entries := make([]store.MessageEntry, len(sess.Entries))
	copy(entries, sess.Entries)
	compactions := make([]store.CompactionEntry, len(sess.Compactions))
	copy(compactions, sess.Compactions)
	sessionModel := sess.Model
	resp := struct {
		ID                   string                  `json:"id"`
		Title                string                  `json:"title"`
		Workdir              string                  `json:"workdir,omitempty"`
		Model                string                  `json:"model,omitempty"`
		ContextWindow        int                     `json:"context_window"`
		ContextWindowDefault bool                    `json:"context_window_default,omitempty"`
		CreatedAt            time.Time               `json:"created_at"`
		UpdatedAt            time.Time               `json:"updated_at"`
		Messages             []store.MessageEntry    `json:"messages"`
		Compactions          []store.CompactionEntry `json:"compactions"`
	}{
		ID:          sess.ID,
		Title:       sess.Title,
		Workdir:     sess.Workdir,
		Model:       sess.Model,
		CreatedAt:   sess.CreatedAt,
		UpdatedAt:   sess.UpdatedAt,
		Messages:    entries,
		Compactions: compactions,
	}
	sess.mu.Unlock()

	if cfg, _, _, managed := s.currentConfigAndProviders(); managed {
		key := strings.TrimSpace(sessionModel)
		if key == "" {
			key = strings.TrimSpace(cfg.Agent.DefaultModel)
		}
		ctxWindow, ctxWindowDefault = resolveModelContextWindow(cfg, key)
	}
	resp.ContextWindow = ctxWindow
	resp.ContextWindowDefault = ctxWindowDefault

	writeJSON(w, http.StatusOK, resp)
}

type updateModelConfigRequest struct {
	Model         string `json:"model"`
	ContextWindow int    `json:"context_window"`
}

func (s *Server) handleUpdateModelConfig(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ConfigManager == nil {
		http.Error(w, "config manager unavailable", http.StatusNotImplemented)
		return
	}
	var req updateModelConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	updatedCfg, err := s.cfg.ConfigManager.UpdateModelContextWindow(req.Model, req.ContextWindow)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	key := strings.TrimSpace(req.Model)
	ctxWindow, isDefault := resolveModelContextWindow(updatedCfg, key)
	writeJSON(w, http.StatusOK, map[string]any{
		"model":                  key,
		"context_window":         ctxWindow,
		"context_window_default": isDefault,
	})
}

type patchSessionRequest struct {
	Title *string `json:"title"`
	Model *string `json:"model"`
}

func (s *Server) handlePatchSession(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.getSession(r.PathValue("id"))
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	var req patchSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}

	if req.Model != nil {
		modelKey := strings.TrimSpace(*req.Model)
		if cfg, providers, _, managed := s.currentConfigAndProviders(); managed && modelKey != "" {
			if _, err := s.resolveModel(r.Context(), cfg, providers, modelKey); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		req.Model = &modelKey
	}

	sess.mu.Lock()
	if req.Title != nil {
		sess.Title = strings.TrimSpace(*req.Title)
	}
	if req.Model != nil {
		sess.Model = *req.Model
	}
	sess.UpdatedAt = time.Now().UTC()
	meta := sess.metaLocked()
	sess.mu.Unlock()

	if s.cfg.Store != nil {
		if err := s.cfg.Store.UpdateSessionMeta(sess.ID, meta); err != nil {
			http.Error(w, fmt.Sprintf("failed to update session: %v", err), http.StatusInternalServerError)
			return
		}
	}

	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
	}
	s.mu.Unlock()

	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	sess.mu.Lock()
	cancel := sess.cancel
	sess.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	if s.cfg.Store != nil {
		if err := s.cfg.Store.DeleteSession(id); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("warning: failed to delete session file %s: %v", id, err)
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

type chatRequest struct {
	Message string `json:"message"`
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.getSession(r.PathValue("id"))
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if err := s.ensureLoaded(sess); err != nil {
		http.Error(w, fmt.Sprintf("failed to load session: %v", err), http.StatusInternalServerError)
		return
	}

	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if req.Message == "" {
		http.Error(w, "message is required", http.StatusBadRequest)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	sess.mu.Lock()
	sessionModel := sess.Model
	sess.mu.Unlock()

	var runOpts agent.RunOptions
	cfg, providers, _, managed := s.currentConfigAndProviders()
	if managed {
		rm, err := s.resolveModel(r.Context(), cfg, providers, sessionModel)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		maxSteps := cfg.Agent.MaxSteps
		sysPrompt := cfg.Agent.SystemPrompt
		appendPrompt := cfg.Agent.AppendSystemPrompt
		ctxWindow, ctxWindowDefault := resolveModelContextWindow(cfg, rm.Key)

		cmpCfg := &agent.CompactionRunConfig{
			Enabled:          cfg.Agent.Compaction.IsEnabled(),
			ReserveTokens:    cfg.Agent.Compaction.ReserveTokens,
			KeepRecentTokens: cfg.Agent.Compaction.KeepRecentTokens,
		}
		if cm := strings.TrimSpace(cfg.Agent.Compaction.Model); cm != "" {
			if crm, err := s.resolveModel(r.Context(), cfg, providers, cm); err == nil {
				cmpCfg.Provider = crm.Provider
				cmpCfg.Model = crm.ModelID
			}
		}

		runOpts.Provider = rm.Provider
		runOpts.Model = rm.ModelID
		runOpts.MaxSteps = &maxSteps
		runOpts.SystemPrompt = &sysPrompt
		runOpts.AppendSystemPrompt = &appendPrompt
		runOpts.ContextWindow = ctxWindow
		runOpts.ContextWindowDefault = ctxWindowDefault
		runOpts.Compaction = cmpCfg
	}

	runCtx, cancel := context.WithCancel(r.Context())
	now := time.Now().UTC()
	userEntry := store.MessageEntry{
		Message: llm.Message{
			Role:    llm.RoleUser,
			Content: req.Message,
		},
		Timestamp: now,
	}

	sess.mu.Lock()
	if sess.running {
		sess.mu.Unlock()
		cancel()
		http.Error(w, "session is already running", http.StatusConflict)
		return
	}
	sess.running = true
	sess.cancel = cancel
	sess.Entries = append(sess.Entries, userEntry)
	sess.MessageCount = len(sess.Entries)
	sess.UpdatedAt = now
	titleUpdated := false
	if sess.Title == "" {
		sess.Title = deriveSessionTitle(req.Message)
		titleUpdated = true
	}
	metaSnapshot := sess.metaLocked()
	_, latestCmp, baseOffset := store.BuildActiveHistory(sess.Entries, sess.Compactions)
	rawHistory := make([]llm.Message, len(sess.Entries)-baseOffset)
	for i := baseOffset; i < len(sess.Entries); i++ {
		rawHistory[i-baseOffset] = sess.Entries[i].Message
	}
	sess.mu.Unlock()

	runOpts.BaseMessageOffset = baseOffset
	if latestCmp != nil {
		runOpts.PreviousCompaction = &agent.CompactionState{
			Summary:       latestCmp.Summary,
			ReadFiles:     latestCmp.ReadFiles,
			ModifiedFiles: latestCmp.ModifiedFiles,
		}
	}

	if s.cfg.Store != nil {
		if err := s.cfg.Store.AppendMessages(sess.ID, userEntry); err != nil {
			log.Printf("warning: failed to persist user message for %s: %v", sess.ID, err)
		}
		if titleUpdated {
			if err := s.cfg.Store.UpdateSessionMeta(sess.ID, metaSnapshot); err != nil {
				log.Printf("warning: failed to persist session title for %s: %v", sess.ID, err)
			}
		}
	}

	defer func() {
		cancel()
		sess.mu.Lock()
		sess.running = false
		sess.cancel = nil
		sess.mu.Unlock()
	}()

	runOpts.OnCompaction = func(res agent.CompactionResult) {
		entry := store.CompactionEntry{
			ID:             res.ID,
			Trigger:        res.Trigger,
			FirstKeptIndex: res.FirstKeptIndex,
			AtMessageIndex: res.AtMessageIndex,
			TokensBefore:   res.TokensBefore,
			Summary:        res.Summary,
			ReadFiles:      res.ReadFiles,
			ModifiedFiles:  res.ModifiedFiles,
			Timestamp:      res.Timestamp,
		}
		sess.mu.Lock()
		sess.Compactions = append(sess.Compactions, entry)
		sess.UpdatedAt = entry.Timestamp
		sess.mu.Unlock()
		if s.cfg.Store != nil {
			if err := s.cfg.Store.AppendCompaction(sess.ID, entry); err != nil {
				log.Printf("warning: failed to persist compaction for %s: %v", sess.ID, err)
			}
		}
	}

	runOpts.OnStepMessages = func(recs []agent.MessageRecord) {
		if len(recs) == 0 {
			return
		}
		entries := make([]store.MessageEntry, len(recs))
		lastTS := time.Now().UTC()
		for i, rec := range recs {
			ts := rec.Timestamp
			if ts.IsZero() {
				ts = lastTS
			} else {
				lastTS = ts
			}
			entries[i] = store.MessageEntry{
				Message:    rec.Message,
				IsError:    rec.IsError,
				DurationMs: rec.DurationMs,
				Usage:      rec.Usage,
				Timestamp:  ts,
			}
		}
		sess.mu.Lock()
		sess.Entries = append(sess.Entries, entries...)
		sess.MessageCount = len(sess.Entries)
		sess.UpdatedAt = lastTS
		sess.mu.Unlock()

		if s.cfg.Store != nil {
			if err := s.cfg.Store.AppendMessages(sess.ID, entries...); err != nil {
				log.Printf("warning: failed to persist step messages for %s: %v", sess.ID, err)
			}
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	var writeMu sync.Mutex
	onEvent := func(ev agent.Event) {
		data, err := json.Marshal(ev)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
		writeMu.Unlock()
	}

	_, _ = s.cfg.Agent.RunWithOptions(runCtx, rawHistory, runOpts, onEvent)
}

type compactRequest struct {
	Instructions string `json:"instructions"`
}

func (s *Server) handleCompactSession(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.getSession(r.PathValue("id"))
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if err := s.ensureLoaded(sess); err != nil {
		http.Error(w, fmt.Sprintf("failed to load session: %v", err), http.StatusInternalServerError)
		return
	}

	var req compactRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
	}

	sess.mu.Lock()
	if sess.running {
		sess.mu.Unlock()
		http.Error(w, "session is already running", http.StatusConflict)
		return
	}
	sess.running = true
	sessionModel := sess.Model
	totalMsgs := len(sess.Entries)
	_, latestCmp, baseOffset := store.BuildActiveHistory(sess.Entries, sess.Compactions)
	rawHistory := make([]llm.Message, totalMsgs-baseOffset)
	for i := baseOffset; i < totalMsgs; i++ {
		rawHistory[i-baseOffset] = sess.Entries[i].Message
	}
	var lastUsage *llm.Usage
	for i := totalMsgs - 1; i >= baseOffset; i-- {
		if sess.Entries[i].Usage != nil && sess.Entries[i].Usage.EffectiveTotal() > 0 {
			u := *sess.Entries[i].Usage
			lastUsage = &u
			break
		}
	}
	sess.mu.Unlock()

	defer func() {
		sess.mu.Lock()
		sess.running = false
		sess.mu.Unlock()
	}()

	cfg, providers, _, managed := s.currentConfigAndProviders()
	if !managed {
		http.Error(w, "config manager unavailable", http.StatusNotImplemented)
		return
	}

	rmKey := sessionModel
	if cm := strings.TrimSpace(cfg.Agent.Compaction.Model); cm != "" {
		rmKey = cm
	}
	rm, err := s.resolveModel(r.Context(), cfg, providers, rmKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var prevSummary string
	var prevRead, prevMod []string
	if latestCmp != nil {
		prevSummary = latestCmp.Summary
		prevRead = latestCmp.ReadFiles
		prevMod = latestCmp.ModifiedFiles
	}

	tokensBefore := 0
	if lastUsage != nil {
		tokensBefore = lastUsage.EffectiveTotal()
	}

	res, err := agent.Compact(r.Context(), agent.CompactRequest{
		Provider:             rm.Provider,
		Model:                rm.ModelID,
		Messages:             rawHistory,
		BaseMessageIndex:     baseOffset,
		TotalSessionMessages: totalMsgs,
		PreviousSummary:      prevSummary,
		PrevReadFiles:        prevRead,
		PrevModifiedFiles:    prevMod,
		KeepRecentTokens:     cfg.Agent.Compaction.KeepRecentTokens,
		Trigger:              "manual",
		CustomInstructions:   strings.TrimSpace(req.Instructions),
		TokensBefore:         tokensBefore,
	})
	if err != nil {
		if errors.Is(err, agent.ErrNothingToCompact) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, fmt.Sprintf("compaction failed: %v", err), http.StatusInternalServerError)
		return
	}

	entry := store.CompactionEntry{
		ID:             res.ID,
		Trigger:        res.Trigger,
		FirstKeptIndex: res.FirstKeptIndex,
		AtMessageIndex: res.AtMessageIndex,
		TokensBefore:   res.TokensBefore,
		Summary:        res.Summary,
		ReadFiles:      res.ReadFiles,
		ModifiedFiles:  res.ModifiedFiles,
		Timestamp:      res.Timestamp,
	}

	sess.mu.Lock()
	sess.Compactions = append(sess.Compactions, entry)
	sess.UpdatedAt = entry.Timestamp
	sess.mu.Unlock()

	if s.cfg.Store != nil {
		if err := s.cfg.Store.AppendCompaction(sess.ID, entry); err != nil {
			http.Error(w, fmt.Sprintf("failed to persist compaction: %v", err), http.StatusInternalServerError)
			return
		}
	}

	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.getSession(r.PathValue("id"))
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	sess.mu.Lock()
	cancel := sess.cancel
	running := sess.running
	sess.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": running})
}

func (s *Session) metaLocked() store.SessionMeta {
	return store.SessionMeta{
		ID:           s.ID,
		Title:        s.Title,
		Workdir:      s.Workdir,
		Model:        s.Model,
		CreatedAt:    s.CreatedAt,
		UpdatedAt:    s.UpdatedAt,
		MessageCount: s.MessageCount,
	}
}

func deriveSessionTitle(message string) string {
	single := strings.Join(strings.Fields(message), " ")
	runes := []rune(single)
	if len(runes) > maxSessionTitleRunes {
		return string(runes[:maxSessionTitleRunes]) + "..."
	}
	return single
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func newSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
