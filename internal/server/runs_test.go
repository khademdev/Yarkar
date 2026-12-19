package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/session"
)

func bearerReq(t *testing.T, method, url, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func postJSON(t *testing.T, client *http.Client, srv *Server, path, body string) (*http.Response, []byte) {
	t.Helper()
	return doRequest(t, client, bearerReq(t, http.MethodPost, srv.URL()+path, body))
}

func getJSON(t *testing.T, client *http.Client, srv *Server, path string) (*http.Response, []byte) {
	t.Helper()
	return doRequest(t, client, bearerReq(t, http.MethodGet, srv.URL()+path, ""))
}

func startRun(t *testing.T, client *http.Client, srv *Server, sessionID, text string) (runID, messageID string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp, respBody := postJSON(t, client, srv, "/v1/sessions/"+sessionID+"/messages", string(body))
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("start run status = %d, body = %s", resp.StatusCode, respBody)
	}
	var out struct {
		RunID     string `json:"run_id"`
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		t.Fatalf("decode start response: %v (%s)", err, respBody)
	}
	if !strings.HasPrefix(out.RunID, "run_") {
		t.Errorf("run_id = %q", out.RunID)
	}
	if !strings.HasPrefix(out.MessageID, "msg_") {
		t.Errorf("message_id = %q", out.MessageID)
	}
	return out.RunID, out.MessageID
}

func nextFrameMatching(t *testing.T, stream *sseStream, eventType string) sseFrame {
	t.Helper()
	for {
		f := stream.nextEvent(t)
		if f.event == eventType {
			return f
		}
	}
}

