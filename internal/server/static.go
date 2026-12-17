package server

import (
	"errors"
	"io/fs"
	"net/http"
	"strings"
)

// contentSecurityPolicy restricts the UI to same-origin assets. The embedded
// HTML has no inline scripts, inline styles, or external requests.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// staticTypes maps public static paths to content types. Only these exact
// names are served; anything else is 404.
var staticTypes = map[string]string{
	"index.html":  "text/html; charset=utf-8",
	"app.js":      "text/javascript; charset=utf-8",
	"style.css":   "text/css; charset=utf-8",
	"favicon.ico": "image/x-icon",
}

// serveStatic serves the embedded web assets without auth. The files contain
// no session data.
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	contentType, ok := staticTypes[name]
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	data, err := fs.ReadFile(s.staticFS, name)
	if errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to read static asset")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.WriteHeader(http.StatusOK)
	// The client may disconnect during the write; the response is committed.
	_, _ = w.Write(data)
}
