package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/tools"
)

func runCommandCallResponse(command string) provider.MockResponse {
	args := `{"command":"` + command + `"}`
	return provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventToolCallDelta, ToolCall: provider.ToolCallDelta{
			Index: 0, ID: "call_1", Name: "run_command", Arguments: args,
		}},
		{Type: provider.EventFinish, FinishReason: provider.FinishToolCalls},
	}}
}

func TestRunCommandApprovalDenyAndAllow(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Model = "mock-model"
	opts.Provider = provider.NewMock(
		runCommandCallResponse("echo server-ok"), finalTextResponse("Done1"),
		runCommandCallResponse("echo server-ok"), finalTextResponse("Done2"),
	)
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	// Run 1: deny. The command must not run.
	runID1, _ := startRun(t, client, srv, sess.ID, "run echo")
	requested := nextFrameMatching(t, stream, "approval.requested")
	var reqData struct {
		ApprovalID      string `json:"approval_id"`
		PermissionClass string `json:"permission_class"`
		Summary         string `json:"summary"`
		Preview         struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"preview"`
	}
	unmarshalEnvelopeData(t, requested, &reqData)
	if reqData.PermissionClass != "execute" {
		t.Errorf("permission_class = %q, want execute", reqData.PermissionClass)
	}
	if reqData.Preview.Kind != "command" || reqData.Preview.Text != "echo server-ok" {
		t.Errorf("preview = %+v, want kind command with exact command", reqData.Preview)
	}
	if !strings.Contains(reqData.Summary, "echo server-ok") {
		t.Errorf("summary = %q, want the command", reqData.Summary)
	}
	resp, body := postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/approvals/"+reqData.ApprovalID, `{"decision":"deny"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny status = %d, body = %s", resp.StatusCode, body)
	}
	frames := readRunFrames(t, stream, runID1)
	for _, f := range frames {
		if f.event == "tool.result" {
			var tr struct {
				Status string `json:"status"`
			}
			unmarshalEnvelopeData(t, f, &tr)
			if tr.Status != "denied" {
				t.Errorf("denied run tool.result status = %q, want denied", tr.Status)
			}
		}
	}

	// Run 2: allow once. The command runs and its output is reported.
	runID2, _ := startRun(t, client, srv, sess.ID, "run echo again")
	requested = nextFrameMatching(t, stream, "approval.requested")
	unmarshalEnvelopeData(t, requested, &reqData)
	resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/approvals/"+reqData.ApprovalID, `{"decision":"allow"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("allow status = %d, body = %s", resp.StatusCode, body)
	}
	frames = readRunFrames(t, stream, runID2)
	sawResult := false
	for _, f := range frames {
		if f.event == "tool.result" {
			sawResult = true
			var tr struct {
				Status string `json:"status"`
				Output string `json:"output"`
			}
			unmarshalEnvelopeData(t, f, &tr)
			if tr.Status != "ok" || !strings.Contains(tr.Output, "server-ok") || !strings.Contains(tr.Output, "exit code 0") {
				t.Errorf("tool.result = %+v", tr)
			}
		}
	}
	if !sawResult {
		t.Error("no tool.result event after allow")
	}
}

func TestRunCommandDangerousApproval(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Model = "mock-model"
	opts.Registry = tools.NewDefaultRegistry()
	opts.Provider = provider.NewMock(
		runCommandCallResponse("rm -rf /"), finalTextResponse("Done"),
	)
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	runID, _ := startRun(t, client, srv, sess.ID, "run dangerous")
	requested := nextFrameMatching(t, stream, "approval.requested")
	var reqData struct {
		ApprovalID      string `json:"approval_id"`
		PermissionClass string `json:"permission_class"`
		Summary         string `json:"summary"`
		Preview         struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"preview"`
	}
	unmarshalEnvelopeData(t, requested, &reqData)
	if reqData.PermissionClass != "dangerous" {
		t.Errorf("permission_class = %q, want dangerous", reqData.PermissionClass)
	}
	if !strings.Contains(reqData.Summary, "recursive delete") {
		t.Errorf("summary = %q, want dangerous reason", reqData.Summary)
	}
	if reqData.Preview.Kind != "command" || reqData.Preview.Text != "rm -rf /" {
		t.Errorf("preview = %+v", reqData.Preview)
	}
	path := "/v1/sessions/" + sess.ID + "/approvals/" + reqData.ApprovalID
	resp, body := postJSON(t, client, srv, path, `{"decision":"allow","scope":"session"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("session scope status = %d, body = %s", resp.StatusCode, body)
	}
	if code := parseErrorCode(t, body); code != "session_scope_forbidden" {
		t.Errorf("code = %q, want session_scope_forbidden", code)
	}
	resp, body = postJSON(t, client, srv, path, `{"decision":"deny"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny status = %d, body = %s", resp.StatusCode, body)
	}
	frames := readRunFrames(t, stream, runID)
	for _, f := range frames {
		if f.event == "tool.result" {
			var tr struct {
				Status string `json:"status"`
			}
			unmarshalEnvelopeData(t, f, &tr)
			if tr.Status != "denied" {
				t.Errorf("tool.result status = %q, want denied", tr.Status)
			}
		}
	}
}
