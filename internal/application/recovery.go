package application

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
)

type RecoveryRequest struct {
	App                    string `json:"app"`
	Channel                string `json:"channel"`
	ExpectedRun            string `json:"expected_run"`
	ConfirmStopped         bool   `json:"confirm_stopped"`
	ConfirmEffectsReviewed bool   `json:"confirm_effects_reviewed"`
}

func RecoveryHandler(next http.Handler, token string, recover func(context.Context, RecoveryRequest) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/channel/recover" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fail := func(code string, status int) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			fail("local_control_unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			fail("control_method_invalid", http.StatusMethodNotAllowed)
			return
		}
		var req RecoveryRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		d.DisallowUnknownFields()
		if d.Decode(&req) != nil || req.App == "" || req.Channel == "" || req.ExpectedRun == "" || !req.ConfirmStopped || !req.ConfirmEffectsReviewed {
			fail("recovery_identity_and_acknowledgements_required", http.StatusBadRequest)
			return
		}
		if err := recover(r.Context(), req); err != nil {
			fail("channel_recovery_conflict_or_busy", http.StatusConflict)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"recovered": true, "expected_run": req.ExpectedRun, "prior_effects_not_replayed": true})
	})
}
