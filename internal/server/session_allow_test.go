package server

import (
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

func editCallResponse(path, oldText, newText string) provider.MockResponse {
	args := `{"path":"` + path + `","old":"` + oldText + `","new":"` + newText + `"}`
	return provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventToolCallDelta, ToolCall: provider.ToolCallDelta{
			Index: 0, ID: "call_1", Name: "edit_file", Arguments: args,
		}},
		{Type: provider.EventFinish, FinishReason: provider.FinishToolCalls},
	}}
}

// readRunFrames reads a session stream until the given run has its terminal
// event and returns every frame read.
func readRunFrames(t *testing.T, stream *sseStream, runID string) []sseFrame {
	t.Helper()
	var frames []sseFrame
	for {
		f := stream.nextEvent(t)
		frames = append(frames, f)
		if f.event != "run.completed" && f.event != "run.failed" && f.event != "run.cancelled" {
			continue
		}
		env := parseEnvelope(t, f)
		var d struct {
			RunID string `json:"run_id"`
		}
		if err := json.Unmarshal(env.Data, &d); err != nil {
			t.Fatalf("decode %s: %v", f.event, err)
		}
		if d.RunID == runID {
			return frames
		}
	}
}

func frameEvents(frames []sseFrame) map[string]int {
	counts := make(map[string]int)
	for _, f := range frames {
		counts[f.event]++
	}
	return counts
}

