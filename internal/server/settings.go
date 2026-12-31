package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"goru/internal/runtime"
)

func decodeSettingsJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	var raw json.RawMessage
	if err := decodeJSON(w, r, &raw, false); err != nil {
		var reqErr *requestError
		if errors.As(err, &reqErr) && reqErr.status == http.StatusBadRequest {
			writeJSON(w, http.StatusBadRequest, runtime.SettingsErrorBody{
				Code:    runtime.SettingsCodeValidationFailed,
				Message: reqErr.message,
			})
			return false
		}
		writeError(w, err)
		return false
	}
	if hasBaseRevisionField(dst) {
		if rawRevision, ok := lastJSONField(raw, "base_revision"); ok && !validRevisionJSON(rawRevision) {
			writeSettingsValidationError(w, "base_revision", "base_revision must be a non-negative integer")
			return false
		}
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		writeJSON(w, http.StatusBadRequest, runtime.SettingsErrorBody{
			Code:    runtime.SettingsCodeValidationFailed,
			Message: "invalid JSON body",
		})
		return false
	}
	return true
}

func hasBaseRevisionField(dst any) bool {
	typ := reflect.TypeOf(dst)
	if typ == nil {
		return false
	}
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return false
	}
	for i := 0; i < typ.NumField(); i++ {
		jsonName := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if jsonName == "base_revision" {
			return true
		}
	}
	return false
}

func lastJSONField(raw json.RawMessage, name string) (json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return nil, false
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		return nil, false
	}
	var value json.RawMessage
	found := false
	for decoder.More() {
		keyToken, keyErr := decoder.Token()
		if keyErr != nil {
			return nil, false
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, false
		}
		var fieldValue json.RawMessage
		if decodeErr := decoder.Decode(&fieldValue); decodeErr != nil {
			return nil, false
		}
		if strings.EqualFold(key, name) {
			value = fieldValue
			found = true
		}
	}
	return value, found
}

func validRevisionJSON(raw json.RawMessage) bool {
	var revision *uint64
	if err := json.Unmarshal(raw, &revision); err != nil {
		return false
	}
	return revision != nil
}

func writeSettingsValidationError(w http.ResponseWriter, field, message string) {
	writeJSON(w, http.StatusUnprocessableEntity, runtime.SettingsErrorBody{
		Code:    runtime.SettingsCodeValidationFailed,
		Message: message,
		Field:   field,
	})
}

func parseBaseRevision(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	raw := r.URL.Query().Get("base_revision")
	if raw == "" {
		writeSettingsValidationError(w, "base_revision", "base_revision is required")
		return 0, false
	}
	revision, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		writeSettingsValidationError(w, "base_revision", "base_revision must be a non-negative integer")
		return 0, false
	}
	return revision, true
}

func settingsErrorStatus(code string) (int, bool) {
	switch code {
	case runtime.SettingsCodeRevisionConflict, runtime.SettingsCodeInUse:
		return http.StatusConflict, true
	case runtime.SettingsCodeValidationFailed:
		return http.StatusUnprocessableEntity, true
	case runtime.SettingsCodeNotFound:
		return http.StatusNotFound, true
	case runtime.SettingsCodeAuthFailed:
		return http.StatusBadGateway, true
	default:
		return 0, false
	}
}

func writeSettingsServiceError(w http.ResponseWriter, err error) {
	var settingsErr *runtime.SettingsError
	if errors.As(err, &settingsErr) {
		status, ok := settingsErrorStatus(settingsErr.Code)
		if !ok {
			writePlainText(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, status, runtime.SettingsErrorBody{
			Code:    settingsErr.Code,
			Message: settingsErr.Message,
			Field:   settingsErr.Field,
			UsedBy:  settingsErr.UsedBy,
		})
		return
	}
	writeError(w, err)
}

func writeSettingsSnapshot(w http.ResponseWriter, snapshot runtime.SettingsSnapshot, err error) {
	if err != nil {
		writeSettingsServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func writeProviderTestResult(w http.ResponseWriter, result runtime.ProviderTestResult, err error) {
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
	var req runtime.ProviderCreateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.CreateProvider(r.Context(), req)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateProvider(w http.ResponseWriter, r *http.Request) {
	var req runtime.ProviderUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.UpdateProvider(r.Context(), r.PathValue("name"), req)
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
	var req runtime.ProviderTestRequest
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
	var req runtime.ModelCreateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.CreateModelAlias(r.Context(), req)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateModelAlias(w http.ResponseWriter, r *http.Request) {
	var req runtime.ModelUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.UpdateModelAlias(r.Context(), r.PathValue("alias"), req)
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
	var req runtime.ModelContextUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.UpdateModelContextWindow(r.Context(), req)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateAgentSettings(w http.ResponseWriter, r *http.Request) {
	var req runtime.AgentUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.UpdateAgentSettings(r.Context(), req)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateToolsSettings(w http.ResponseWriter, r *http.Request) {
	var req runtime.ToolsUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.UpdateToolsSettings(r.Context(), req)
	writeSettingsSnapshot(w, snapshot, err)
}

func (s *Server) handleUpdateServerSettings(w http.ResponseWriter, r *http.Request) {
	var req runtime.ServerUpdateRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	snapshot, err := s.svc.UpdateServerSettings(r.Context(), req)
	writeSettingsSnapshot(w, snapshot, err)
}