func TestTextRunEventsLiveAndReplay(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Model = "mock-model"
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventTextDelta, Text: "سلام "},
		{Type: provider.EventTextDelta, Text: "دنیا"},
		{Type: provider.EventFinish, FinishReason: provider.FinishStop},
		{Type: provider.EventUsage, Usage: provider.Usage{InputTokens: 12, OutputTokens: 3}},
	}})
	opts.Provider = mock
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, `{"title":"chat"}`)

	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	// Arabic yeh + Persian digits are normalized before storing.
	runID, msgID := startRun(t, client, srv, sess.ID, "  سلام ي دنيا ۱۲  ")

	wantTypes := []string{"user.message", "run.started", "message.delta", "message.delta", "message.completed", "usage", "run.completed"}
	frames := make([]sseFrame, 0, len(wantTypes))
	for range wantTypes {
		frames = append(frames, stream.nextEvent(t))
	}
	var assistantID string
	for i, f := range frames {
		if f.id != strings.TrimSpace(string(rune('0'+i+1))) && f.id != itoaTest(i+1) {
			t.Errorf("frame %d id = %q, want %d", i, f.id, i+1)
		}
		if f.event != wantTypes[i] {
			t.Errorf("frame %d event = %q, want %q", i, f.event, wantTypes[i])
		}
		env := parseEnvelope(t, f)
		if env.V != 1 || env.Seq != int64(i+1) || env.Type != wantTypes[i] {
			t.Errorf("frame %d envelope = %+v", i, env)
		}
	}
	// No extra frames after the terminal event.
	select {
	case f := <-stream.frames:
		t.Errorf("unexpected extra frame after run.completed: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}

	// Check payloads.
	var data map[string]any
	unmarshalData := func(f sseFrame) map[string]any {
		env := parseEnvelope(t, f)
		var m map[string]any
		if err := json.Unmarshal(env.Data, &m); err != nil {
			t.Fatalf("event data: %v (%s)", err, env.Data)
		}
		return m
	}
	data = unmarshalData(frames[0])
	if data["message_id"] != msgID || data["text"] != "سلام ی دنیا 12" {
		t.Errorf("user.message data = %+v", data)
	}
	data = unmarshalData(frames[1])
	assistantID, _ = data["assistant_message_id"].(string)
	if data["run_id"] != runID || !strings.HasPrefix(assistantID, "msg_") {
		t.Errorf("run.started data = %+v", data)
	}
	data = unmarshalData(frames[2])
	if data["delta"] != "سلام " || data["message_id"] != assistantID || data["run_id"] != runID {
		t.Errorf("first delta data = %+v", data)
	}
	data = unmarshalData(frames[3])
	if data["delta"] != "دنیا" || data["message_id"] != assistantID {
		t.Errorf("second delta data = %+v", data)
	}
	data = unmarshalData(frames[4])
	if data["finish_reason"] != "stop" || data["message_id"] != assistantID {
		t.Errorf("message.completed data = %+v", data)
	}
	data = unmarshalData(frames[5])
	if data["input_tokens"] != float64(12) || data["output_tokens"] != float64(3) || data["estimated"] != false {
		t.Errorf("usage data = %+v", data)
	}
	if v, ok := data["cost_usd"]; !ok || v != nil {
		t.Errorf("usage cost_usd = %v (present=%v), want null", v, ok)
	}
	data = unmarshalData(frames[6])
	if data["run_id"] != runID || data["finish_reason"] != "stop" {
		t.Errorf("run.completed data = %+v", data)
	}

	// The mock provider received the normalized text.
	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(reqs))
	}
	if reqs[0].Model != "mock-model" {
		t.Errorf("model = %q", reqs[0].Model)
	}
	if len(reqs[0].Messages) != 1 || reqs[0].Messages[0].Text != "سلام ی دنیا 12" {
		t.Errorf("provider messages = %+v", reqs[0].Messages)
	}

	// Live subscriber still connected.
	if got := srv.hub.subscriberCount(sess.ID); got != 1 {
		t.Errorf("subscriber count = %d, want 1", got)
	}

	// Replay matches the live stream.
	replay := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0", eventsHeader("tok"))
	for i, want := range wantTypes {
		f := replay.nextEvent(t)
		if f.id != itoaTest(i+1) || f.event != want {
			t.Errorf("replay frame %d = %+v, want seq %d %s", i, f, i+1, want)
		}
	}
	replay.expectClosed(t)

	// Session reports no active run and GET messages has user + assistant.
	resp, body := getJSON(t, client, srv, "/v1/sessions/"+sess.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get session status = %d", resp.StatusCode)
	}
	var gotSess session.Session
	if err := json.Unmarshal(body, &gotSess); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if gotSess.ActiveRunID != nil {
		t.Errorf("active_run_id = %v, want nil", *gotSess.ActiveRunID)
	}

	var msgs struct {
		Messages []Message `json:"messages"`
	}
	_, body = getJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages")
	if err := json.Unmarshal(body, &msgs); err != nil {
		t.Fatalf("decode messages: %v (%s)", err, body)
	}
	if len(msgs.Messages) != 2 {
		t.Fatalf("message count = %d, want 2 (%s)", len(msgs.Messages), body)
	}
	user, assistant := msgs.Messages[0], msgs.Messages[1]
	if user.Role != "user" || user.ID != msgID || user.RunID != runID || user.SessionID != sess.ID {
		t.Errorf("user message = %+v", user)
	}
	if len(user.Content) != 1 || user.Content[0].Type != "text" || partText(user.Content[0]) != "سلام ی دنیا 12" {
		t.Errorf("user content = %+v", user.Content)
	}
	if assistant.Role != "assistant" || assistant.ID != assistantID || assistant.RunID != runID {
		t.Errorf("assistant message = %+v", assistant)
	}
	if len(assistant.Content) != 1 || assistant.Content[0].Type != "text" || partText(assistant.Content[0]) != "سلام دنیا" {
		t.Errorf("assistant content = %+v", assistant.Content)
	}
}

