package server

import (
	"crypto/subtle"
	"net/http"
	"strconv"
	"strings"
)

// validHost accepts only 127.0.0.1 and localhost with the exact listening
// port, blocking DNS rebinding and cross-port requests.
func (s *Server) validHost(host string) bool {
	if host == "" {
		return false
	}
	port := strconv.Itoa(s.port)
	return strings.EqualFold(host, "127.0.0.1:"+port) || strings.EqualFold(host, "localhost:"+port)
}

// validOrigin accepts only the http origins of the loopback hosts on the
// listening port.
func (s *Server) validOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	port := strconv.Itoa(s.port)
	return origin == "http://127.0.0.1:"+port || origin == "http://localhost:"+port
}

// authenticated checks the Authorization bearer token first, then the auth
// cookie. A present but invalid Authorization header is rejected even if a
// cookie is also sent.
func (s *Server) authenticated(r *http.Request) bool {
	if authz := r.Header.Get("Authorization"); authz != "" {
		const prefix = "bearer "
		if len(authz) <= len(prefix) || !strings.EqualFold(authz[:len(prefix)], prefix) {
			return false
		}
		return tokenEqual(strings.TrimSpace(authz[len(prefix):]), s.token)
	}
	cookie, err := r.Cookie(authCookieName)
	if err != nil {
		return false
	}
	return tokenEqual(cookie.Value, s.token)
}

// handleRoot serves the placeholder page or completes the browser token flow
// (GET /?token=<token> sets the cookie and redirects to /).
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	if r.URL.Query().Has("token") {
		if !tokenEqual(r.URL.Query().Get("token"), s.token) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid token")
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     authCookieName,
			Value:    s.token,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
		w.Header().Set("Location", "/")
		w.WriteHeader(http.StatusSeeOther)
		return
	}
	s.serveStatic(w, r)
}

func tokenEqual(got, want string) bool {
	if len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
