package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/khademdev/yarkar/internal/session"
)

func baseOptions(t *testing.T) Options {
	t.Helper()
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return Options{Store: store, ProjectRoot: t.TempDir()}
}

func startServer(t *testing.T, opts Options) *Server {
	t.Helper()
	if opts.Store == nil {
		store, err := session.NewStore(t.TempDir())
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		opts.Store = store
	}
	if opts.ProjectRoot == "" {
		opts.ProjectRoot = t.TempDir()
	}
	srv, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("Serve did not return after Shutdown")
		}
	})
	return srv
}

// testClient never uses an environment proxy and can disable redirects.
func testClient(followRedirects bool) *http.Client {
	return &http.Client{
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !followRedirects {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

func doRequest(t *testing.T, client *http.Client, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, body
}

func parseErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("error body is not JSON: %q (%v)", body, err)
	}
	if env.Error.Code == "" || env.Error.Message == "" {
		t.Fatalf("error envelope incomplete: %+v", env)
	}
	return env.Error.Code
}

func TestNewValidationAndDefaults(t *testing.T) {
	if _, err := New(Options{Port: -1}); err == nil {
		t.Error("expected error for negative port")
	}
	if _, err := New(Options{Port: 70000}); err == nil {
		t.Error("expected error for port > 65535")
	}
	if _, err := New(Options{}); err == nil {
		t.Error("expected error when Store is nil")
	}

	srvA, err := New(baseOptions(t))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srvA.Close()
	srvB, err := New(baseOptions(t))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srvB.Close()

	if srvA.Token() == srvB.Token() {
		t.Error("two servers generated the same token")
	}
	for _, tok := range []string{srvA.Token(), srvB.Token()} {
		if strings.ContainsAny(tok, "=+/") {
			t.Errorf("token %q is not unpadded base64url", tok)
		}
		raw, err := base64.RawURLEncoding.DecodeString(tok)
		if err != nil || len(raw) != 32 {
			t.Errorf("token decodes to %d bytes, err=%v; want 32 bytes (256-bit)", len(raw), err)
		}
	}
	if !strings.HasPrefix(srvA.URL(), "http://127.0.0.1:") {
		t.Errorf("URL = %q", srvA.URL())
	}
	if srvA.TokenURL() != srvA.URL()+"/?token="+srvA.Token() {
		t.Errorf("TokenURL = %q", srvA.TokenURL())
	}
	if srvA.Port() == 0 {
		t.Error("Port = 0 after binding an ephemeral port")
	}

	// The listener must be bound to IPv4 loopback only.
	addr, ok := srvA.ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener addr type = %T", srvA.ln.Addr())
	}
	if !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Errorf("listener IP = %v, want 127.0.0.1", addr.IP)
	}
}

func TestInjectedTokenAndVersion(t *testing.T) {
	srv := startServer(t, Options{Token: "test-token", Version: "9.9.9"})
	client := testClient(true)
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/health", nil)
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", resp.StatusCode)
	}
	var health healthResponse
	if err := json.Unmarshal(body, &health); err != nil {
		t.Fatalf("health JSON: %v", err)
	}
	if health.Status != "ok" || health.Version != "9.9.9" || health.Protocol != "v1" {
		t.Errorf("health = %+v", health)
	}

	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/unknown", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	resp, _ = doRequest(t, client, req)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("injected token auth status = %d, want 404", resp.StatusCode)
	}
}

func TestHealthNoAuth(t *testing.T) {
	srv := startServer(t, Options{})
	client := testClient(true)
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/health", nil)
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Error("unexpected CORS header")
	}
	var health healthResponse
	if err := json.Unmarshal(body, &health); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if health != (healthResponse{Status: "ok", Version: DefaultVersion, Protocol: "v1"}) {
		t.Errorf("health = %+v", health)
	}
}

func TestHealthWrongMethod(t *testing.T) {
	srv := startServer(t, Options{})
	client := testClient(true)
	req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/v1/health", nil)
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); allow != http.MethodGet {
		t.Errorf("Allow = %q, want GET", allow)
	}
	if code := parseErrorCode(t, body); code != "method_not_allowed" {
		t.Errorf("code = %q", code)
	}
}

