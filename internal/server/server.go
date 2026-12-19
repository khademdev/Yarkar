// Package server implements the Yarkar local HTTP/SSE server described in
// docs/protocol.md. It listens on 127.0.0.1 only, generates a random auth token
// per run, and enforces Host and Origin checks on every request.
package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/khademdev/yarkar/internal/permission"
	"github.com/khademdev/yarkar/internal/prompt"
	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/session"
	"github.com/khademdev/yarkar/internal/tools"
	"github.com/khademdev/yarkar/web"
)

// DefaultVersion is reported by GET /v1/health when Options.Version is empty.
const DefaultVersion = "0.1.0"

// authCookieName is the HttpOnly cookie set by the browser token flow.
const authCookieName = "yarkar_auth"

// Options configures a Server. Zero values are usable: an ephemeral loopback
// port, a generated token, DefaultVersion, and the embedded web UI assets.
type Options struct {
	Version     string
	Token       string
	Port        int
	StaticFS    fs.FS
	Store       *session.Store
	ProjectRoot string
	Heartbeat   time.Duration
	SendTimeout time.Duration

	// Run dependencies. Provider is required to start runs; Model, Registry,
	// SystemPrompt, and MaxSteps have defaults.
	Provider     provider.Provider
	Model        string
	Registry     *tools.Registry
	SystemPrompt string
	MaxSteps     int
	// CommandTimeout bounds one run_command call. Zero uses the tool default.
	CommandTimeout time.Duration
	// ContextWindow is the model context window in tokens. Zero uses the
	// agent default.
	ContextWindow int
}

// Server is one running (or ready to run) Yarkar local server.
type Server struct {
	ln             net.Listener
	port           int
	token          string
	version        string
	staticFS       fs.FS
	store          *session.Store
	projectRoot    string
	heartbeat      time.Duration
	sendTimeout    time.Duration
	hub            *eventHub
	provider       provider.Provider
	model          string
	registry       *tools.Registry
	systemPrompt   string
	maxSteps       int
	commandTimeout time.Duration
	contextWindow  int
	runsMu         sync.Mutex
	runs           map[string]*activeRun
	runWG          sync.WaitGroup
	approvalsMu    sync.Mutex
	approvals      map[string]*pendingApproval
	grants         *permission.AllowStore
	httpSrv        *http.Server
	ctx            context.Context
	cancel         context.CancelFunc
}

