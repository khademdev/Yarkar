package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/khademdev/yarkar/internal/session"
)

type sseFrame struct {
	id      string
	event   string
	data    string
	comment string
	retry   string
}

type sseStream struct {
	resp   *http.Response
	cancel context.CancelFunc
	frames chan sseFrame
	done   chan error
}

func openSSE(t *testing.T, url string, header http.Header) *sseStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		cancel()
		t.Fatalf("NewRequest: %v", err)
	}
	for k, vals := range header {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	client := testClient(true)
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("open SSE %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		t.Fatalf("open SSE %s status = %d, body = %s", url, resp.StatusCode, body)
	}
	s := &sseStream{
		resp:   resp,
		cancel: cancel,
		frames: make(chan sseFrame, 128),
		done:   make(chan error, 1),
	}
	go func() {
		err := parseSSE(resp.Body, s.frames)
		close(s.frames)
		s.done <- err
	}()
	t.Cleanup(func() {
		cancel()
		resp.Body.Close()
	})
	return s
}

func parseSSE(body io.Reader, frames chan<- sseFrame) error {
	reader := bufio.NewReader(body)
	var cur sseFrame
	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			line = strings.TrimRight(line, "\r\n")
			switch {
			case line == "":
				if cur.id != "" || cur.event != "" || cur.data != "" || cur.retry != "" {
					frames <- cur
					cur = sseFrame{}
				}
			case strings.HasPrefix(line, ":"):
				frames <- sseFrame{comment: strings.TrimSpace(line[1:])}
			case strings.HasPrefix(line, "id:"):
				cur.id = strings.TrimSpace(line[len("id:"):])
			case strings.HasPrefix(line, "event:"):
				cur.event = strings.TrimSpace(line[len("event:"):])
			case strings.HasPrefix(line, "data:"):
				cur.data = strings.TrimSpace(line[len("data:"):])
			case strings.HasPrefix(line, "retry:"):
				cur.retry = strings.TrimSpace(line[len("retry:"):])
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func (s *sseStream) nextEvent(t *testing.T) sseFrame {
	t.Helper()
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				t.Fatal("SSE stream closed while waiting for an event")
			}
			if f.retry != "" && f.event == "" && f.data == "" {
				if f.retry != "2000" {
					t.Errorf("retry = %q, want 2000", f.retry)
				}
				continue
			}
			if f.comment != "" {
				continue
			}
			return f
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for SSE event")
			return sseFrame{}
		}
	}
}

func (s *sseStream) nextHeartbeat(t *testing.T) {
	t.Helper()
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				t.Fatal("SSE stream closed while waiting for a heartbeat")
			}
			if f.retry != "" && f.comment == "" {
				if f.retry != "2000" {
					t.Errorf("retry = %q, want 2000", f.retry)
				}
				continue
			}
			if f.comment != "ping" {
				t.Fatalf("frame = %+v, want heartbeat ping", f)
			}
			return
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for SSE heartbeat")
		}
	}
}

func (s *sseStream) expectClosed(t *testing.T) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE stream did not close")
	}
}

func parseEnvelope(t *testing.T, frame sseFrame) sseEnvelope {
	t.Helper()
	var env sseEnvelope
	if err := json.Unmarshal([]byte(frame.data), &env); err != nil {
		t.Fatalf("SSE data is not valid JSON: %q (%v)", frame.data, err)
	}
	return env
}

func eventsHeader(token string, extra ...string) http.Header {
	h := http.Header{}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(extra); i += 2 {
		h.Set(extra[i], extra[i+1])
	}
	return h
}