func TestAuthBearerAndCookie(t *testing.T) {
	srv := startServer(t, Options{Token: "secret-token"})
	client := testClient(true)

	cases := []struct {
		name   string
		header string
		cookie *http.Cookie
		want   int
		code   string
	}{
		{name: "no auth", want: http.StatusUnauthorized, code: "unauthorized"},
		{name: "bearer", header: "Bearer secret-token", want: http.StatusNotFound, code: "not_found"},
		{name: "lowercase bearer scheme", header: "bearer secret-token", want: http.StatusNotFound, code: "not_found"},
		{name: "bad bearer", header: "Bearer wrong", want: http.StatusUnauthorized, code: "unauthorized"},
		{name: "short bearer", header: "Bearer secret-toke", want: http.StatusUnauthorized, code: "unauthorized"},
		{name: "wrong scheme", header: "Basic secret-token", want: http.StatusUnauthorized, code: "unauthorized"},
		{name: "bearer without token", header: "Bearer ", want: http.StatusUnauthorized, code: "unauthorized"},
		{name: "cookie", cookie: &http.Cookie{Name: authCookieName, Value: "secret-token"}, want: http.StatusNotFound, code: "not_found"},
		{name: "bad cookie", cookie: &http.Cookie{Name: authCookieName, Value: "wrong"}, want: http.StatusUnauthorized, code: "unauthorized"},
		{name: "bad bearer with valid cookie", header: "Bearer wrong", cookie: &http.Cookie{Name: authCookieName, Value: "secret-token"}, want: http.StatusUnauthorized, code: "unauthorized"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/unknown", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}
			resp, body := doRequest(t, client, req)
			if resp.StatusCode != tc.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.want)
			}
			if code := parseErrorCode(t, body); code != tc.code {
				t.Errorf("code = %q, want %q", code, tc.code)
			}
		})
	}
}

func TestBrowserTokenFlow(t *testing.T) {
	srv := startServer(t, Options{Token: "flow-token"})
	client := testClient(false)
	clientWithRedirect := testClient(true)

	// Valid token: sets cookie and redirects to / (303).
	req, _ := http.NewRequest(http.MethodGet, srv.TokenURL(), nil)
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (body: %s)", resp.StatusCode, body)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Errorf("Location = %q, want /", loc)
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("Set-Cookie count = %d, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != authCookieName || c.Value != "flow-token" {
		t.Errorf("cookie = %s=%s", c.Name, c.Value)
	}
	if !c.HttpOnly {
		t.Error("cookie is not HttpOnly")
	}
	if c.SameSite != http.SameSiteStrictMode {
		t.Errorf("SameSite = %v, want Strict", c.SameSite)
	}
	if c.Path != "/" {
		t.Errorf("Path = %q, want /", c.Path)
	}
	if c.Secure {
		t.Error("cookie should not require Secure on loopback http")
	}

	// Cookie authenticates API requests.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/unknown", nil)
	req.AddCookie(c)
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("authenticated request status = %d, want 404", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "not_found" {
		t.Errorf("code = %q", code)
	}

	// Following the redirect chain ends on the page with the cookie kept.
	req, _ = http.NewRequest(http.MethodGet, srv.TokenURL(), nil)
	resp, body = doRequest(t, clientWithRedirect, req)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("redirected status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), `<html lang="fa" dir="rtl">`) {
		t.Errorf("redirected body is not the embedded web UI: %q", body)
	}

	// Bad and empty tokens are rejected without a cookie.
	for _, url := range []string{srv.URL() + "/?token=wrong", srv.URL() + "/?token="} {
		req, _ = http.NewRequest(http.MethodGet, url, nil)
		resp, body = doRequest(t, client, req)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s status = %d, want 401", url, resp.StatusCode)
		}
		if code := parseErrorCode(t, body); code != "unauthorized" {
			t.Errorf("%s code = %q", url, code)
		}
		if len(resp.Cookies()) != 0 {
			t.Errorf("%s set a cookie", url)
		}
	}
}

func TestHostChecks(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)
	port := srv.Port()

	cases := []struct {
		host string
		want int
		code string
	}{
		{"127.0.0.1:" + strconv.Itoa(port), http.StatusOK, ""},
		{"localhost:" + strconv.Itoa(port), http.StatusOK, ""},
		{"LOCALHOST:" + strconv.Itoa(port), http.StatusOK, ""},
		{"evil.example:" + strconv.Itoa(port), http.StatusForbidden, "invalid_host"},
		{"127.0.0.1:1", http.StatusForbidden, "invalid_host"},
		{"localhost:" + strconv.Itoa(port+1), http.StatusForbidden, "invalid_host"},
		{"127.0.0.1", http.StatusForbidden, "invalid_host"},
		{"127.0.0.1:" + strconv.Itoa(port) + ".evil.example", http.StatusForbidden, "invalid_host"},
		{"localhost.:" + strconv.Itoa(port), http.StatusForbidden, "invalid_host"},
	}
	for _, tc := range cases {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/health", nil)
		req.Host = tc.host
		resp, body := doRequest(t, client, req)
		if resp.StatusCode != tc.want {
			t.Errorf("Host %q status = %d, want %d", tc.host, resp.StatusCode, tc.want)
			continue
		}
		if tc.code != "" {
			if code := parseErrorCode(t, body); code != tc.code {
				t.Errorf("Host %q code = %q, want %q", tc.host, code, tc.code)
			}
		}
	}
}

