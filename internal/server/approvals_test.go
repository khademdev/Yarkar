package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/tools"
)

// partText returns the text of a text content part (empty when unset).
func partText(p ContentPart) string {
	if p.Text == nil {
		return ""
	}
	return *p.Text
}

func partOutput(p ContentPart) string {
	if p.Output == nil {
		return ""
	}
	return *p.Output
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// nextFrameOrClosed returns the next non-retry frame; ok is false when the
// stream closed.
func (s *sseStream) nextFrameOrClosed(t *testing.T) (sseFrame, bool) {
	t.Helper()
	for {
		select {
		case f, open := <-s.frames:
			if !open {
				select {
				case <-s.done:
				case <-time.After(time.Second):
					t.Fatal("frames closed without done signal")
				}
				return sseFrame{}, false
			}
			if f.retry != "" && f.event == "" && f.comment == "" {
				continue
			}
			if f.comment != "" {
				continue
			}
			return f, true
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for SSE frame or close")
			return sseFrame{}, false
		}
	}
}

type editFixture struct {
	opts    Options
	srv     *Server
	client  *http.Client
	session string
	file    string
	stream  *sseStream
}

func newEditFixture(t *testing.T, responses ...provider.MockResponse) *editFixture {
	t.Helper()
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Model = "mock-model"
	opts.Provider = provider.NewMock(responses...)
	file := filepath.Join(opts.ProjectRoot, "main.go")
	if err := os.WriteFile(file, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write fixture file: %v", err)
	}
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)
	return &editFixture{opts: opts, srv: srv, client: client, session: sess.ID, file: file, stream: stream}
}

func editToolCallResponse(text string) provider.MockResponse {
	args := `{"path":"main.go","old":"hello","new":"hi"}`
	return provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventTextDelta, Text: text},
		{Type: provider.EventToolCallDelta, ToolCall: provider.ToolCallDelta{
			Index: 0, ID: "call_1", Name: "edit_file", Arguments: args,
		}},
		{Type: provider.EventFinish, FinishReason: provider.FinishToolCalls},
	}}
}

func finalTextResponse(text string) provider.MockResponse {
	return provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventTextDelta, Text: text},
		{Type: provider.EventFinish, FinishReason: provider.FinishStop},
		{Type: provider.EventUsage, Usage: provider.Usage{InputTokens: 20, OutputTokens: 4}},
	}}
}