func TestSessionScopedAllowSuppressesSecondApproval(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Model = "mock-model"
	opts.Provider = provider.NewMock(
		editCallResponse("main.go", "hello", "hi"), finalTextResponse("Done1"),
		editCallResponse("main.go", "hi", "hello"), finalTextResponse("Done2"),
		editCallResponse("other.go", "a", "b"), finalTextResponse("Done3"),
		editCallResponse("main.go", "hello", "hi"), finalTextResponse("Done4"),
	)
	mainFile := filepath.Join(opts.ProjectRoot, "main.go")
	otherFile := filepath.Join(opts.ProjectRoot, "other.go")
	if err := os.WriteFile(mainFile, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	if err := os.WriteFile(otherFile, []byte("a\n"), 0o644); err != nil {
		t.Fatalf("write other.go: %v", err)
	}
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	// Run 1: allow with scope session.
	runID1, _ := startRun(t, client, srv, sess.ID, "edit main.go")
	requested := nextFrameMatching(t, stream, "approval.requested")
	var reqData struct {
		ApprovalID      string `json:"approval_id"`
		PermissionClass string `json:"permission_class"`
	}
	unmarshalEnvelopeData(t, requested, &reqData)
	if reqData.PermissionClass != "write" {
		t.Fatalf("permission_class = %q, want write", reqData.PermissionClass)
	}
	resp, body := postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/approvals/"+reqData.ApprovalID,
		`{"decision":"allow","scope":"session"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session allow status = %d, body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"scope":"session"`) {
		t.Errorf("allow response = %s", body)
	}
	frames := readRunFrames(t, stream, runID1)
	var resolved struct {
		Scope string `json:"scope"`
		By    string `json:"by"`
	}
	for _, f := range frames {
		if f.event == "approval.resolved" {
			unmarshalEnvelopeData(t, f, &resolved)
		}
	}
	if resolved.Scope != "session" || resolved.By != "user" {
		t.Errorf("approval.resolved = %+v, want session by user", resolved)
	}
	if data, _ := os.ReadFile(mainFile); string(data) != "hi\n" {
		t.Fatalf("main.go after run 1 = %q", data)
	}

	// Run 2: same tool and target in the same session runs without a new
	// approval.requested event.
	runID2, _ := startRun(t, client, srv, sess.ID, "edit main.go again")
	frames = readRunFrames(t, stream, runID2)
	counts := frameEvents(frames)
	if counts["approval.requested"] != 0 {
		t.Errorf("run 2 requested approval %d times, want 0 (%v)", counts["approval.requested"], frameTypes(frames))
	}
	if counts["tool.result"] != 1 {
		t.Errorf("run 2 tool.result count = %d, want 1", counts["tool.result"])
	}
	for _, f := range frames {
		if f.event == "tool.result" {
			var tr struct {
				Status string `json:"status"`
			}
			unmarshalEnvelopeData(t, f, &tr)
			if tr.Status != "ok" {
				t.Errorf("run 2 tool.result status = %q, want ok", tr.Status)
			}
		}
	}
	if data, _ := os.ReadFile(mainFile); string(data) != "hello\n" {
		t.Errorf("main.go after run 2 = %q, want hello", data)
	}

	// Run 3: a different target in the same session asks again.
	runID3, _ := startRun(t, client, srv, sess.ID, "edit other.go")
	requested = nextFrameMatching(t, stream, "approval.requested")
	unmarshalEnvelopeData(t, requested, &reqData)
	resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/approvals/"+reqData.ApprovalID, `{"decision":"deny"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny status = %d, body = %s", resp.StatusCode, body)
	}
	readRunFrames(t, stream, runID3)
	if data, _ := os.ReadFile(otherFile); string(data) != "a\n" {
		t.Errorf("other.go changed after deny: %q", data)
	}

	// A new session does not inherit grants.
	sess2 := createSession(t, client, srv, "{}")
	stream2 := openSSE(t, srv.URL()+"/v1/sessions/"+sess2.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess2.ID, 1)
	runID4, _ := startRun(t, client, srv, sess2.ID, "edit main.go")
	requested = nextFrameMatching(t, stream2, "approval.requested")
	unmarshalEnvelopeData(t, requested, &reqData)
	resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess2.ID+"/approvals/"+reqData.ApprovalID, `{"decision":"deny"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny status = %d, body = %s", resp.StatusCode, body)
	}
	readRunFrames(t, stream2, runID4)
	if data, _ := os.ReadFile(mainFile); string(data) != "hello\n" {
		t.Errorf("main.go after new session deny = %q", data)
	}
}

func TestDangerousCallIsNeverSessionAllowed(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Model = "mock-model"
	opts.Registry = tools.NewRegistry(dangerousTool{})
	dangerCall := provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventToolCallDelta, ToolCall: provider.ToolCallDelta{
			Index: 0, ID: "call_d", Name: "danger", Arguments: `{}`,
		}},
		{Type: provider.EventFinish, FinishReason: provider.FinishToolCalls},
	}}
	opts.Provider = provider.NewMock(
		dangerCall, finalTextResponse("Done1"),
		dangerCall, finalTextResponse("Done2"),
	)
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	runID1, _ := startRun(t, client, srv, sess.ID, "run danger")
	requested := nextFrameMatching(t, stream, "approval.requested")
	var reqData struct {
		ApprovalID      string `json:"approval_id"`
		PermissionClass string `json:"permission_class"`
	}
	unmarshalEnvelopeData(t, requested, &reqData)
	if reqData.PermissionClass != "dangerous" {
		t.Fatalf("permission_class = %q, want dangerous", reqData.PermissionClass)
	}
	path := "/v1/sessions/" + sess.ID + "/approvals/" + reqData.ApprovalID
	resp, body := postJSON(t, client, srv, path, `{"decision":"allow","scope":"session"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("session scope status = %d, body = %s", resp.StatusCode, body)
	}
	if code := parseErrorCode(t, body); code != "session_scope_forbidden" {
		t.Errorf("code = %q, want session_scope_forbidden", code)
	}
	resp, body = postJSON(t, client, srv, path, `{"decision":"allow","scope":"once"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("allow once status = %d, body = %s", resp.StatusCode, body)
	}
	readRunFrames(t, stream, runID1)

	// The second dangerous call must ask for approval again.
	runID2, _ := startRun(t, client, srv, sess.ID, "run danger again")
	requested = nextFrameMatching(t, stream, "approval.requested")
	unmarshalEnvelopeData(t, requested, &reqData)
	resp, body = postJSON(t, client, srv, "/v1/sessions/"+sess.ID+"/approvals/"+reqData.ApprovalID, `{"decision":"deny"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny status = %d, body = %s", resp.StatusCode, body)
	}
	readRunFrames(t, stream, runID2)
}

func TestServerShutdownClearsSessionGrants(t *testing.T) {
	srv := startServer(t, baseOptions(t))
	if !srv.grants.Allow("sess_x", "edit_file", "main.go", "write") {
		t.Fatal("Allow failed")
	}
	if err := srv.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if srv.grants.Allowed("sess_x", "edit_file", "main.go") {
		t.Error("grants survived Shutdown")
	}
}
