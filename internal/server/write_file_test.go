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
)

type writeFixture struct {
	opts    Options
	srv     *Server
	client  *http.Client
	session string
	stream  *sseStream
}

func newWriteFixture(t *testing.T, responses ...provider.MockResponse) *writeFixture {
	t.Helper()
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Model = "mock-model"
	opts.Provider = provider.NewMock(responses...)
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)
	return &writeFixture{opts: opts, srv: srv, client: client, session: sess.ID, stream: stream}
}

func writeToolCallResponse(path, content, text string) provider.MockResponse {
	args, _ := json.Marshal(map[string]string{"path": path, "content": content})
	return provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventTextDelta, Text: text},
		{Type: provider.EventToolCallDelta, ToolCall: provider.ToolCallDelta{
			Index: 0, ID: "call_1", Name: "write_file", Arguments: string(args),
		}},
		{Type: provider.EventFinish, FinishReason: provider.FinishToolCalls},
	}}
}

func TestWriteFileApprovalAllowAndDeny(t *testing.T) {
	t.Run("allow creates file with diff", func(t *testing.T) {
		f := newWriteFixture(t, writeToolCallResponse("notes/new.txt", "hello\nسلام\n", "Writing"), finalTextResponse("Done"))
		runID, _ := startRun(t, f.client, f.srv, f.session, "create notes/new.txt")

		requested := nextFrameMatching(t, f.stream, "approval.requested")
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
		if reqData.RunID != runID || reqData.Tool != "write_file" || reqData.PermissionClass != "write" || reqData.Summary == "" {
			t.Errorf("approval.requested data = %+v", reqData)
		}
		if reqData.Preview.Kind != "diff" || !strings.Contains(reqData.Preview.Text, "+hello") || !strings.Contains(reqData.Preview.Text, "+سلام") {
			t.Errorf("preview = %+v", reqData.Preview)
		}
		target := filepath.Join(f.opts.ProjectRoot, "notes", "new.txt")
		if _, err := os.Stat(target); err == nil {
			t.Fatal("file exists before approval")
		}

		resp, body := postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/approvals/"+reqData.ApprovalID, `{"decision":"allow"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("approval status = %d, body = %s", resp.StatusCode, body)
		}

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
			t.Fatalf("events after approval = %v, want %v", frameTypes(events), wantTypes)
		}
		for i, want := range wantTypes {
			if events[i].event != want {
				t.Errorf("event %d = %q, want %q", i, events[i].event, want)
			}
		}
		var toolResult struct {
			CallID string  `json:"call_id"`
			Name   string  `json:"name"`
			Status string  `json:"status"`
			Output string  `json:"output"`
			Diff   *string `json:"diff"`
		}
		unmarshalEnvelopeData(t, events[1], &toolResult)
		if toolResult.CallID != "call_1" || toolResult.Name != "write_file" || toolResult.Status != "ok" ||
			!strings.Contains(toolResult.Output, "wrote notes/new.txt") || toolResult.Diff == nil ||
			!strings.Contains(*toolResult.Diff, "+hello") || !strings.Contains(*toolResult.Diff, "+سلام") {
			t.Errorf("tool.result = %+v", toolResult)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read created file: %v", err)
		}
		if string(got) != "hello\nسلام\n" {
			t.Errorf("file content = %q", got)
		}
	})

	t.Run("deny leaves no file", func(t *testing.T) {
		f := newWriteFixture(t, writeToolCallResponse("denied.txt", "nope\n", "Writing"), finalTextResponse("Okay"))
		_, _ = startRun(t, f.client, f.srv, f.session, "create denied.txt")

		requested := nextFrameMatching(t, f.stream, "approval.requested")
		env := parseEnvelope(t, requested)
		var reqData struct {
			ApprovalID string `json:"approval_id"`
		}
		if err := json.Unmarshal(env.Data, &reqData); err != nil {
			t.Fatalf("approval.requested data: %v", err)
		}
		resp, body := postJSON(t, f.client, f.srv, "/v1/sessions/"+f.session+"/approvals/"+reqData.ApprovalID, `{"decision":"deny"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("approval status = %d, body = %s", resp.StatusCode, body)
		}

		var toolResultFrame sseFrame
		for {
			frame := f.stream.nextEvent(t)
			if frame.event == "tool.result" {
				toolResultFrame = frame
			}
			if frame.event == "run.completed" || frame.event == "run.failed" || frame.event == "run.cancelled" {
				break
			}
		}
		var toolResult struct {
			Status string `json:"status"`
			Output string `json:"output"`
		}
		unmarshalEnvelopeData(t, toolResultFrame, &toolResult)
		if toolResult.Status != "denied" || !strings.Contains(toolResult.Output, "permission denied") {
			t.Errorf("tool.result = %+v", toolResult)
		}
		if _, err := os.Stat(filepath.Join(f.opts.ProjectRoot, "denied.txt")); err == nil {
			t.Error("denied file was created")
		}
	})
}
