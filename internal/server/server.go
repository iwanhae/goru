package server

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"

	"goru/internal/runtime"
)

//go:embed all:web/dist
var webDist embed.FS

const maxBodyBytes = 1 << 20

type Service interface {
	Config(ctx context.Context, forceRefresh bool) (runtime.ConfigSnapshot, error)
	UpdateModelContextWindow(modelKey string, contextWindow int) (runtime.ModelContextUpdate, error)
	ListSessions() []runtime.SessionSummary
	CreateSession(ctx context.Context, model string) (runtime.SessionDetail, error)
	GetSession(id string) (runtime.SessionDetail, error)
	PatchSession(ctx context.Context, id string, patch runtime.PatchSessionInput) (runtime.SessionSummary, error)
	DeleteSession(id string) error
	Chat(ctx context.Context, id string, message string, onStart func(), onEvent func(runtime.Event)) error
	CompactSession(ctx context.Context, id string, instructions string) (runtime.Compaction, error)
	CancelSession(id string) (bool, error)
}

type Server struct {
	svc        Service
	mux        *http.ServeMux
	staticFS   fs.FS
	fileServer http.Handler
	hosts      map[string]bool
}

func New(svc Service, listenAddr string) (*Server, error) {
	if svc == nil {
		return nil, fmt.Errorf("server: service is required")
	}
	staticFS, err := fs.Sub(webDist, "web/dist")
	if err != nil {
		return nil, fmt.Errorf("server: embed web/dist: %w", err)
	}
	if !isLoopbackHost(listenHost(listenAddr)) {
		log.Printf("warning: server.addr %s is reachable from other hosts; goru has no authentication, keep it on a trusted network", listenAddr)
	}
	s := &Server{
		svc:        svc,
		mux:        http.NewServeMux(),
		staticFS:   staticFS,
		fileServer: http.FileServer(http.FS(staticFS)),
		hosts:      trustedHosts(listenAddr),
	}
	s.routes()
	return s, nil
}

func listenHost(listenAddr string) string {
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return listenAddr
	}
	return strings.Trim(host, "[]")
}

func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func trustedHosts(listenAddr string) map[string]bool {
	host := listenHost(listenAddr)
	if host == "" || host == "0.0.0.0" || host == "::" {
		return nil
	}
	return map[string]bool{
		strings.ToLower(host): true,
		"localhost":           true,
		"127.0.0.1":           true,
		"::1":                 true,
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	if strings.HasPrefix(r.URL.Path, "/api/") && !s.trusted(r) {
		http.Error(w, "request host or origin is not allowed", http.StatusForbidden)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) trusted(r *http.Request) bool {
	if s.hosts != nil {
		if !s.hosts[strings.ToLower(listenHost(r.Host))] {
			return false
		}
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && strings.EqualFold(u.Host, r.Host)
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
	s.mux.HandleFunc("/api/", http.NotFound)
	s.mux.HandleFunc("/", s.handleStatic)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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

	if strings.HasPrefix(cleaned, "assets/") {
		http.NotFound(w, r)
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

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh")
	forceRefresh := refresh == "1" || strings.EqualFold(refresh, "true")
	snapshot, err := s.svc.Config(r.Context(), forceRefresh)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

type updateModelConfigRequest struct {
	Model         string `json:"model"`
	ContextWindow *int   `json:"context_window"`
}

func (s *Server) handleUpdateModelConfig(w http.ResponseWriter, r *http.Request) {
	var req updateModelConfigRequest
	if err := decodeJSON(w, r, &req, false); err != nil {
		writeError(w, err)
		return
	}
	if req.ContextWindow == nil {
		writeError(w, &requestError{status: http.StatusBadRequest, message: "context_window is required"})
		return
	}
	updated, err := s.svc.UpdateModelContextWindow(req.Model, *req.ContextWindow)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListSessions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.ListSessions())
}

type createSessionRequest struct {
	Model string `json:"model"`
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionRequest
	if err := decodeJSON(w, r, &req, true); err != nil {
		writeError(w, err)
		return
	}
	detail, err := s.svc.CreateSession(r.Context(), req.Model)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	detail, err := s.svc.GetSession(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handlePatchSession(w http.ResponseWriter, r *http.Request) {
	var patch runtime.PatchSessionInput
	if err := decodeJSON(w, r, &patch, false); err != nil {
		writeError(w, err)
		return
	}
	summary, err := s.svc.PatchSession(r.Context(), r.PathValue("id"), patch)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteSession(r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type chatRequest struct {
	Message string `json:"message"`
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := decodeJSON(w, r, &req, false); err != nil {
		writeError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	stream := &eventStream{w: w, flusher: flusher}
	if err := s.svc.Chat(r.Context(), r.PathValue("id"), req.Message, stream.start, stream.send); err != nil && !stream.started() {
		writeError(w, err)
	}
}

type eventStream struct {
	mu      sync.Mutex
	w       http.ResponseWriter
	flusher http.Flusher
	open    bool
}

func (s *eventStream) start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open {
		return
	}
	s.open = true
	s.w.Header().Set("Content-Type", "text/event-stream")
	s.w.Header().Set("Cache-Control", "no-cache")
	s.w.Header().Set("Connection", "keep-alive")
	s.w.WriteHeader(http.StatusOK)
	s.flusher.Flush()
}

func (s *eventStream) started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open
}

func (s *eventStream) send(ev runtime.Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = fmt.Fprintf(s.w, "data: %s\n\n", data)
	s.flusher.Flush()
}

type compactRequest struct {
	Instructions string `json:"instructions"`
}

func (s *Server) handleCompactSession(w http.ResponseWriter, r *http.Request) {
	var req compactRequest
	if err := decodeJSON(w, r, &req, true); err != nil {
		writeError(w, err)
		return
	}
	entry, err := s.svc.CompactSession(r.Context(), r.PathValue("id"), req.Instructions)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	cancelled, err := s.svc.CancelSession(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": cancelled})
}

type requestError struct {
	status  int
	message string
}

func (e *requestError) Error() string {
	return e.message
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, optionalBody bool) error {
	if r.ContentLength > 0 || len(r.TransferEncoding) > 0 || r.Header.Get("Content-Type") != "" {
		parsed, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || parsed != "application/json" {
			return &requestError{status: http.StatusUnsupportedMediaType, message: "expected Content-Type: application/json"}
		}
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	err := dec.Decode(dst)
	if errors.Is(err, io.EOF) && optionalBody {
		return nil
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return &requestError{status: http.StatusRequestEntityTooLarge, message: "request body exceeds 1 MiB"}
		}
		return &requestError{status: http.StatusBadRequest, message: "invalid JSON body"}
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return &requestError{status: http.StatusBadRequest, message: "unexpected data after the JSON body"}
	}
	return nil
}

func errorStatus(err error) int {
	var reqErr *requestError
	if errors.As(err, &reqErr) {
		return reqErr.status
	}
	switch {
	case errors.Is(err, runtime.ErrSessionNotFound):
		return http.StatusNotFound
	case errors.Is(err, runtime.ErrSessionRunning):
		return http.StatusConflict
	case errors.Is(err, runtime.ErrInvalidModel),
		errors.Is(err, runtime.ErrInvalidInput),
		errors.Is(err, runtime.ErrNothingToCompact):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func writeError(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), errorStatus(err))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