func TestOriginChecks(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)
	port := strconv.Itoa(srv.Port())

	allowed := []string{"http://127.0.0.1:" + port, "http://localhost:" + port}
	for _, origin := range allowed {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/health", nil)
		req.Header.Set("Origin", origin)
		resp, _ := doRequest(t, client, req)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("allowed Origin %q status = %d", origin, resp.StatusCode)
		}
	}

	bad := []string{
		"http://evil.example",
		"https://127.0.0.1:" + port,
		"http://127.0.0.1:1",
		"http://localhost:" + strconv.Itoa(srv.Port()+1),
		"null",
		"",
	}
	for _, origin := range bad {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/health", nil)
		req.Header.Set("Origin", origin)
		resp, body := doRequest(t, client, req)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("Origin %q status = %d, want 403", origin, resp.StatusCode)
			continue
		}
		if code := parseErrorCode(t, body); code != "invalid_origin" {
			t.Errorf("Origin %q code = %q, want invalid_origin", origin, code)
		}
	}

	// Origin is checked before auth.
	req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/v1/unknown", nil)
	req.Header.Set("Origin", "http://evil.example")
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("bad origin without auth status = %d, want 403", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "invalid_origin" {
		t.Errorf("code = %q", code)
	}

	// Allowed origin still needs auth, and no CORS headers are returned.
	req, _ = http.NewRequest(http.MethodPost, srv.URL()+"/v1/unknown", nil)
	req.Header.Set("Origin", "http://127.0.0.1:"+port)
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("allowed origin without auth status = %d, want 401", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "unauthorized" {
		t.Errorf("code = %q", code)
	}
	for key := range resp.Header {
		if strings.HasPrefix(strings.ToLower(key), "access-control-") {
			t.Errorf("unexpected CORS header %s", key)
		}
	}
}

func TestNoCORSHeadersOnPreflight(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)
	req, _ := http.NewRequest(http.MethodOptions, srv.URL()+"/v1/health", nil)
	req.Header.Set("Origin", "http://127.0.0.1:"+strconv.Itoa(srv.Port()))
	req.Header.Set("Access-Control-Request-Method", "GET")
	resp, _ := doRequest(t, client, req)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("preflight status = %d, want 405", resp.StatusCode)
	}
	if resp.Header.Get("Allow") != http.MethodGet {
		t.Errorf("Allow = %q", resp.Header.Get("Allow"))
	}
	for key := range resp.Header {
		if strings.HasPrefix(strings.ToLower(key), "access-control-") {
			t.Errorf("unexpected CORS header %s", key)
		}
	}
}

func TestEmbeddedWebAssetsAndRouting(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)

	cases := []struct {
		path string
		ct   string
		want []string
	}{
		{"/", "text/html", []string{`lang="fa"`, `dir="rtl"`, `id="session-list"`, `id="new-session"`, `id="message-input"`, `id="send-button"`, `id="cancel-button"`, `id="messages"`, `id="run-status"`, `src="/app.js"`, `href="/style.css"`}},
		{"/app.js", "text/javascript", []string{"/v1/sessions", "fetch(", "textContent", "session-list", "EventSource", "message.delta", "renderMarkdownInto", "createElement('bdi')", "bdi.dir", "approval.requested", "approval.resolved", "renderDiffInto", "approval_expired", "cancelRun", "allow-session", "approval-danger", "sessionForbidden", "session_scope_forbidden"}},
		{"/style.css", "text/css", []string{"grid-template-columns", "--accent", "system-ui"}},
		{"/favicon.ico", "image/x-icon", nil},
	}
	for _, tc := range cases {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+tc.path, nil)
		resp, body := doRequest(t, client, req)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s status = %d, want 200", tc.path, resp.StatusCode)
			continue
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, tc.ct) {
			t.Errorf("%s Content-Type = %q, want prefix %q", tc.path, ct, tc.ct)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s Cache-Control = %q, want no-store", tc.path, cc)
		}
		if xcto := resp.Header.Get("X-Content-Type-Options"); xcto != "nosniff" {
			t.Errorf("%s X-Content-Type-Options = %q", tc.path, xcto)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		if csp != contentSecurityPolicy {
			t.Errorf("%s CSP = %q, want %q", tc.path, csp, contentSecurityPolicy)
		}
		for _, want := range []string{"default-src 'self'", "script-src 'self'", "style-src 'self'", "connect-src 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s CSP missing %q", tc.path, want)
			}
		}
		if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
			t.Errorf("%s CSP allows unsafe sources: %q", tc.path, csp)
		}
		if len(body) == 0 {
			t.Errorf("%s body is empty", tc.path)
		}
		for _, want := range tc.want {
			if !strings.Contains(string(body), want) {
				t.Errorf("%s body missing %q", tc.path, want)
			}
		}
		if strings.Contains(string(body), "yarkar-placeholder") {
			t.Errorf("%s still contains placeholder text", tc.path)
		}
	}

	// The page and script use only same-origin assets: no external URLs, no
	// inline script blocks or inline event handlers.
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+path, nil)
		_, body := doRequest(t, client, req)
		text := string(body)
		for _, banned := range []string{"http://", "https://", "unsafe-inline", "innerHTML", "onclick=", "onload="} {
			if strings.Contains(text, banned) {
				t.Errorf("%s contains %q", path, banned)
			}
		}
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/", nil)
	_, body := doRequest(t, client, req)
	if strings.Contains(string(body), "<script>") || strings.Contains(string(body), "<style>") {
		t.Errorf("index.html contains inline script or style block")
	}

	// Wrong methods on known paths are 405.
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		req, _ := http.NewRequest(method, srv.URL()+"/", nil)
		resp, body := doRequest(t, client, req)
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s / status = %d, want 405", method, resp.StatusCode)
		}
		if resp.Header.Get("Allow") != http.MethodGet {
			t.Errorf("%s / Allow = %q", method, resp.Header.Get("Allow"))
		}
		if code := parseErrorCode(t, body); code != "method_not_allowed" {
			t.Errorf("%s / code = %q", method, code)
		}
		req, _ = http.NewRequest(method, srv.URL()+"/app.js", nil)
		resp, _ = doRequest(t, client, req)
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s /app.js status = %d, want 405", method, resp.StatusCode)
		}
	}

	// Unknown non-API path is 404 JSON without auth.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/nope", nil)
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /nope status = %d, want 404", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "not_found" {
		t.Errorf("code = %q", code)
	}

	// Unknown /v1 path needs auth first.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/nope", nil)
	resp, _ = doRequest(t, client, req)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /v1/nope without auth status = %d, want 401", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/nope", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /v1/nope with auth status = %d, want 404", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "not_found" {
		t.Errorf("code = %q", code)
	}
}

