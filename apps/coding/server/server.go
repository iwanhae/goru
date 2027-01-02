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
	"net"
	"net/http"
	"path"
	"strings"

	"goru/apps/coding/workspace"
)

//go:embed all:web/dist
var webDist embed.FS

const (
	maxBodyBytes    = 1 << 20
	statusCancelled = 499
)

type ConfigService interface {
	Config(ctx context.Context, forceRefresh bool) (workspace.ConfigSnapshot, error)
	ProviderQuotas(ctx context.Context, forceRefresh bool) ([]workspace.ProviderQuota, error)
}

type SessionService interface {
	ListSessions() []workspace.SessionSummary
	CreateSession(ctx context.Context, model string) (workspace.SessionDetail, error)
	GetSession(id string) (workspace.SessionDetail, error)
	PatchSession(ctx context.Context, id string, patch workspace.PatchSessionInput) (workspace.SessionSummary, error)
	DeleteSession(id string) error
	StartChat(id string, message string) (workspace.AcceptedInput, error)
	StartCompact(id string, instructions string) (workspace.AcceptedInput, error)
	SubscribeSession(id string) (*workspace.SessionSubscription, error)
	CancelSession(id string) (bool, error)
}

type SettingsService interface {
	GetSettings(ctx context.Context) (workspace.SettingsSnapshot, error)
	CreateProvider(ctx context.Context, req workspace.ProviderCreateRequest, baseRevision uint64) (workspace.SettingsSnapshot, error)
	UpdateProvider(ctx context.Context, name string, req workspace.ProviderUpdateRequest, baseRevision uint64) (workspace.SettingsSnapshot, error)
	DeleteProvider(ctx context.Context, name string, baseRevision uint64) (workspace.SettingsSnapshot, error)
	TestProvider(ctx context.Context, req workspace.ProviderTestRequest) (workspace.ProviderTestResult, error)
	DiscoverProvider(ctx context.Context, name string) (workspace.ProviderTestResult, error)
	CreateModelAlias(ctx context.Context, req workspace.ModelCreateRequest, baseRevision uint64) (workspace.SettingsSnapshot, error)
	UpdateModelAlias(ctx context.Context, alias string, req workspace.ModelUpdateRequest, baseRevision uint64) (workspace.SettingsSnapshot, error)
	DeleteModelAlias(ctx context.Context, alias string, baseRevision uint64) (workspace.SettingsSnapshot, error)
	UpdateModelContextWindow(ctx context.Context, req workspace.ModelContextUpdateRequest, baseRevision uint64) (workspace.SettingsSnapshot, error)
	UpdateAgentSettings(ctx context.Context, req workspace.AgentUpdateRequest, baseRevision uint64) (workspace.SettingsSnapshot, error)
	UpdateToolsSettings(ctx context.Context, req workspace.ToolsUpdateRequest, baseRevision uint64) (workspace.SettingsSnapshot, error)
	UpdateServerSettings(ctx context.Context, req workspace.ServerUpdateRequest, baseRevision uint64) (workspace.SettingsSnapshot, error)
}

type OAuthService interface {
	StartProviderOAuth(ctx context.Context, name string) (workspace.OAuthLoginStart, error)
	PollProviderOAuth(ctx context.Context, name, loginID string) (workspace.OAuthLoginStatus, error)
	SelectProviderOAuthOrg(ctx context.Context, name, loginID, orgID string) (workspace.SettingsSnapshot, error)
	CancelProviderOAuth(ctx context.Context, name, loginID string) error
	SignOutProviderOAuth(ctx context.Context, name string, baseRevision uint64) (workspace.SettingsSnapshot, error)
}

type Service interface {
	ConfigService
	SessionService
	SettingsService
	OAuthService
}

type Server struct {
	svc        Service
	staticFS   fs.FS
	fileServer http.Handler
	hosts      hostPolicy
}

func New(svc Service, listenAddr string) (http.Handler, error) {
	if svc == nil {
		return nil, fmt.Errorf("server: service is required")
	}
	staticFS, err := fs.Sub(webDist, "web/dist")
	if err != nil {
		return nil, fmt.Errorf("server: embed web/dist: %w", err)
	}
	hosts, err := parseHostPolicy(listenAddr)
	if err != nil {
		return nil, err
	}
	if !workspace.IsLoopbackHost(listenHost(listenAddr)) {
		log.Printf("warning: server.addr %s is reachable from other hosts; goru has no authentication, keep it on a trusted network", listenAddr)
	}
	s := &Server{
		svc:        svc,
		staticFS:   staticFS,
		fileServer: http.FileServer(http.FS(staticFS)),
		hosts:      hosts,
	}
	return s.guard(s.routes()), nil
}