func TestSSEReplayAndHeaders(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)
	sess := createSession(t, client, srv, `{"title":"stream"}`)

	for i := 1; i <= 3; i++ {
		if _, err := srv.appendEvent(sess.ID, "user.message", map[string]any{
			"message_id": "msg_" + strconv.Itoa(i),
			"text":       "hello " + strconv.Itoa(i),
		}); err != nil {
			t.Fatalf("appendEvent %d: %v", i, err)
		}
	}

	url := srv.URL() + "/v1/sessions/" + sess.ID + "/events?live=0"
	stream := openSSE(t, url, eventsHeader("tok"))
	ct := stream.resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := stream.resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	if xab := stream.resp.Header.Get("X-Accel-Buffering"); xab != "no" {
		t.Errorf("X-Accel-Buffering = %q, want no", xab)
	}

	for i := 1; i <= 3; i++ {
		f := stream.nextEvent(t)
		if f.id != strconv.Itoa(i) {
			t.Errorf("id = %q, want %d", f.id, i)
		}
		if f.event != "user.message" {
			t.Errorf("event = %q", f.event)
		}
		env := parseEnvelope(t, f)
		if env.V != 1 || env.Seq != int64(i) || env.Type != "user.message" {
			t.Errorf("envelope = %+v", env)
		}
		if _, err := time.Parse(time.RFC3339Nano, env.TS); err != nil {
			t.Errorf("ts %q is not RFC3339: %v", env.TS, err)
		}
		if !strings.HasSuffix(env.TS, "Z") {
			t.Errorf("ts %q is not UTC", env.TS)
		}
		var data struct {
			MessageID string `json:"message_id"`
			Text      string `json:"text"`
		}
		if err := json.Unmarshal(env.Data, &data); err != nil {
			t.Fatalf("data: %v", err)
		}
		if data.MessageID != "msg_"+strconv.Itoa(i) || data.Text != "hello "+strconv.Itoa(i) {
			t.Errorf("data = %+v", data)
		}
	}
	// live=0 closes after replay.
	stream.expectClosed(t)

	// after=1 skips seq 1.
	stream = openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0&after=1", eventsHeader("tok"))
	f := stream.nextEvent(t)
	if f.id != "2" {
		t.Errorf("after=1 first id = %q, want 2", f.id)
	}
	if f = stream.nextEvent(t); f.id != "3" {
		t.Errorf("after=1 second id = %q, want 3", f.id)
	}
	stream.expectClosed(t)

	// Last-Event-ID wins over after.
	stream = openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0&after=0", eventsHeader("tok", "Last-Event-ID", "2"))
	f = stream.nextEvent(t)
	if f.id != "3" {
		t.Errorf("Last-Event-ID=2 first id = %q, want 3", f.id)
	}
	stream.expectClosed(t)

	// Last-Event-ID lower than after still wins: replays everything.
	stream = openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0&after=2", eventsHeader("tok", "Last-Event-ID", "0"))
	for _, want := range []string{"1", "2", "3"} {
		if f = stream.nextEvent(t); f.id != want {
			t.Errorf("Last-Event-ID=0 with after=2: id = %q, want %s", f.id, want)
		}
	}
	stream.expectClosed(t)

	// after=3 replays nothing and still sends the retry line then closes.
	stream = openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0&after=3", eventsHeader("tok"))
	stream.expectClosed(t)

	// Auth: cookie works for SSE too.
	stream = openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0", http.Header{"Cookie": []string{authCookieName + "=tok"}})
	if f = stream.nextEvent(t); f.id != "1" {
		t.Errorf("cookie SSE first id = %q", f.id)
	}
	stream.expectClosed(t)
}

