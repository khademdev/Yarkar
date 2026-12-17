package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/session"
)

func titleTextResponse() provider.MockResponse {
	return provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventTextDelta, Text: "باشه"},
		{Type: provider.EventFinish, FinishReason: provider.FinishStop},
	}}
}

func titleTestServer(t *testing.T, responses int) *Server {
	t.Helper()
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	mocks := make([]provider.MockResponse, responses)
	for i := range mocks {
		mocks[i] = titleTextResponse()
	}
	opts.Provider = provider.NewMock(mocks...)
	return startServer(t, opts)
}

func getSessionTitle(t *testing.T, client *http.Client, srv *Server, id string) session.Session {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions/"+id, nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s status = %d, body = %s", id, resp.StatusCode, body)
	}
	var sess session.Session
	if err := json.Unmarshal(body, &sess); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	return sess
}

func listSessionTitles(t *testing.T, client *http.Client, srv *Server) map[string]string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions status = %d, body = %s", resp.StatusCode, body)
	}
	var data struct {
		Sessions []session.Session `json:"sessions"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	out := make(map[string]string, len(data.Sessions))
	for _, s := range data.Sessions {
		out[s.ID] = s.Title
	}
	return out
}

func TestFirstUserMessageSetsSessionTitle(t *testing.T) {
	srv := titleTestServer(t, 2)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	if sess.Title != session.DefaultTitle {
		t.Fatalf("initial title = %q, want %q", sess.Title, session.DefaultTitle)
	}

	runID, _ := startRun(t, client, srv, sess.ID, "  سلام\n  دنیا  ")
	if terminal, _ := waitForRunTerminal(t, srv, sess.ID, runID); terminal != "run.completed" {
		t.Fatalf("first run terminal = %q, want run.completed", terminal)
	}
	got := getSessionTitle(t, client, srv, sess.ID)
	if got.Title != "سلام دنیا" {
		t.Errorf("title after first message = %q, want %q", got.Title, "سلام دنیا")
	}
	if !got.UpdatedAt.After(sess.UpdatedAt) {
		t.Errorf("updated_at = %v, want after %v", got.UpdatedAt, sess.UpdatedAt)
	}
	if titles := listSessionTitles(t, client, srv); titles[sess.ID] != "سلام دنیا" {
		t.Errorf("list title = %q, want %q", titles[sess.ID], "سلام دنیا")
	}

	// Later messages must not change the title.
	runID, _ = startRun(t, client, srv, sess.ID, "پیام دوم")
	if terminal, _ := waitForRunTerminal(t, srv, sess.ID, runID); terminal != "run.completed" {
		t.Fatalf("second run terminal = %q, want run.completed", terminal)
	}
	if got := getSessionTitle(t, client, srv, sess.ID); got.Title != "سلام دنیا" {
		t.Errorf("title after second message = %q, want unchanged %q", got.Title, "سلام دنیا")
	}
}

func TestExplicitTitleIsNotOverridden(t *testing.T) {
	srv := titleTestServer(t, 1)
	client := testClient(true)
	sess := createSession(t, client, srv, `{"title":"عنوان دلخواه"}`)
	if sess.Title != "عنوان دلخواه" {
		t.Fatalf("initial title = %q", sess.Title)
	}

	runID, _ := startRun(t, client, srv, sess.ID, "سلام دنیا")
	if terminal, _ := waitForRunTerminal(t, srv, sess.ID, runID); terminal != "run.completed" {
		t.Fatalf("run terminal = %q, want run.completed", terminal)
	}
	if got := getSessionTitle(t, client, srv, sess.ID); got.Title != "عنوان دلخواه" {
		t.Errorf("explicit title = %q, want unchanged %q", got.Title, "عنوان دلخواه")
	}
	if titles := listSessionTitles(t, client, srv); titles[sess.ID] != "عنوان دلخواه" {
		t.Errorf("list title = %q, want %q", titles[sess.ID], "عنوان دلخواه")
	}
}

func TestRejectedMessageDoesNotSetTitle(t *testing.T) {
	srv := titleTestServer(t, 0)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	for _, text := range []string{"   ", "\n\t ", ""} {
		resp, body := postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages", `{"text":`+mustJSONString(text)+`}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST text %q status = %d, want 400 (body %s)", text, resp.StatusCode, body)
			continue
		}
		if code := parseErrorCode(t, body); code != "bad_request" {
			t.Errorf("POST text %q code = %q, want bad_request", text, code)
		}
	}
	if got := getSessionTitle(t, client, srv, sess.ID); got.Title != session.DefaultTitle {
		t.Errorf("title after rejected messages = %q, want %q", got.Title, session.DefaultTitle)
	}
}

func mustJSONString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}