func listenHost(listenAddr string) string {
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return listenAddr
	}
	return strings.Trim(host, "[]")
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/quotas", s.handleQuotas)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("POST /api/settings/providers", s.handleCreateProvider)
	mux.HandleFunc("PATCH /api/settings/providers/{name}", s.handleUpdateProvider)
	mux.HandleFunc("DELETE /api/settings/providers/{name}", s.handleDeleteProvider)
	mux.HandleFunc("POST /api/settings/providers/test", s.handleTestProvider)
	mux.HandleFunc("POST /api/settings/providers/{name}/discover", s.handleDiscoverProvider)
	mux.HandleFunc("POST /api/settings/providers/{name}/oauth/device", s.handleStartProviderOAuth)
	mux.HandleFunc("GET /api/settings/providers/{name}/oauth/device/{login_id}", s.handlePollProviderOAuth)
	mux.HandleFunc("POST /api/settings/providers/{name}/oauth/device/{login_id}/org", s.handleSelectProviderOAuthOrg)
	mux.HandleFunc("DELETE /api/settings/providers/{name}/oauth/device/{login_id}", s.handleCancelProviderOAuth)
	mux.HandleFunc("DELETE /api/settings/providers/{name}/oauth", s.handleSignOutProviderOAuth)
	mux.HandleFunc("POST /api/settings/models", s.handleCreateModelAlias)
	mux.HandleFunc("PATCH /api/settings/models/{alias}", s.handleUpdateModelAlias)
	mux.HandleFunc("DELETE /api/settings/models/{alias}", s.handleDeleteModelAlias)
	mux.HandleFunc("PATCH /api/settings/model-context", s.handleUpdateModelContext)
	mux.HandleFunc("PATCH /api/settings/agent", s.handleUpdateAgentSettings)
	mux.HandleFunc("PATCH /api/settings/tools", s.handleUpdateToolsSettings)
	mux.HandleFunc("PATCH /api/settings/server", s.handleUpdateServerSettings)
	mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	mux.HandleFunc("POST /api/sessions", s.handleCreateSession)
	mux.HandleFunc("GET /api/sessions/{id}", s.handleGetSession)
	mux.HandleFunc("PATCH /api/sessions/{id}", s.handlePatchSession)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	mux.HandleFunc("POST /api/sessions/{id}/chat", s.handleChat)
	mux.HandleFunc("POST /api/sessions/{id}/compact", s.handleCompactSession)
	mux.HandleFunc("GET /api/sessions/{id}/events", s.handleSessionEvents)
	mux.HandleFunc("POST /api/sessions/{id}/cancel", s.handleCancel)
	mux.HandleFunc("/api/", serveNotFound)
	mux.HandleFunc("/", s.handleStatic)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/settings") {
			w.Header().Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}

func serveNotFound(w http.ResponseWriter, _ *http.Request) {
	writePlainText(w, http.StatusNotFound, "404 page not found")
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writePlainText(w, http.StatusMethodNotAllowed, "method not allowed")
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
		serveNotFound(w, r)
		return
	}
	s.serveIndexHTML(w)
}

func (s *Server) serveIndexHTML(w http.ResponseWriter) {
	data, err := fs.ReadFile(s.staticFS, "index.html")
	if err != nil {
		writePlainText(w, http.StatusInternalServerError, "frontend assets not found")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func queryForceRefresh(r *http.Request) bool {
	refresh := r.URL.Query().Get("refresh")
	return refresh == "1" || strings.EqualFold(refresh, "true")
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	snapshot, err := s.svc.Config(r.Context(), queryForceRefresh(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) handleQuotas(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	quotas, err := s.svc.ProviderQuotas(r.Context(), queryForceRefresh(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, quotas)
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
	var patch workspace.PatchSessionInput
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
	accepted, err := s.svc.StartChat(r.PathValue("id"), req.Message)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, accepted)
}

func (s *Server) handleSessionEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writePlainText(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	sub, err := s.svc.SubscribeSession(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if sub.Close != nil {
		defer sub.Close()
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	snapshot := sub.Snapshot
	writeSSE(w, snapshotEvent{Type: "snapshot", Session: &snapshot})
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-sub.Events:
			if !ok {
				return
			}
			writeSSE(w, ev)
			flusher.Flush()
		}
	}
}

type snapshotEvent struct {
	Type    string                   `json:"type"`
	Session *workspace.SessionDetail `json:"session"`
}

func writeSSE(w http.ResponseWriter, ev any) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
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
	accepted, err := s.svc.StartCompact(r.PathValue("id"), req.Instructions)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, accepted)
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
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return &requestError{status: http.StatusRequestEntityTooLarge, message: "request body exceeds 1 MiB"}
		}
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
	case errors.Is(err, context.Canceled):
		return statusCancelled
	case errors.Is(err, workspace.ErrSessionNotFound):
		return http.StatusNotFound
	case errors.Is(err, workspace.ErrInvalidModel),
		errors.Is(err, workspace.ErrInvalidInput),
		errors.Is(err, workspace.ErrNothingToCompact):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func writeError(w http.ResponseWriter, err error) {
	writePlainText(w, errorStatus(err), err.Error())
}

func writePlainText(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintln(w, message)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
