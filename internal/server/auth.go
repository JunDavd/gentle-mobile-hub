package server

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// BearerAuth enforces constant-time Bearer token authentication when token is non-empty.
// When token is empty (permitted only on loopback binds per config validation), requests pass through.
func BearerAuth(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	expected := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, credential, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || credential == "" {
			writeUnauthorized(w)
			return
		}
		if subtle.ConstantTimeCompare([]byte(credential), expected) != 1 {
			writeUnauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("WWW-Authenticate", `Bearer realm="gentle-mobile-hub"`)
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"unauthorized"}` + "\n"))
}