func TestSSEErrors(t *testing.T) {
	srv := startServer(t, Options{Token: "tok"})
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	// Wrong method.
	req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/v1/sessions/"+sess.ID+"/events", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer tok")
	resp, body := doRequest(t, client, req)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST events status = %d, want 405", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "method_not_allowed" {
		t.Errorf("code = %q", code)
	}

	// Missing session.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions/sess_AAAAAAAAAAAAAAAAAAAAAAAAAA/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing session events status = %d, want 404", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "not_found" {
		t.Errorf("code = %q", code)
	}

	// Bad query parameters.
	cases := []string{
		"after=abc",
		"after=-1",
		"live=2",
		"live=",
		"after=1.5",
	}
	for _, q := range cases {
		req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions/"+sess.ID+"/events?"+q, nil)
		req.Header.Set("Authorization", "Bearer tok")
		resp, body = doRequest(t, client, req)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", q, resp.StatusCode)
			continue
		}
		if code := parseErrorCode(t, body); code != "bad_request" {
			t.Errorf("%s code = %q, want bad_request", q, code)
		}
	}

	// Bad Last-Event-ID.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions/"+sess.ID+"/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Last-Event-ID", "not-a-number")
	resp, body = doRequest(t, client, req)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad Last-Event-ID status = %d, want 400", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "bad_request" {
		t.Errorf("code = %q", code)
	}

	// No auth.
	req, _ = http.NewRequest(http.MethodGet, srv.URL()+"/v1/sessions/"+sess.ID+"/events", nil)
	resp, _ = doRequest(t, client, req)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no auth events status = %d, want 401", resp.StatusCode)
	}
}

func TestSSEHeartbeat(t *testing.T) {
	srv := startServer(t, Options{Token: "tok", Heartbeat: 25 * time.Millisecond})
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	stream.nextHeartbeat(t)
	stream.nextHeartbeat(t)

	// An event still arrives on the live stream after heartbeats.
	if _, err := srv.appendEvent(sess.ID, "run.started", map[string]any{"run_id": "run_1"}); err != nil {
		t.Fatalf("appendEvent: %v", err)
	}
	f := stream.nextEvent(t)
	if f.id != "1" || f.event != "run.started" {
		t.Errorf("frame = %+v", f)
	}
}

func TestSSELiveMultipleSubscribers(t *testing.T) {
	srv := startServer(t, Options{Token: "tok", Heartbeat: time.Hour})
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	if _, err := srv.appendEvent(sess.ID, "user.message", map[string]any{"message_id": "msg_1", "text": "hi"}); err != nil {
		t.Fatalf("appendEvent: %v", err)
	}

	url := srv.URL() + "/v1/sessions/" + sess.ID + "/events"
	streamA := openSSE(t, url, eventsHeader("tok"))
	streamB := openSSE(t, url, eventsHeader("tok"))

	// Both get the replay event.
	for i, s := range []*sseStream{streamA, streamB} {
		f := s.nextEvent(t)
		if f.id != "1" {
			t.Errorf("subscriber %d replay id = %q, want 1", i, f.id)
		}
	}
	waitForSubscribers(t, srv, sess.ID, 2)

	// Both get live events independently.
	for i := 2; i <= 4; i++ {
		if _, err := srv.appendEvent(sess.ID, "message.delta", map[string]any{
			"run_id": "run_1", "message_id": "msg_2", "delta": "part-" + strconv.Itoa(i),
		}); err != nil {
			t.Fatalf("appendEvent %d: %v", i, err)
		}
	}
	for _, s := range []*sseStream{streamA, streamB} {
		for i := 2; i <= 4; i++ {
			f := s.nextEvent(t)
			if f.id != strconv.Itoa(i) || f.event != "message.delta" {
				t.Errorf("live frame = %+v, want seq %d", f, i)
			}
			env := parseEnvelope(t, f)
			var data struct {
				Delta string `json:"delta"`
			}
			if err := json.Unmarshal(env.Data, &data); err != nil || data.Delta != "part-"+strconv.Itoa(i) {
				t.Errorf("delta = %+v, err=%v", data, err)
			}
		}
	}

	// Disconnecting one subscriber unsubscribes it without affecting the other.
	streamA.cancel()
	streamA.resp.Body.Close()
	waitForSubscribers(t, srv, sess.ID, 1)

	if _, err := srv.appendEvent(sess.ID, "run.completed", map[string]any{"run_id": "run_1", "finish_reason": "stop"}); err != nil {
		t.Fatalf("appendEvent run.completed: %v", err)
	}
	f := streamB.nextEvent(t)
	if f.id != "5" || f.event != "run.completed" {
		t.Errorf("remaining subscriber frame = %+v", f)
	}

	streamB.cancel()
	streamB.resp.Body.Close()
	waitForSubscribers(t, srv, sess.ID, 0)
}

