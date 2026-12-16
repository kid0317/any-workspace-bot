package channelconfig

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"net/http"
	"regexp"
)

type Request struct {
	App     string `json:"app"`
	Channel string `json:"channel"`
	Selection
	Definition *config.DefinitionChange `json:"definition,omitempty"`
}

var codePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func (s *Service) Handler(next http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/agent-config" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "local_control_unauthorized"})
			return
		}
		if r.Method != "POST" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req Request
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		d.DisallowUnknownFields()
		if d.Decode(&req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "control_request_invalid"})
			return
		}
		var result any
		var err error
		switch r.URL.Query().Get("operation") {
		case "definition":
			if req.Definition == nil {
				err = errors.New("definition_request_required")
			} else {
				result, err = s.EditDefinition(r.Context(), *req.Definition)
			}
		case "options":
			result = map[string]any{"routes": s.Options(), "scope": "configured_routes_not_account_verification"}
		case "show":
			result, err = s.Show(r.Context(), req.App, req.Channel)
		case "set":
			result, err = s.Set(r.Context(), req.App, req.Channel, req.Selection, false)
		case "inherit":
			result, err = s.Set(r.Context(), req.App, req.Channel, req.Selection, true)
		case "reload":
			err = s.Reload(r.Context())
			result = map[string]any{"reloaded": err == nil, "restart_required": false}
		default:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "control_operation_invalid"})
			return
		}
		if err != nil {
			code := err.Error()
			if !codePattern.MatchString(code) {
				code = "agent_config_operation_failed"
			}
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	})
}
