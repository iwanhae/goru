package server

import (
	"errors"
	"net/http"
	"strconv"

	"goru/apps/coding/workspace"
)

func decodeSettingsJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := decodeJSON(w, r, dst, false); err != nil {
		var reqErr *requestError
		if errors.As(err, &reqErr) && reqErr.status == http.StatusBadRequest {
			writeJSON(w, http.StatusBadRequest, workspace.SettingsErrorBody{
				Code:    workspace.SettingsCodeValidationFailed,
				Message: reqErr.message,
			})
			return false
		}
		writeError(w, err)
		return false
	}
	return true
}

func writeSettingsValidationError(w http.ResponseWriter, field, message string) {
	writeJSON(w, http.StatusUnprocessableEntity, workspace.SettingsErrorBody{
		Code:    workspace.SettingsCodeValidationFailed,
		Message: message,
		Field:   field,
	})
}

func parseBaseRevision(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	values := r.URL.Query()["base_revision"]
	if len(values) == 0 || (len(values) == 1 && values[0] == "") {
		writeSettingsValidationError(w, "base_revision", "base_revision is required")
		return 0, false
	}
	if len(values) != 1 {
		writeSettingsValidationError(w, "base_revision", "base_revision must be specified once")
		return 0, false
	}
	revision, err := strconv.ParseUint(values[0], 10, 64)
	if err != nil || revision == 0 {
		writeSettingsValidationError(w, "base_revision", "base_revision must be a positive integer")
		return 0, false
	}
	return revision, true
}

func settingsErrorStatus(code string) (int, bool) {
	switch code {
	case workspace.SettingsCodeRevisionConflict, workspace.SettingsCodeInUse:
		return http.StatusConflict, true
	case workspace.SettingsCodeValidationFailed:
		return http.StatusUnprocessableEntity, true
	case workspace.SettingsCodeNotFound:
		return http.StatusNotFound, true
	case workspace.SettingsCodeAuthFailed:
		return http.StatusBadGateway, true
	default:
		return 0, false
	}
}

func writeSettingsServiceError(w http.ResponseWriter, err error) {
	var settingsErr *workspace.SettingsError
	if errors.As(err, &settingsErr) {
		status, ok := settingsErrorStatus(settingsErr.Code)
		if !ok {
			writePlainText(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, status, workspace.SettingsErrorBody{
			Code:    settingsErr.Code,
			Message: settingsErr.Message,
			Field:   settingsErr.Field,
			UsedBy:  settingsErr.UsedBy,
		})
		return
	}
	writeError(w, err)
}

func writeSettingsSnapshot(w http.ResponseWriter, snapshot workspace.SettingsSnapshot, err error) {
	if err != nil {
		writeSettingsServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func writeProviderTestResult(w http.ResponseWriter, result workspace.ProviderTestResult, err error) {
	if err != nil {
		writeSettingsServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	snapshot, err := s.svc.GetSettings(r.Context())
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleCreateProvider(w http.ResponseWriter, r *http.Request) {
	var req workspace.ProviderCreateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.CreateProvider(r.Context(), req, revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateProvider(w http.ResponseWriter, r *http.Request) {
	var req workspace.ProviderUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.UpdateProvider(r.Context(), r.PathValue("name"), req, revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleDeleteProvider(w http.ResponseWriter, r *http.Request) {
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.DeleteProvider(r.Context(), r.PathValue("name"), revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleTestProvider(w http.ResponseWriter, r *http.Request) {
	var req workspace.ProviderTestRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	result, err := s.svc.TestProvider(r.Context(), req)
	writeProviderTestResult(w, result, err)
}

func (s *Server) handleDiscoverProvider(w http.ResponseWriter, r *http.Request) {
	result, err := s.svc.DiscoverProvider(r.Context(), r.PathValue("name"))
	writeProviderTestResult(w, result, err)
}

func (s *Server) handleStartProviderOAuth(w http.ResponseWriter, r *http.Request) {
	result, err := s.svc.StartProviderOAuth(r.Context(), r.PathValue("name"))
	if err != nil {
		writeSettingsServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handlePollProviderOAuth(w http.ResponseWriter, r *http.Request) {
	result, err := s.svc.PollProviderOAuth(r.Context(), r.PathValue("name"), r.PathValue("login_id"))
	if err != nil {
		writeSettingsServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type providerOAuthOrgRequest struct {
	OrgID string `json:"org_id"`
}

func (s *Server) handleSelectProviderOAuthOrg(w http.ResponseWriter, r *http.Request) {
	var req providerOAuthOrgRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.SelectProviderOAuthOrg(r.Context(), r.PathValue("name"), r.PathValue("login_id"), req.OrgID)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleCancelProviderOAuth(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.CancelProviderOAuth(r.Context(), r.PathValue("name"), r.PathValue("login_id")); err != nil {
		writeSettingsServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSignOutProviderOAuth(w http.ResponseWriter, r *http.Request) {
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.SignOutProviderOAuth(r.Context(), r.PathValue("name"), revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleCreateModelAlias(w http.ResponseWriter, r *http.Request) {
	var req workspace.ModelCreateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.CreateModelAlias(r.Context(), req, revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateModelAlias(w http.ResponseWriter, r *http.Request) {
	var req workspace.ModelUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.UpdateModelAlias(r.Context(), r.PathValue("alias"), req, revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleDeleteModelAlias(w http.ResponseWriter, r *http.Request) {
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.DeleteModelAlias(r.Context(), r.PathValue("alias"), revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateModelContext(w http.ResponseWriter, r *http.Request) {
	var req workspace.ModelContextUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.UpdateModelContextWindow(r.Context(), req, revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateAgentSettings(w http.ResponseWriter, r *http.Request) {
	var req workspace.AgentUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.UpdateAgentSettings(r.Context(), req, revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateToolsSettings(w http.ResponseWriter, r *http.Request) {
	var req workspace.ToolsUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.UpdateToolsSettings(r.Context(), req, revision)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateServerSettings(w http.ResponseWriter, r *http.Request) {
	var req workspace.ServerUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	revision, ok := parseBaseRevision(w, r)
	if !ok {
		return
	}
	snapshot, err := s.svc.UpdateServerSettings(r.Context(), req, revision)
	writeSettingsSnapshot(w, snapshot, err)
}