func TestApprovalAllowToolRunAndMessages(t *testing.T) {
	f := newEditFixture(t, editToolCallResponse("Editing"), finalTextResponse("Done"))
	runID, _ := startRun(t, f.client, f.srv, f.session, "edit main.go")

	var requested sseFrame
	var approvalID string
	for {
		frame := f.stream.nextEvent(t)
		if frame.event == "run.started" {
			env := parseEnvelope(t, frame)
			var d struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal(env.Data, &d); err != nil || d.RunID != runID {
				t.Errorf("run.started data = %s", env.Data)
			}
			continue
		}
		if frame.event == "approval.requested" {
			requested = frame
			break
		}
		if frame.event == "tool.call" {
			env := parseEnvelope(t, frame)
			var d struct {
				CallID    string         `json:"call_id"`
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(env.Data, &d); err != nil {
				t.Fatalf("tool.call data: %v", err)
			}
			if d.CallID != "call_1" || d.Name != "edit_file" || d.Arguments["path"] != "main.go" {
				t.Errorf("tool.call data = %+v", d)
			}
		}
	}

	env := parseEnvelope(t, requested)
	var reqData struct {
		RunID           string `json:"run_id"`
		ApprovalID      string `json:"approval_id"`
		CallID          string `json:"call_id"`
		Tool            string `json:"tool"`
		PermissionClass string `json:"permission_class"`
		Summary         string `json:"summary"`
		Preview         struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"preview"`
	}
	if err := json.Unmarshal(env.Data, &reqData); err != nil {
		t.Fatalf("approval.requested data: %v", err)
	}
	approvalID = reqData.ApprovalID
	if reqData.RunID != runID || !strings.HasPrefix(approvalID, "apr_") || reqData.CallID != "call_1" ||
		reqData.Tool != "edit_file" || reqData.PermissionClass != "write" || reqData.Summary == "" {
		t.Errorf("approval.requested data = %+v", reqData)
	}
	if reqData.Preview.Kind != "diff" || !strings.Contains(reqData.Preview.Text, "-hello") || !strings.Contains(reqData.Preview.Text, "+hi") {
		t.Errorf("preview = %+v", reqData.Preview)
	}
	// File is untouched before the answer.
	if data, _ := os.ReadFile(f.file); string(data) != "hello\n" {
		t.Fatalf("file changed before approval: %q", data)
	}

	// Answer allow with default scope.
	resp, body := postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/approvals/"+approvalID, `{"decision":"allow"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approval status = %d, body = %s", resp.StatusCode, body)
	}
	var answer struct {
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
		Scope      string `json:"scope"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("decode approval response: %v (%s)", err, body)
	}
	if answer.ApprovalID != approvalID || answer.Decision != "allow" || answer.Scope != "once" {
		t.Errorf("approval response = %+v", answer)
	}

	// Remaining events, in order.
	var events []sseFrame
	for {
		frame := f.stream.nextEvent(t)
		events = append(events, frame)
		if frame.event == "run.completed" || frame.event == "run.failed" || frame.event == "run.cancelled" {
			break
		}
	}
	wantTypes := []string{"approval.resolved", "tool.result", "message.delta", "message.completed", "usage", "run.completed"}
	if len(events) != len(wantTypes) {
		t.Fatalf("events after approval = %d (%v), want %d", len(events), frameTypes(events), len(wantTypes))
	}
	for i, want := range wantTypes {
		if events[i].event != want {
			t.Errorf("event %d = %q, want %q", i, events[i].event, want)
		}
	}

	var resolved struct {
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
		Scope      string `json:"scope"`
		By         string `json:"by"`
	}
	unmarshalEnvelopeData(t, events[0], &resolved)
	if resolved.ApprovalID != approvalID || resolved.Decision != "allow" || resolved.Scope != "once" || resolved.By != "user" {
		t.Errorf("approval.resolved = %+v", resolved)
	}
	var toolResult struct {
		CallID    string  `json:"call_id"`
		Name      string  `json:"name"`
		Status    string  `json:"status"`
		Output    string  `json:"output"`
		Diff      *string `json:"diff"`
		Truncated bool    `json:"truncated"`
	}
	unmarshalEnvelopeData(t, events[1], &toolResult)
	if toolResult.CallID != "call_1" || toolResult.Status != "ok" || toolResult.Diff == nil || !strings.Contains(*toolResult.Diff, "+hi") {
		t.Errorf("tool.result = %+v", toolResult)
	}

	// File is changed now.
	if data, _ := os.ReadFile(f.file); string(data) != "hi\n" {
		t.Errorf("file after allow = %q, want hi\\n", data)
	}

	// The approval is expired for a second answer.
	resp, body = postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/approvals/"+approvalID, `{"decision":"deny"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("second answer status = %d, want 409", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "approval_expired" {
		t.Errorf("second answer code = %q, want approval_expired", code)
	}

	// Unknown approval id.
	resp, body = postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/approvals/apr_unknown", `{"decision":"allow"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown approval status = %d, want 404", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "approval_not_found" {
		t.Errorf("unknown approval code = %q, want approval_not_found", code)
	}

	// Message reconstruction: user, assistant(text + tool_call), tool, assistant(text).
	_, body = getJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/messages")
	var msgs struct {
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal(body, &msgs); err != nil {
		t.Fatalf("decode messages: %v (%s)", err, body)
	}
	if len(msgs.Messages) != 4 {
		t.Fatalf("message count = %d, want 4 (%s)", len(msgs.Messages), body)
	}
	user, a1, tool, a2 := msgs.Messages[0], msgs.Messages[1], msgs.Messages[2], msgs.Messages[3]
	if user.Role != "user" || a1.Role != "assistant" || tool.Role != "tool" || a2.Role != "assistant" {
		t.Errorf("roles = %s,%s,%s,%s", user.Role, a1.Role, tool.Role, a2.Role)
	}
	if a1.RunID != runID || tool.RunID != runID || a2.RunID != runID {
		t.Errorf("run ids = %q,%q,%q", a1.RunID, tool.RunID, a2.RunID)
	}
	if len(a1.Content) != 2 || a1.Content[0].Type != "text" || partText(a1.Content[0]) != "Editing" {
		t.Errorf("assistant1 content = %+v", a1.Content)
	}
	if a1.Content[1].Type != "tool_call" || a1.Content[1].CallID != "call_1" || a1.Content[1].Name != "edit_file" {
		t.Errorf("tool_call part = %+v", a1.Content[1])
	}
	var args map[string]string
	if err := json.Unmarshal(a1.Content[1].Arguments, &args); err != nil ||
		args["path"] != "main.go" || args["old"] != "hello" || args["new"] != "hi" {
		t.Errorf("tool_call arguments = %s (err %v)", a1.Content[1].Arguments, err)
	}
	if len(tool.Content) != 1 || tool.Content[0].Type != "tool_result" || tool.Content[0].CallID != "call_1" ||
		tool.Content[0].Name != "edit_file" || tool.Content[0].Status != "ok" || !strings.Contains(partOutput(tool.Content[0]), "edited main.go") {
		t.Errorf("tool content = %+v", tool.Content)
	}
	if len(a2.Content) != 1 || a2.Content[0].Type != "text" || partText(a2.Content[0]) != "Done" {
		t.Errorf("assistant2 content = %+v", a2.Content)
	}
	if a1.ID == a2.ID {
		t.Errorf("assistant messages share id %q", a1.ID)
	}

	// Provider got the tool result after approval on the second call.
	reqs := f.opts.Provider.(*provider.Mock).Requests()
	if len(reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(reqs))
	}
	last := reqs[1].Messages
	if len(last) == 0 {
		t.Fatal("second provider request has no messages")
	}
	toolMsg := last[len(last)-1]
	if toolMsg.Role != provider.RoleTool || toolMsg.ToolResult == nil || toolMsg.ToolResult.CallID != "call_1" || toolMsg.ToolResult.IsError {
		t.Errorf("provider tool message = %+v", toolMsg)
	}
}

func TestApprovalDenyLeavesFileUnchanged(t *testing.T) {
	f := newEditFixture(t, editToolCallResponse("Editing"), finalTextResponse("Okay"))
	startRun(t, f.client, f.srv, f.session, "edit main.go")

	requested := nextFrameMatching(t, f.stream, "approval.requested")
	var reqData struct {
		ApprovalID string `json:"approval_id"`
	}
	unmarshalEnvelopeData(t, requested, &reqData)

	// Omit scope (defaults to once) and deny.
	resp, body := postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/approvals/"+reqData.ApprovalID, `{"decision":"deny","scope":"once"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny status = %d, body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"decision":"deny"`) || !strings.Contains(string(body), `"scope":"once"`) {
		t.Errorf("deny response = %s", body)
	}

	resolved := nextFrameMatching(t, f.stream, "approval.resolved")
	var r struct {
		Decision string `json:"decision"`
		Scope    string `json:"scope"`
		By       string `json:"by"`
	}
	unmarshalEnvelopeData(t, resolved, &r)
	if r.Decision != "deny" || r.Scope != "once" || r.By != "user" {
		t.Errorf("approval.resolved = %+v", r)
	}

	result := nextFrameMatching(t, f.stream, "tool.result")
	var tr struct {
		Status string  `json:"status"`
		Output string  `json:"output"`
		Diff   *string `json:"diff"`
	}
	unmarshalEnvelopeData(t, result, &tr)
	if tr.Status != "denied" || !strings.Contains(tr.Output, "permission denied") || tr.Diff != nil {
		t.Errorf("tool.result = %+v", tr)
	}

	// The run continues with a final answer.
	nextFrameMatching(t, f.stream, "run.completed")

	if data, _ := os.ReadFile(f.file); string(data) != "hello\n" {
		t.Errorf("file after deny = %q, want unchanged", data)
	}

	_, body = getJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/messages")
	var msgs struct {
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal(body, &msgs); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(msgs.Messages) != 4 {
		t.Fatalf("message count = %d, want 4 (%s)", len(msgs.Messages), body)
	}
	toolMsg := msgs.Messages[2]
	if toolMsg.Role != "tool" || toolMsg.Content[0].Status != "denied" || toolMsg.Content[0].Type != "tool_result" {
		t.Errorf("tool message = %+v", toolMsg)
	}
}

func TestCancelDuringApproval(t *testing.T) {
	f := newEditFixture(t, editToolCallResponse("Editing"))
	runID, _ := startRun(t, f.client, f.srv, f.session, "edit main.go")

	requested := nextFrameMatching(t, f.stream, "approval.requested")
	var reqData struct {
		ApprovalID string `json:"approval_id"`
	}
	unmarshalEnvelopeData(t, requested, &reqData)

	resp, body := postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/cancel", `{}`)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != `{"cancelled":true}` {
		t.Fatalf("cancel status=%d body=%s", resp.StatusCode, body)
	}

	resolved := f.stream.nextEvent(t)
	if resolved.event != "approval.resolved" {
		t.Fatalf("first frame after cancel = %q, want approval.resolved", resolved.event)
	}
	var r struct {
		RunID      string `json:"run_id"`
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
		Scope      string `json:"scope"`
		By         string `json:"by"`
	}
	unmarshalEnvelopeData(t, resolved, &r)
	if r.ApprovalID != reqData.ApprovalID || r.Decision != "deny" || r.Scope != "once" || r.By != "system" || r.RunID != runID {
		t.Errorf("approval.resolved = %+v", r)
	}
	result := f.stream.nextEvent(t)
	if result.event != "tool.result" {
		t.Fatalf("second frame after cancel = %q, want tool.result", result.event)
	}
	var tr struct {
		Status string `json:"status"`
	}
	unmarshalEnvelopeData(t, result, &tr)
	if tr.Status != "denied" {
		t.Errorf("tool.result status = %q, want denied", tr.Status)
	}
	cancelled := f.stream.nextEvent(t)
	if cancelled.event != "run.cancelled" {
		t.Fatalf("third frame after cancel = %q, want run.cancelled", cancelled.event)
	}
	select {
	case extra := <-f.stream.frames:
		t.Errorf("unexpected frame after run.cancelled: %+v", extra)
	case <-time.After(100 * time.Millisecond):
	}

	// File untouched; the old approval can no longer be answered.
	if data, _ := os.ReadFile(f.file); string(data) != "hello\n" {
		t.Errorf("file changed after cancel: %q", data)
	}
	resp, body = postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/approvals/"+reqData.ApprovalID, `{"decision":"allow"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("answer after cancel status = %d, want 409", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "approval_expired" {
		t.Errorf("code = %q, want approval_expired", code)
	}

	// The run slot is free.
	_, body = getJSON(t, f.client, f.srv, "/v1/sessions/"+f.session)
	var s struct {
		ActiveRunID *string `json:"active_run_id"`
	}
	if err := json.Unmarshal(body, &s); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if s.ActiveRunID != nil {
		t.Errorf("active_run_id = %v, want nil", *s.ActiveRunID)
	}
}

type dangerousTool struct{}

func (dangerousTool) Name() string        { return "danger" }
func (dangerousTool) Description() string { return "test dangerous tool" }
func (dangerousTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (dangerousTool) Permission() tools.PermissionClass { return tools.PermDangerous }
func (dangerousTool) Execute(_ context.Context, _ json.RawMessage, _ tools.ToolEnv) (tools.Result, error) {
	return tools.Result{Output: "ran"}, nil
}

func TestApprovalValidationAndDangerousScope(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Registry = tools.NewRegistry(tools.NewEditFile(), dangerousTool{})
	opts.Provider = provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			{Type: provider.EventToolCallDelta, ToolCall: provider.ToolCallDelta{
				Index: 0, ID: "call_d", Name: "danger", Arguments: `{}`,
			}},
			{Type: provider.EventFinish, FinishReason: provider.FinishToolCalls},
		}},
		finalTextResponse("done"),
	)
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	startRun(t, client, srv, sess.ID, "run danger")
	requested := nextFrameMatching(t, stream, "approval.requested")
	var reqData struct {
		ApprovalID      string `json:"approval_id"`
		PermissionClass string `json:"permission_class"`
		Tool            string `json:"tool"`
	}
	unmarshalEnvelopeData(t, requested, &reqData)
	if reqData.Tool != "danger" || reqData.PermissionClass != "dangerous" {
		t.Fatalf("approval.requested = %+v", reqData)
	}
	path := "/v1/sessions/" + sess.ID + "/approvals/" + reqData.ApprovalID

	// Invalid decision and scope.
	for _, body := range []string{`{"decision":"maybe"}`, `{}`, `{"decision":"allow","scope":"forever"}`} {
		resp, respBody := postJSON(t, client, srv, path, body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", body, resp.StatusCode)
			continue
		}
		if code := parseErrorCode(t, respBody); code != "bad_request" {
			t.Errorf("%s code = %q", body, code)
		}
	}

	// Session scope is forbidden for dangerous tools and does not resolve the approval.
	resp, body := postJSON(t, client, srv, path, `{"decision":"allow","scope":"session"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("session scope status = %d, want 400", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "session_scope_forbidden" {
		t.Errorf("code = %q, want session_scope_forbidden", code)
	}

	// Wrong session id for a valid approval id is not found.
	resp, body = postJSON(t, client, srv, "/v1/sessions/sess_AAAAAAAAAAAAAAAAAAAAAAAAAA/approvals/"+reqData.ApprovalID, `{"decision":"allow"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("wrong session status = %d, want 404", resp.StatusCode)
	}
	if code := parseErrorCode(t, body); code != "not_found" {
		t.Errorf("code = %q, want not_found", code)
	}

	// The approval is still pending: allow once succeeds.
	resp, body = postJSON(t, client, srv, path, `{"decision":"allow","scope":"once"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("allow once status = %d, body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"decision":"allow"`) {
		t.Errorf("allow response = %s", body)
	}

	// Tool ran and the run finished.
	final := nextFrameMatching(t, stream, "run.completed")
	env := parseEnvelope(t, final)
	if env.Type != "run.completed" {
		t.Errorf("final envelope = %+v", env)
	}
	// Tool result was ok.
	var toolStatus string
	replay := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events?live=0", eventsHeader("tok"))
	for {
		frame, ok := replay.nextFrameOrClosed(t)
		if !ok {
			break
		}
		if frame.event == "tool.result" {
			var tr struct {
				Status string `json:"status"`
			}
			unmarshalEnvelopeData(t, frame, &tr)
			toolStatus = tr.Status
		}
	}
	if toolStatus != "ok" {
		t.Errorf("tool.result status = %q, want ok", toolStatus)
	}
}

func unmarshalEnvelopeData(t *testing.T, frame sseFrame, dst any) {
	t.Helper()
	env := parseEnvelope(t, frame)
	if err := json.Unmarshal(env.Data, dst); err != nil {
		t.Fatalf("decode %s data: %v (%s)", frame.event, err, env.Data)
	}
}

func frameTypes(frames []sseFrame) []string {
	out := make([]string, len(frames))
	for i, f := range frames {
		out[i] = f.event
	}
	return out
}