func TestSSEResumeWithLastEventID(t *testing.T) {
	srv := startServer(t, Options{Token: "tok", Heartbeat: time.Hour})
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	url := srv.URL() + "/v1/sessions/" + sess.ID + "/events"

	if _, err := srv.appendEvent(sess.ID, "user.message", map[string]any{"message_id": "msg_1", "text": "a"}); err != nil {
		t.Fatalf("appendEvent: %v", err)
	}
	first := openSSE(t, url, eventsHeader("tok"))
	if f := first.nextEvent(t); f.id != "1" {
		t.Fatalf("first stream id = %q, want 1", f.id)
	}
	first.cancel()
	first.resp.Body.Close()
	waitForSubscribers(t, srv, sess.ID, 0)

	// Event arrives while disconnected.
	if _, err := srv.appendEvent(sess.ID, "run.started", map[string]any{"run_id": "run_1"}); err != nil {
		t.Fatalf("appendEvent: %v", err)
	}

	// Reconnect with Last-Event-ID: replay starts after 1, then live continues.
	resumed := openSSE(t, url, eventsHeader("tok", "Last-Event-ID", "1"))
	f := resumed.nextEvent(t)
	if f.id != "2" || f.event != "run.started" {
		t.Errorf("resumed replay frame = %+v, want seq 2", f)
	}

	if _, err := srv.appendEvent(sess.ID, "run.completed", map[string]any{"run_id": "run_1", "finish_reason": "stop"}); err != nil {
		t.Fatalf("appendEvent: %v", err)
	}
	f = resumed.nextEvent(t)
	if f.id != "3" || f.event != "run.completed" {
		t.Errorf("resumed live frame = %+v, want seq 3", f)
	}
	select {
	case extra := <-resumed.frames:
		if extra.event != "" {
			t.Errorf("duplicate frame after replay: %+v", extra)
		}
	case <-time.After(100 * time.Millisecond):
	}
}

func TestSSEStreamsEndOnShutdown(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	srv, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()

	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	stream.expectClosed(t)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after Shutdown")
	}
	waitForSubscribers(t, srv, sess.ID, 0)
}

func TestHubDropsSlowSubscriber(t *testing.T) {
	hub := newEventHub(20 * time.Millisecond)
	sub := hub.subscribe("sess_x")

	ev := session.Event{SchemaVersion: 1, Seq: 1, Type: "test", Data: json.RawMessage(`{}`)}
	for i := 0; i <= subscriberBuffer; i++ {
		hub.publish("sess_x", ev)
	}
	if n := hub.subscriberCount("sess_x"); n != 0 {
		t.Fatalf("subscriber count = %d, want 0 after slow-subscriber drop", n)
	}
	// The slow subscriber's channel is closed so its handler exits.
	for range sub.ch {
		// drain buffered events
	}
	if _, ok := <-sub.ch; ok {
		t.Error("subscriber channel is still open after drop")
	}
	// Publishing to a session with no subscribers does not block or panic.
	hub.publish("sess_x", ev)

	// A fast subscriber keeps receiving all events.
	fast := hub.subscribe("sess_y")
	for i := 0; i < 5; i++ {
		hub.publish("sess_y", ev)
	}
	for i := 0; i < 5; i++ {
		select {
		case _, ok := <-fast.ch:
			if !ok {
				t.Fatal("fast subscriber was closed")
			}
		default:
			t.Fatal("fast subscriber did not receive event")
		}
	}
	hub.unsubscribe("sess_y", fast)
	if n := hub.subscriberCount("sess_y"); n != 0 {
		t.Errorf("subscriber count = %d, want 0", n)
	}
	// Double unsubscribe is safe.
	hub.unsubscribe("sess_y", fast)
}

func waitForSubscribers(t *testing.T, srv *Server, sessionID string, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := srv.hub.subscriberCount(sessionID)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("subscriber count = %d, want %d", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
