package main

import (
	"net/http"
	"strings"
)

// onlyHTTPS keeps tokens and records off unencrypted connections when the public address is an
// HTTPS one. The gateway in front says in X-Forwarded-Proto how the visitor came in. Requests
// without it, such as the health checks, did not come through the gateway.
func onlyHTTPS(publicURL string, next http.Handler) http.Handler {
	if !strings.HasPrefix(publicURL, "https://") {
		return next
	}
	home := strings.TrimRight(publicURL, "/") + "/"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("X-Forwarded-Proto") != "http":
			w.Header().Set("Strict-Transport-Security", "max-age=2592000") // 30 days
			next.ServeHTTP(w, r)
		case r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			http.Redirect(w, r, home, http.StatusPermanentRedirect)
		default: // a redirect would hide that the token was already sent in the open
			refuse(w, http.StatusForbidden, "use "+home+" instead: this connection is not encrypted. If you sent a token, get a new space")
		}
	})
}