func TestStartRunValidation(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	// Missing session.
	resp, body := postJSON(t, client, srv, "/v1/sessions/sess_AAAAAAAAAAAAAAAAAAAAAAAAAA/messages", `{"text":"hi"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing session status = %d, want 404", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "not_found" {
		t.Errorf("code = %q", code)
	}

	// Empty / whitespace text.
	for _, reqBody := range []string{`{}`, `{"text":""}`, `{"text":"   \n\t "}`} {
		resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages", reqBody)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", reqBody, resp.StatusCode)
			continue
		}
		if code := parseErrorCode(t, body); code != "bad_request" {
			t.Errorf("%s code = %q", reqBody, code)
		}
	}
	// No events were stored for rejected requests.
	_, body = getJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages")
	if strings.TrimSpace(string(body)) != `{"messages":[]}` {
		t.Errorf("messages after rejected requests = %s, want empty list", body)
	}

	// Body rules apply.
	req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/v1/sessions/"+sess.ID+"/messages", strings.NewReader(`{"text":"hi"}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "text/plain")
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("wrong content type status = %d, want 415", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "unsupported_media_type" {
		t.Errorf("code = %q", code)
	}

	req = bearerReq(t, http.MethodPost, srv.URL()+"/v1/sessions/"+sess.ID+"/messages", "{")
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid JSON status = %d, want 400", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "bad_request" {
		t.Errorf("code = %q", code)
	}

	// Missing provider returns internal_error and stores nothing.
	resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages", `{"text":"hi"}`)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("no provider status = %d, want 500", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "internal_error" {
		t.Errorf("code = %q", code)
	}
	_, body = getJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages")
	if strings.TrimSpace(string(body)) != `{"messages":[]}` {
		t.Errorf("messages after no-provider request = %s, want empty list", body)
	}

	// Wrong method on messages/cancel/approvals.
	req = bearerReq(t, http.MethodPut, srv.URL()+"/v1/sessions/"+sess.ID+"/messages", `{}`)
	resp, _ = doRequest(t, client, req)
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, POST" {
		t.Errorf("PUT messages status=%d Allow=%q", resp.StatusCode, resp.Header.Get("Allow"))
	}
	req = bearerReq(t, http.MethodGet, srv.URL()+"/v1/sessions/"+sess.ID+"/cancel", "")
	resp, _ = doRequest(t, client, req)
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodPost {
		t.Errorf("GET cancel status=%d Allow=%q", resp.StatusCode, resp.Header.Get("Allow"))
	}
}

