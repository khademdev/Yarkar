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

func sseEvent(seq int64, eventType string, data string) session.Event {
	return session.Event{
		SchemaVersion: session.SchemaVersion,
		Seq:           seq,
		TS:            time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
		Type:          eventType,
		Data:          json.RawMessage(data),
	}
}

func TestProviderHistoryFromEvents(t *testing.T) {
	events := []session.Event{
		sseEvent(1, "user.message", `{"message_id":"msg_1","text":"سلام"}`),
		sseEvent(2, "run.started", `{"run_id":"run_1","assistant_message_id":"msg_a1"}`),
		sseEvent(3, "message.delta", `{"run_id":"run_1","message_id":"msg_a1","delta":"درود"}`),
		sseEvent(4, "message.completed", `{"run_id":"run_1","message_id":"msg_a1","finish_reason":"tool_calls"}`),
		sseEvent(5, "tool.call", `{"run_id":"run_1","call_id":"call_1","name":"read_file","arguments":{"path":"a.go"}}`),
		sseEvent(6, "tool.result", `{"run_id":"run_1","call_id":"call_1","name":"read_file","status":"ok","output":"package main"}`),
		sseEvent(7, "unknown.future.event", `{"whatever":true}`),
		sseEvent(8, "tool.result", `{"run_id":"run_1","call_id":"call_2","name":"edit_file","status":"denied","output":"permission denied"}`),
		sseEvent(9, "run.completed", `{"run_id":"run_1","finish_reason":"stop"}`),
	}
	got := providerHistory(events)
	if len(got) != 4 {
		t.Fatalf("history length = %d, want 4: %+v", len(got), got)
	}
	if got[0].Role != provider.RoleUser || got[0].Text != "سلام" {
		t.Errorf("history[0] = %+v", got[0])
	}
	if got[1].Role != provider.RoleAssistant || got[1].Text != "درود" || len(got[1].ToolCalls) != 1 {
		t.Fatalf("history[1] = %+v", got[1])
	}
	call := got[1].ToolCalls[0]
	if call.ID != "call_1" || call.Name != "read_file" || call.Arguments != `{"path":"a.go"}` {
		t.Errorf("tool call = %+v", call)
	}
	if got[2].Role != provider.RoleTool || got[2].ToolResult == nil ||
		got[2].ToolResult.CallID != "call_1" || got[2].ToolResult.Name != "read_file" ||
		got[2].ToolResult.Content != "package main" || got[2].ToolResult.IsError {
		t.Errorf("history[2] = %+v", got[2])
	}
	if got[3].Role != provider.RoleTool || got[3].ToolResult == nil ||
		got[3].ToolResult.CallID != "call_2" || !got[3].ToolResult.IsError || got[3].ToolResult.Content != "permission denied" {
		t.Errorf("history[3] = %+v", got[3])
	}
}

// waitForRunTerminal polls the replay stream until runID has a terminal event
// and returns that event type plus all event types seen in the replay.
func waitForRunTerminal(t *testing.T, srv *Server, sessionID, runID string) (string, []string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		stream := openSSE(t, srv.URL()+"/v1/sessions/"+sessionID+"/events?live=0", eventsHeader("tok"))
		var types []string
		terminal := ""
		for {
			f, ok := stream.nextFrameOrClosed(t)
			if !ok {
				break
			}
			types = append(types, f.event)
			if f.event == "run.completed" || f.event == "run.failed" || f.event == "run.cancelled" {
				env := parseEnvelope(t, f)
				var data struct {
					RunID string `json:"run_id"`
				}
				if json.Unmarshal(env.Data, &data) == nil && data.RunID == runID {
					terminal = f.event
				}
			}
		}
		if terminal != "" {
			return terminal, types
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s did not finish; events so far: %v", runID, types)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSecondRunReceivesTextHistory(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			{Type: provider.EventTextDelta, Text: "سلام"},
			{Type: provider.EventFinish, FinishReason: provider.FinishStop},
		}},
		provider.MockResponse{Events: []provider.Event{
			{Type: provider.EventTextDelta, Text: "خوبم"},
			{Type: provider.EventFinish, FinishReason: provider.FinishStop},
		}},
	)
	opts.Provider = mock
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	runID1, _ := startRun(t, client, srv, sess.ID, "پیام اول")
	if terminal, _ := waitForRunTerminal(t, srv, sess.ID, runID1); terminal != "run.completed" {
		t.Fatalf("first run terminal = %q, want run.completed", terminal)
	}
	runID2, _ := startRun(t, client, srv, sess.ID, "پیام دوم")
	if terminal, _ := waitForRunTerminal(t, srv, sess.ID, runID2); terminal != "run.completed" {
		t.Fatalf("second run terminal = %q, want run.completed", terminal)
	}

	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(reqs))
	}
	if len(reqs[0].Messages) != 1 || reqs[0].Messages[0].Text != "پیام اول" {
		t.Errorf("first request messages = %+v", reqs[0].Messages)
	}
	msgs := reqs[1].Messages
	if len(msgs) != 3 {
		t.Fatalf("second request messages = %d, want 3: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != provider.RoleUser || msgs[0].Text != "پیام اول" {
		t.Errorf("history[0] = %+v", msgs[0])
	}
	if msgs[1].Role != provider.RoleAssistant || msgs[1].Text != "سلام" {
		t.Errorf("history[1] = %+v", msgs[1])
	}
	if msgs[2].Role != provider.RoleUser || msgs[2].Text != "پیام دوم" {
		t.Errorf("history[2] = %+v, want only the new user message once", msgs[2])
	}
	// Total user messages in the second request: two, not three (no duplicate).
	userCount := 0
	for _, m := range msgs {
		if m.Role == provider.RoleUser {
			userCount++
		}
	}
	if userCount != 2 {
		t.Errorf("user message count = %d, want 2", userCount)
	}
}

