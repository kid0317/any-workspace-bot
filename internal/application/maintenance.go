package application

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
)

func MaintenanceToken(password string) string {
	sum := sha256.Sum256([]byte("anybot-local-maintenance-v1:" + password))
	return hex.EncodeToString(sum[:])
}

// MaintenanceHandler is available only on the existing loopback listener.
func MaintenanceHandler(next http.Handler, token string, prepare func() bool, resume func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/restart/prepare" && r.URL.Path != "/admin/restart/resume" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodPost || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/admin/restart/resume" {
			resume()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !prepare() {
			http.Error(w, "busy", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