func TestRunBusyAndCancelEndpoint(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	gate := make(chan struct{})
	mock := provider.NewMock(
		provider.MockResponse{
			Gate:   gate,
			GateAt: 0,
			Events: []provider.Event{
				{Type: provider.EventTextDelta, Text: "blocked"},
				{Type: provider.EventFinish, FinishReason: provider.FinishStop},
			},
		},
		provider.MockResponse{Events: []provider.Event{
			{Type: provider.EventTextDelta, Text: "second"},
			{Type: provider.EventFinish, FinishReason: provider.FinishStop},
		}},
	)
	opts.Provider = mock
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	runID, _ := startRun(t, client, srv, sess.ID, "first")
	if f := stream.nextEvent(t); f.event != "user.message" {
		t.Fatalf("first frame = %+v, want user.message", f)
	}
	if f := stream.nextEvent(t); f.event != "run.started" {
		t.Fatalf("second frame = %+v, want run.started", f)
	}

	// A second run in the same session is rejected.
	resp, body := postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages", `{"text":"second"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("busy status = %d, want 409 (body %s)", resp.StatusCode, body)
	}
	if code := parseErrorCode(t, body); code != "session_busy" {
		t.Errorf("code = %q, want session_busy", code)
	}

	// Cancel with a mismatched run_id is rejected with details.
	resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/cancel", `{"run_id":"run_wrong"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("wrong run_id cancel status = %d, want 409", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "bad_request" {
		t.Errorf("code = %q, want bad_request", code)
	}
	var env struct {
		Error struct {
			Details map[string]string `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Error.Details["active_run_id"] != runID {
		t.Errorf("details = %+v (err %v), want active_run_id %s", env.Error.Details, err, runID)
	}

	// Cancel the active run.
	resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/cancel", `{"run_id":"`+runID+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel status = %d, body = %s", resp.StatusCode, body)
	}
	if strings.TrimSpace(string(body)) != `{"cancelled":true}` {
		t.Errorf("cancel body = %s", body)
	}
	f := stream.nextEvent(t)
	if f.event != "run.cancelled" {
		t.Errorf("next frame after cancel = %+v, want run.cancelled", f)
	}
	// No provider step happened after cancel.
	if len(mock.Requests()) != 1 {
		t.Errorf("provider calls = %d, want 1", len(mock.Requests()))
	}

	// Cancelling again with no active run is idempotent.
	resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/cancel", `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("idle cancel status = %d", resp.StatusCode)
	}
	if strings.TrimSpace(string(body)) != `{"cancelled":false}` {
		t.Errorf("idle cancel body = %s", body)
	}

	// The session can start a new run after cleanup.
	startRun(t, client, srv, sess.ID, "second")
	for {
		f := stream.nextEvent(t)
		if f.event == "user.message" || f.event == "run.started" {
			continue
		}
		if f.event == "run.completed" {
			break
		}
		if f.event == "run.cancelled" || f.event == "run.failed" {
			t.Fatalf("second run ended with %s", f.event)
		}
	}

	// Cancel on a missing session is 404.
	resp, _ = postJSON(t, client, srv, "/v1/sessions/sess_AAAAAAAAAAAAAAAAAAAAAAAAAA/cancel", `{}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("cancel missing session status = %d, want 404", resp.StatusCode)
	}
}

func TestCancelDuringStream(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	gate := make(chan struct{})
	defer close(gate)
	mock := provider.NewMock(provider.MockResponse{
		Gate:   gate,
		GateAt: 1,
		Events: []provider.Event{
			{Type: provider.EventTextDelta, Text: "partial"},
			{Type: provider.EventTextDelta, Text: "never-sent"},
			{Type: provider.EventFinish, FinishReason: provider.FinishStop},
		},
	})
	opts.Provider = mock
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)
	startRun(t, client, srv, sess.ID, "go")

	// Wait until the first delta has arrived; the stream is then paused at the gate.
	delta := nextFrameMatching(t, stream, "message.delta")
	env := parseEnvelope(t, delta)
	var d struct {
		Delta string `json:"delta"`
	}
	if err := json.Unmarshal(env.Data, &d); err != nil || d.Delta != "partial" {
		t.Fatalf("first delta = %+v (err %v)", d, err)
	}

	resp, body := postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/cancel", `{}`)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != `{"cancelled":true}` {
		t.Fatalf("cancel status=%d body=%s", resp.StatusCode, body)
	}

	// Exactly one terminal event, run.cancelled, and no "never-sent" delta.
	gotCancelled := false
	for i := 0; i < 2; i++ {
		f := stream.nextEvent(t)
		if f.event == "run.cancelled" {
			if gotCancelled {
				t.Fatal("duplicate run.cancelled")
			}
			gotCancelled = true
			break
		}
		if f.event == "message.delta" {
			t.Fatalf("unexpected delta after cancel: %+v", f)
		}
	}
	if !gotCancelled {
		t.Fatal("did not receive run.cancelled")
	}
	select {
	case f := <-stream.frames:
		t.Errorf("unexpected frame after run.cancelled: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}

	// Persisted events end with run.cancelled and contain no "never-sent" delta.
	replay := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0", eventsHeader("tok"))
	var last sseFrame
	for {
		f, ok := replay.nextFrameOrClosed(t)
		if !ok {
			break
		}
		last = f
	}
	if last.event != "run.cancelled" {
		t.Errorf("last persisted event = %q, want run.cancelled", last.event)
	}

	// Assistant message keeps the partial text.
	var msgs struct {
		Messages []Message `json:"messages"`
	}
	_, body = getJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages")
	if err := json.Unmarshal(body, &msgs); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(msgs.Messages) != 2 {
		t.Fatalf("message count = %d, want 2", len(msgs.Messages))
	}
	if got := partText(msgs.Messages[1].Content[0]); got != "partial" {
		t.Errorf("assistant text = %q, want partial", got)
	}

	// Run is no longer active.
	resp, body = getJSON(t, client, srv, "/v1/sessions/"+sess.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get session status = %d", resp.StatusCode)
	}
	var s session.Session
	if err := json.Unmarshal(body, &s); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if s.ActiveRunID != nil {
		t.Errorf("active_run_id = %v, want nil", *s.ActiveRunID)
	}
}

func TestProviderFailureEvent(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode string
	}{
		{
			name:     "rate limit",
			err:      &provider.APIError{Kind: provider.KindRateLimit, StatusCode: 429, Message: "too many requests"},
			wantCode: "provider_rate_limit",
		},
		{
			name:     "auth",
			err:      &provider.APIError{Kind: provider.KindAuth, StatusCode: 401, Message: "bad key"},
			wantCode: "provider_auth",
		},
		{
			name:     "other provider error",
			err:      &provider.APIError{Kind: provider.KindOther, StatusCode: 500, Message: "upstream broke"},
			wantCode: "provider_error",
		},
		{
			name:     "context overflow",
			err:      &provider.APIError{Kind: provider.KindOther, StatusCode: 400, Message: "maximum context length exceeded"},
			wantCode: "context_overflow",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := baseOptions(t)
			opts.Token = "tok"
			opts.Heartbeat = time.Hour
			// ErrAt 0 returns the error before any event. Transient errors are
			// retried (initial attempt + DefaultMaxRetries retries); one response
			// per attempt.
			responses := make([]provider.MockResponse, 4)
			for i := range responses {
				responses[i] = provider.MockResponse{Err: tc.err, ErrAt: 0}
			}
			opts.Provider = provider.NewMock(responses...)
			srv := startServer(t, opts)
			client := testClient(true)
			sess := createSession(t, client, srv, "{}")

			stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
			waitForSubscribers(t, srv, sess.ID, 1)
			startRun(t, client, srv, sess.ID, "hello")

			if f := stream.nextEvent(t); f.event != "user.message" {
				t.Fatalf("frame = %+v, want user.message", f)
			}
			if f := stream.nextEvent(t); f.event != "run.started" {
				t.Fatalf("frame = %+v, want run.started", f)
			}
			f := stream.nextEvent(t)
			if f.event != "run.failed" {
				t.Fatalf("frame = %+v, want run.failed", f)
			}
			env := parseEnvelope(t, f)
			if env.V != 1 || env.Type != "run.failed" {
				t.Errorf("envelope = %+v", env)
			}
			var data struct {
				RunID string `json:"run_id"`
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(env.Data, &data); err != nil {
				t.Fatalf("run.failed data: %v (%s)", err, env.Data)
			}
			if data.Error.Code != tc.wantCode {
				t.Errorf("error code = %q, want %q", data.Error.Code, tc.wantCode)
			}
			if data.Error.Message == "" {
				t.Error("run.failed message is empty")
			}
			select {
			case extra := <-stream.frames:
				t.Errorf("unexpected frame after run.failed: %+v", extra)
			case <-time.After(100 * time.Millisecond):
			}

			// No terminal event other than run.failed was persisted.
			replay := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0", eventsHeader("tok"))
			var events []string
			for {
				f, ok := replay.nextFrameOrClosed(t)
				if !ok {
					break
				}
				events = append(events, f.event)
			}
			want := []string{"user.message", "run.started", "run.failed"}
			if strings.Join(events, ",") != strings.Join(want, ",") {
				t.Errorf("persisted events = %v, want %v", events, want)
			}

			// Only the user message exists in the message list.
			_, body := getJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/messages")
			var msgs struct {
				Messages []Message `json:"messages"`
			}
			if err := json.Unmarshal(body, &msgs); err != nil {
				t.Fatalf("decode messages: %v", err)
			}
			if len(msgs.Messages) != 1 || msgs.Messages[0].Role != "user" {
				t.Errorf("messages = %+v, want only the user message", msgs.Messages)
			}
		})
	}
}
