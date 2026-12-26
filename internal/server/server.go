package server

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/tool"
)

//go:embed all:web/dist
var webDist embed.FS

// Config configures the HTTP server metadata exposed via /api/config.
type Config struct {
	Agent    *agent.Agent
	Registry *tool.Registry
	Model    string
	BaseURL  string
	Workdir  string
	MaxSteps int
}

// Session stores conversation history and runtime cancellation state.
type Session struct {
	ID        string        `json:"id"`
	CreatedAt time.Time     `json:"created_at"`
	Messages  []llm.Message `json:"messages"`

	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
}

type sessionSummary struct {
	ID           string    `json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	MessageCount int       `json:"message_count"`
}

// Server exposes REST and SSE endpoints for interacting with the agent.
type Server struct {
	cfg        Config
	mux        *http.ServeMux
	staticFS   fs.FS
	fileServer http.Handler
	mu         sync.RWMutex
	sessions   map[string]*Session
}

// New creates a configured Server implementing http.Handler.
func New(cfg Config) *Server {
	sub, err := fs.Sub(webDist, "web/dist")
	if err != nil {
		panic(fmt.Sprintf("embed web/dist: %v", err))
	}
	s := &Server{
		cfg:        cfg,
		mux:        http.NewServeMux(),
		staticFS:   sub,
		fileServer: http.FileServer(http.FS(sub)),
		sessions:   make(map[string]*Session),
	}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/config", s.handleConfig)
	s.mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	s.mux.HandleFunc("POST /api/sessions", s.handleCreateSession)
	s.mux.HandleFunc("GET /api/sessions/{id}", s.handleGetSession)
	s.mux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	s.mux.HandleFunc("POST /api/sessions/{id}/chat", s.handleChat)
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

func (s *Server) handleConfig(w http.ResponseWriter, _ *http.Request) {
	var tools []string
	if s.cfg.Registry != nil {
		tools = s.cfg.Registry.Names()
	} else {
		tools = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"model":     s.cfg.Model,
		"base_url":  s.cfg.BaseURL,
		"workdir":   s.cfg.Workdir,
		"tools":     tools,
		"max_steps": s.cfg.MaxSteps,
	})
}

func (s *Server) handleListSessions(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	list := make([]sessionSummary, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sess.mu.Lock()
		list = append(list, sessionSummary{
			ID:           sess.ID,
			CreatedAt:    sess.CreatedAt,
			MessageCount: len(sess.Messages),
		})
		sess.mu.Unlock()
	}
	s.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateSession(w http.ResponseWriter, _ *http.Request) {
	id := newSessionID()
	sess := &Session{
		ID:        id,
		CreatedAt: time.Now().UTC(),
		Messages:  []llm.Message{},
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

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.getSession(r.PathValue("id"))
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	sess.mu.Lock()
	msgs := make([]llm.Message, len(sess.Messages))
	copy(msgs, sess.Messages)
	resp := struct {
		ID        string        `json:"id"`
		CreatedAt time.Time     `json:"created_at"`
		Messages  []llm.Message `json:"messages"`
	}{
		ID:        sess.ID,
		CreatedAt: sess.CreatedAt,
		Messages:  msgs,
	}
	sess.mu.Unlock()

	writeJSON(w, http.StatusOK, resp)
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

	runCtx, cancel := context.WithCancel(r.Context())

	sess.mu.Lock()
	if sess.running {
		sess.mu.Unlock()
		cancel()
		http.Error(w, "session is already running", http.StatusConflict)
		return
	}
	sess.running = true
	sess.cancel = cancel
	history := make([]llm.Message, len(sess.Messages)+1)
	copy(history, sess.Messages)
	history[len(sess.Messages)] = llm.Message{
		Role:    llm.RoleUser,
		Content: req.Message,
	}
	sess.Messages = history
	sess.mu.Unlock()

	defer func() {
		cancel()
		sess.mu.Lock()
		sess.running = false
		sess.cancel = nil
		sess.mu.Unlock()
	}()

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

	updated, _ := s.cfg.Agent.Run(runCtx, history, onEvent)

	sess.mu.Lock()
	sess.Messages = updated
	sess.mu.Unlock()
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