// New binds a loopback listener and prepares the server. It never listens on
// any address other than 127.0.0.1.
func New(opts Options) (*Server, error) {
	if opts.Port < 0 || opts.Port > 65535 {
		return nil, fmt.Errorf("invalid port %d", opts.Port)
	}
	if opts.Store == nil {
		return nil, errors.New("session store is required")
	}
	projectRoot := opts.ProjectRoot
	if strings.TrimSpace(projectRoot) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("resolve project root: %w", err)
		}
		projectRoot = wd
	}
	heartbeat := opts.Heartbeat
	if heartbeat <= 0 {
		heartbeat = 15 * time.Second
	}
	sendTimeout := opts.SendTimeout
	if sendTimeout <= 0 {
		sendTimeout = 5 * time.Second
	}
	version := opts.Version
	if version == "" {
		version = DefaultVersion
	}
	token := opts.Token
	if token == "" {
		var err error
		token, err = generateToken()
		if err != nil {
			return nil, err
		}
	}
	staticFS := opts.StaticFS
	if staticFS == nil {
		staticFS = web.FS
	}

	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", opts.Port))
	if err != nil {
		return nil, fmt.Errorf("listen on loopback: %w", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("unexpected listener address type")
	}

	ctx, cancel := context.WithCancel(context.Background())
	registry := opts.Registry
	if registry == nil {
		registry = tools.NewDefaultRegistry()
	}
	systemPrompt := opts.SystemPrompt
	if systemPrompt == "" {
		systemPrompt = prompt.System()
	}
	s := &Server{
		ln:             ln,
		port:           tcpAddr.Port,
		token:          token,
		version:        version,
		staticFS:       staticFS,
		store:          opts.Store,
		projectRoot:    projectRoot,
		heartbeat:      heartbeat,
		sendTimeout:    sendTimeout,
		hub:            newEventHub(sendTimeout),
		provider:       opts.Provider,
		model:          opts.Model,
		registry:       registry,
		systemPrompt:   systemPrompt,
		maxSteps:       opts.MaxSteps,
		commandTimeout: opts.CommandTimeout,
		contextWindow:  opts.ContextWindow,
		runs:           make(map[string]*activeRun),
		approvals:      make(map[string]*pendingApproval),
		grants:         permission.NewAllowStore(),
		ctx:            ctx,
		cancel:         cancel,
	}
	s.httpSrv = &http.Server{
		Handler:           http.HandlerFunc(s.serveHTTP),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s, nil
}

// URL returns the base URL, for example http://127.0.0.1:43210.
func (s *Server) URL() string {
	return "http://127.0.0.1:" + strconv.Itoa(s.port)
}

// TokenURL returns the browser entry URL including the per-run token.
func (s *Server) TokenURL() string {
	return s.URL() + "/?token=" + s.token
}

// Port returns the bound TCP port.
func (s *Server) Port() int { return s.port }

// Token returns the per-run auth token.
func (s *Server) Token() string { return s.token }

// Handler returns the HTTP handler used by the server.
func (s *Server) Handler() http.Handler { return s.httpSrv.Handler }

// Serve blocks serving requests until Shutdown or Close. It returns nil after
// a clean shutdown.
func (s *Server) Serve() error {
	if err := s.httpSrv.Serve(s.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Shutdown stops accepting connections and waits for active handlers until ctx
// is done. It also cancels the server context so long-lived streams stop.
func (s *Server) Shutdown(ctx context.Context) error {
	s.cancel()
	s.grants.ClearAll()
	err := s.httpSrv.Shutdown(ctx)
	// Wait for active runs to store their terminal events, bounded by ctx.
	done := make(chan struct{})
	go func() {
		s.runWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		if err == nil {
			err = ctx.Err()
		}
	}
	return err
}

// Close stops the server immediately.
func (s *Server) Close() error {
	s.cancel()
	s.grants.ClearAll()
	return s.httpSrv.Close()
}

func generateToken() (string, error) {
	buf := make([]byte, 32) // 256-bit token
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate auth token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// serveHTTP applies the checks in protocol order: Host, Origin, then routing
// (with auth for /v1 except health).
func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !s.validHost(r.Host) {
		writeError(w, http.StatusForbidden, "invalid_host", "Host header is not allowed")
		return
	}
	if origins := r.Header.Values("Origin"); len(origins) > 0 {
		if len(origins) != 1 || !s.validOrigin(origins[0]) {
			writeError(w, http.StatusForbidden, "invalid_origin", "Origin header is not allowed")
			return
		}
	}

	path := r.URL.Path
	switch {
	case path == "/v1/health":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		writeJSON(w, http.StatusOK, healthResponse{Status: "ok", Version: s.version, Protocol: "v1"})
	case path == "/v1" || strings.HasPrefix(path, "/v1/"):
		if !s.authenticated(r) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		s.serveAPI(w, r)
	case path == "/":
		s.handleRoot(w, r)
	default:
		s.serveStatic(w, r)
	}
}

// serveAPI dispatches authenticated /v1 endpoints. Unknown paths return 404.
func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/v1")
	if path == "/sessions" {
		switch r.Method {
		case http.MethodGet:
			s.handleListSessions(w, r)
		case http.MethodPost:
			s.handleCreateSession(w, r)
		default:
			methodNotAllowed(w, "GET, POST")
		}
		return
	}
	rest, ok := strings.CutPrefix(path, "/sessions/")
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "endpoint not found")
		return
	}
	segments := strings.Split(rest, "/")
	id := segments[0]
	if id == "" {
		writeError(w, http.StatusNotFound, "not_found", "endpoint not found")
		return
	}
	switch {
	case len(segments) == 1:
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		s.handleGetSession(w, r, id)
	case len(segments) == 2 && segments[1] == "events":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		s.handleEvents(w, r, id)
	case len(segments) == 2 && segments[1] == "messages":
		switch r.Method {
		case http.MethodGet:
			s.handleGetMessages(w, r, id)
		case http.MethodPost:
			s.handleStartRun(w, r, id)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	case len(segments) == 2 && segments[1] == "cancel":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		s.handleCancel(w, r, id)
	case len(segments) == 3 && segments[1] == "approvals" && segments[2] != "":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		s.handleApproval(w, r, id, segments[2])
	default:
		writeError(w, http.StatusNotFound, "not_found", "endpoint not found")
	}
}
