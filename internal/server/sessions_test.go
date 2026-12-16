package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/khademdev/yarkar/internal/session"
)

func createSession(t *testing.T, client *http.Client, srv *Server, body string) session.Session {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL()+"/v1/sessions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	req.Header.Set("Content-Type", "application/json")
	resp, respBody := doRequest(t, client, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create session status = %d, body = %s", resp.StatusCode, respBody)
	}
	var sess session.Session
	if err := json.Unmarshal(respBody, &sess); err != nil {
		t.Fatalf("decode session: %v (body %s)", err, respBody)
	}
	return sess
}

func TestSessionsListCreateGet(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)

	// Empty list is an empty array, not null.
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), `"sessions":[]`) {
		t.Errorf("empty list body = %s, want sessions:[]", body)
	}

	// Create with {} -> default title, absolute project root, null active run.
	first := createSession(t, client, srv, "{}")
	if !strings.HasPrefix(first.ID, "sess_") {
		t.Errorf("ID = %q", first.ID)
	}
	if first.Title != session.DefaultTitle {
		t.Errorf("Title = %q, want %q", first.Title, session.DefaultTitle)
	}
	if first.SchemaVersion != session.SchemaVersion {
		t.Errorf("SchemaVersion = %d", first.SchemaVersion)
	}
	if first.ActiveRunID != nil {
		t.Errorf("ActiveRunID = %v, want nil", *first.ActiveRunID)
	}
	if !strings.Contains(first.ProjectRoot, srv.projectRoot) && first.ProjectRoot != srv.projectRoot {
		t.Errorf("ProjectRoot = %q, want %q", first.ProjectRoot, srv.projectRoot)
	}

	// Create with explicit title.
	second := createSession(t, client, srv, `{"title":"Fix login"}`)
	if second.Title != "Fix login" {
		t.Errorf("Title = %q, want Fix login", second.Title)
	}
	if second.ID == first.ID {
		t.Error("two sessions share an ID")
	}
	// Unknown fields are ignored (forward compatibility).
	third := createSession(t, client, srv, `{"title":"Third","future_field":true}`)
	if third.Title != "Third" {
		t.Errorf("Title = %q", third.Title)
	}

	// GET one session.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions/"+second.ID, nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get status = %d", resp.StatusCode)
	}
	var got session.Session
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != second.ID || got.Title != "Fix login" {
		t.Errorf("got session %+v", got)
	}

	// List has all three.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", resp.StatusCode)
	}
	var list struct {
		Sessions []session.Session `json:"sessions"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode list: %v (%s)", err, body)
	}
	if len(list.Sessions) != 3 {
		t.Fatalf("list length = %d, want 3", len(list.Sessions))
	}
	seen := map[string]bool{}
	for _, s := range list.Sessions {
		seen[s.ID] = true
	}
	for _, id := range []string{first.ID, second.ID, third.ID} {
		if !seen[id] {
			t.Errorf("list is missing %s", id)
		}
	}

	// Missing and invalid IDs -> 404 not_found.
	for _, id := range []string{"sess_AAAAAAAAAAAAAAAAAAAAAAAAAA", "nope", "..%2F..%2Fsecret"} {
		req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions/"+id, nil)
		req.Header.Set("Authorization", "Bearer tok")
		resp, body = doRequest(t, client, req)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("get %q status = %d, want 404", id, resp.StatusCode)
			continue
		}
		if code := parseErrorCode(t, body); code != "not_found" {
			t.Errorf("get %q code = %q", id, code)
		}
	}

	// Unknown subpaths and wrong methods.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions/"+first.ID+"/nope", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown subpath status = %d, want 404", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "not_found" {
		t.Errorf("unknown subpath code = %q", code)
	}

	req, _ = http.NewRequest(http.MethodPut, srv.URL()+"/v1/sessions", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, _ = doRequest(t, client, req)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("PUT /v1/sessions status = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); allow != "GET, POST" {
		t.Errorf("Allow = %q, want GET, POST", allow)
	}

	req, _ = http.NewRequest(http.MethodDelete, srv.URL()+"/v1/sessions/"+first.ID, nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, _ = doRequest(t, client, req)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("DELETE session status = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); allow != http.MethodGet {
		t.Errorf("Allow = %q, want GET", allow)
	}

	req, _ = http.NewRequest(http.MethodPost, srv.URL()+"/v1/sessions/"+first.ID+"/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, _ = doRequest(t, client, req)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST events status = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); allow != http.MethodGet {
		t.Errorf("Allow = %q, want GET", allow)
	}

	// Sessions endpoints require auth.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions", nil)
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no auth list status = %d, want 401", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "unauthorized" {
		t.Errorf("code = %q", code)
	}
}

func TestCreateSessionJSONBodyRules(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)

	cases := []struct {
		name        string
		contentType string
		body        string
		want        int
		code        string
	}{
		{name: "missing content type", contentType: "", body: "{}", want: http.StatusUnsupportedMediaType, code: "unsupported_media_type"},
		{name: "wrong content type", contentType: "text/plain", body: "{}", want: http.StatusUnsupportedMediaType, code: "unsupported_media_type"},
		{name: "json with charset", contentType: "application/json; charset=utf-8", body: "{}", want: http.StatusCreated},
		{name: "empty body", contentType: "application/json", body: "", want: http.StatusCreated},
		{name: "invalid JSON", contentType: "application/json", body: "{", want: http.StatusBadRequest, code: "bad_request"},
		{name: "trailing JSON", contentType: "application/json", body: "{}{}", want: http.StatusBadRequest, code: "bad_request"},
		{name: "array body", contentType: "application/json", body: "[]", want: http.StatusBadRequest, code: "bad_request"},
		{name: "title wrong type", contentType: "application/json", body: `{"title":123}`, want: http.StatusBadRequest, code: "bad_request"},
		{name: "body too large", contentType: "application/json", body: `{"title":"` + strings.Repeat("a", maxBodyBytes) + `"}`, want: http.StatusRequestEntityTooLarge, code: "payload_too_large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/v1/sessions", bytes.NewReader([]byte(tc.body)))
			req.Header.Set("Authorization", "Bearer tok")
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			resp, body := doRequest(t, client, req)
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", resp.StatusCode, tc.want, body)
			}
			if tc.code != "" {
				if code := parseErrorCode(t, body); code != tc.code {
					t.Errorf("code = %q, want %q", code, tc.code)
				}
				return
			}
			var sess session.Session
			if err := json.Unmarshal(body, &sess); err != nil {
				t.Errorf("decode created session: %v (%s)", err, body)
			}
		})
	}
}

func TestCreateSessionExactlyOneMiB(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)

	// Body of exactly 1 MiB is accepted; one byte more is rejected.
	prefix := `{"title":"`
	suffix := `"}`
	fill := maxBodyBytes - len(prefix) - len(suffix)
	body := prefix + strings.Repeat("a", fill) + suffix
	if len(body) != maxBodyBytes {
		t.Fatalf("test body length = %d, want %d", len(body), maxBodyBytes)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/v1/sessions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, respBody := doRequest(t, client, req)
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("1 MiB body status = %d, want 201 (body %s)", resp.StatusCode, respBody)
	}

	body += " "
	req, _ = http.NewRequest(http.MethodPost, srv.URL()+"/v1/sessions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, respBody = doRequest(t, client, req)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("1 MiB + 1 body status = %d, want 413", resp.StatusCode)
	}
	if code := parseErrorCode(t, respBody); code != "payload_too_large" {
		t.Errorf("code = %q", code)
	}
}