func TestSecondRunAfterFailedRunHistory(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	// Auth errors are not retried, so the first run fails immediately.
	mock := provider.NewMock(
		provider.MockResponse{Err: &provider.APIError{Kind: provider.KindAuth, StatusCode: 401, Message: "bad key"}, ErrAt: 0},
		provider.MockResponse{Events: []provider.Event{
			{Type: provider.EventTextDelta, Text: "ok"},
			{Type: provider.EventFinish, FinishReason: provider.FinishStop},
		}},
	)
	opts.Provider = mock
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")

	runID1, _ := startRun(t, client, srv, sess.ID, "اول")
	if terminal, _ := waitForRunTerminal(t, srv, sess.ID, runID1); terminal != "run.failed" {
		t.Fatalf("first run terminal = %q, want run.failed", terminal)
	}
	runID2, _ := startRun(t, client, srv, sess.ID, "دوم")
	if terminal, _ := waitForRunTerminal(t, srv, sess.ID, runID2); terminal != "run.completed" {
		t.Fatalf("second run terminal = %q, want run.completed", terminal)
	}
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(reqs))
	}
	msgs := reqs[1].Messages
	if len(msgs) != 2 || msgs[0].Role != provider.RoleUser || msgs[0].Text != "اول" ||
		msgs[1].Role != provider.RoleUser || msgs[1].Text != "دوم" {
		t.Errorf("second request messages = %+v, want prior unanswered user + new user", msgs)
	}
}

func TestSecondRunReceivesToolHistory(t *testing.T) {
	f := newEditFixture(t, editToolCallResponse("Editing"), finalTextResponse("Done"), finalTextResponse("Again"))
	runID1, _ := startRun(t, f.client, f.srv, f.session, "فایل را ویرایش کن")

	requested := nextFrameMatching(t, f.stream, "approval.requested")
	var reqData struct {
		ApprovalID string `json:"approval_id"`
	}
	unmarshalEnvelopeData(t, requested, &reqData)
	resp, body := postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/approvals/"+reqData.ApprovalID, `{"decision":"allow"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approval status = %d, body = %s", resp.StatusCode, body)
	}
	waitForStreamTerminal(t, f.stream, runID1, "run.completed")

	runID2, _ := startRun(t, f.client, f.srv, f.session, "حالا چه شد؟")
	waitForStreamTerminal(t, f.stream, runID2, "run.completed")

	mock := f.opts.Provider.(*provider.Mock)
	reqs := mock.Requests()
	if len(reqs) != 3 {
		t.Fatalf("provider calls = %d, want 3", len(reqs))
	}
	msgs := reqs[2].Messages
	if len(msgs) != 5 {
		t.Fatalf("second run request messages = %d, want 5: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != provider.RoleUser || msgs[0].Text != "فایل را ویرایش کن" {
		t.Errorf("history[0] = %+v", msgs[0])
	}
	assistant := msgs[1]
	if assistant.Role != provider.RoleAssistant || assistant.Text != "Editing" || len(assistant.ToolCalls) != 1 {
		t.Fatalf("history[1] = %+v", assistant)
	}
	call := assistant.ToolCalls[0]
	var args map[string]string
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil ||
		call.ID != "call_1" || call.Name != "edit_file" ||
		args["path"] != "main.go" || args["old"] != "hello" || args["new"] != "hi" {
		t.Errorf("history tool call = %+v (args %s, err %v)", call, call.Arguments, err)
	}
	tool := msgs[2]
	if tool.Role != provider.RoleTool || tool.ToolResult == nil ||
		tool.ToolResult.CallID != "call_1" || tool.ToolResult.Name != "edit_file" ||
		tool.ToolResult.IsError || !strings.Contains(tool.ToolResult.Content, "edited main.go") {
		t.Errorf("history tool result = %+v", tool.ToolResult)
	}
	if msgs[3].Role != provider.RoleAssistant || msgs[3].Text != "Done" {
		t.Errorf("history[3] = %+v", msgs[3])
	}
	if msgs[4].Role != provider.RoleUser || msgs[4].Text != "حالا چه شد؟" {
		t.Errorf("history[4] = %+v", msgs[4])
	}
}

// waitForStreamTerminal reads live stream frames until runID's terminal event.
func waitForStreamTerminal(t *testing.T, stream *sseStream, runID, want string) {
	t.Helper()
	for {
		f := stream.nextEvent(t)
		if f.event != "run.completed" && f.event != "run.failed" && f.event != "run.cancelled" {
			continue
		}
		env := parseEnvelope(t, f)
		var data struct {
			RunID string `json:"run_id"`
		}
		if json.Unmarshal(env.Data, &data) != nil || data.RunID != runID {
			continue
		}
		if f.event != want {
			t.Fatalf("run terminal = %q, want %q", f.event, want)
		}
		return
	}
}