func TestCustomStaticFS(t *testing.T) {
	static := fstest.MapFS{
		"index.html":  &fstest.MapFile{Data: []byte("<html>custom-index</html>")},
		"app.js":      &fstest.MapFile{Data: []byte("console.log('app')")},
		"style.css":   &fstest.MapFile{Data: []byte("body{}")},
		"favicon.ico": &fstest.MapFile{Data: []byte{0x00, 0x01}},
	}
	srv := startServer(t, Options{Token: "tok", StaticFS: static})
	client := testClient(true)

	cases := []struct {
		path string
		ct   string
		body string
	}{
		{"/", "text/html", "custom-index"},
		{"/app.js", "text/javascript", "console.log"},
		{"/style.css", "text/css", "body{}"},
		{"/favicon.ico", "image/x-icon", ""},
	}
	for _, tc := range cases {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+tc.path, nil)
		resp, body := doRequest(t, client, req)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s status = %d, want 200", tc.path, resp.StatusCode)
			continue
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, tc.ct) {
			t.Errorf("%s Content-Type = %q, want prefix %q", tc.path, ct, tc.ct)
		}
		if tc.body != "" && !strings.Contains(string(body), tc.body) {
			t.Errorf("%s body = %q", tc.path, body)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); csp != contentSecurityPolicy {
			t.Errorf("%s CSP = %q, want %q", tc.path, csp, contentSecurityPolicy)
		}
	}
}

func TestShutdownAndClose(t *testing.T) {
	t.Run("shutdown", func(t *testing.T) {
		opts := baseOptions(t)
		opts.Token = "tok"
		srv, err := New(opts)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		done := make(chan error, 1)
		go func() { done <- srv.Serve() }()
		client := testClient(true)
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/health", nil)
		if resp, _ := doRequest(t, client, req); resp.StatusCode != http.StatusOK {
			t.Fatalf("health before shutdown = %d", resp.StatusCode)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve returned %v after Shutdown, want nil", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Serve did not return after Shutdown")
		}
		if _, err := client.Do(req); err == nil {
			t.Error("request succeeded after shutdown")
		}
	})

	t.Run("close", func(t *testing.T) {
		opts := baseOptions(t)
		opts.Token = "tok"
		srv, err := New(opts)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		done := make(chan error, 1)
		go func() { done <- srv.Serve() }()
		client := testClient(true)
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/health", nil)
		if resp, _ := doRequest(t, client, req); resp.StatusCode != http.StatusOK {
			t.Fatalf("health before close = %d", resp.StatusCode)
		}
		if err := srv.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve returned %v after Close, want nil", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Serve did not return after Close")
		}
	})
}

func TestServerContextCanceledOnShutdown(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	srv, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-srv.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("server context was not canceled by Shutdown")
	}
}
