package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/tools"
)

func writeFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func textEvent(s string) provider.Event {
	return provider.Event{Type: provider.EventTextDelta, Text: s}
}

func toolCallEvent(index int, id, name, args string) provider.Event {
	return provider.Event{
		Type:     provider.EventToolCallDelta,
		ToolCall: provider.ToolCallDelta{Index: index, ID: id, Name: name, Arguments: args},
	}
}

func finishEvent(reason string) provider.Event {
	return provider.Event{Type: provider.EventFinish, FinishReason: reason}
}

func usageEvent(in, out int) provider.Event {
	return provider.Event{Type: provider.EventUsage, Usage: provider.Usage{InputTokens: in, OutputTokens: out}}
}

func TestRunTextOnly(t *testing.T) {
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		textEvent("سلام "),
		textEvent("دنیا"),
		finishEvent(provider.FinishStop),
		usageEvent(12, 5),
	}})
	root := t.TempDir()
	var deltas []string
	var completed string
	var completedFinish string
	var usage provider.Usage
	var usageEstimated bool
	a := &Agent{
		Provider:     mock,
		Model:        "test-model",
		Registry:     tools.NewDefaultRegistry(),
		ProjectRoot:  root,
		SystemPrompt: "system prompt",
		Callbacks: Callbacks{
			OnTextDelta:        func(d string) { deltas = append(deltas, d) },
			OnMessageCompleted: func(text, finish string) { completed, completedFinish = text, finish },
			OnUsage:            func(u provider.Usage, est bool) { usage, usageEstimated = u, est },
		},
	}

	res, err := a.Run(context.Background(), "سلام")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalText != "سلام دنیا" {
		t.Errorf("FinalText = %q", res.FinalText)
	}
	if res.FinishReason != provider.FinishStop {
		t.Errorf("FinishReason = %q", res.FinishReason)
	}
	if strings.Join(deltas, "") != "سلام دنیا" {
		t.Errorf("deltas = %q", deltas)
	}
	if completed != "سلام دنیا" || completedFinish != provider.FinishStop {
		t.Errorf("completed = %q, %q", completed, completedFinish)
	}
	if usage.InputTokens != 12 || usage.OutputTokens != 5 || usageEstimated {
		t.Errorf("usage = %+v estimated=%v", usage, usageEstimated)
	}
	if len(res.Messages) != 2 || res.Messages[0].Role != provider.RoleUser || res.Messages[1].Role != provider.RoleAssistant {
		t.Fatalf("Messages = %+v", res.Messages)
	}
	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(reqs))
	}
	if reqs[0].Model != "test-model" || reqs[0].System != "system prompt" {
		t.Errorf("request = %+v", reqs[0])
	}
	if len(reqs[0].Tools) != 5 {
		t.Errorf("tool schemas = %d, want 5", len(reqs[0].Tools))
	}
	for _, ts := range reqs[0].Tools {
		if ts.Name == "" || ts.Description == "" || len(ts.Parameters) == 0 {
			t.Errorf("incomplete tool schema: %+v", ts)
		}
	}
}

func TestRunToolCallLoop(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", "hello world\n")
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			textEvent("می200cخوانم."),
			toolCallEvent(0, "call_1", "read_file", `{"path":"a.txt"}`),
			finishEvent(provider.FinishToolCalls),
			usageEvent(20, 8),
		}},
		provider.MockResponse{Events: []provider.Event{
			textEvent("خواندم."),
			finishEvent(provider.FinishStop),
			usageEvent(40, 4),
		}},
	)
	var toolCalls []string
	var results []ToolResultEvent
	var approvals int
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Callbacks: Callbacks{
			OnToolCall:          func(c provider.ToolCall) { toolCalls = append(toolCalls, c.ID+":"+c.Name) },
			OnToolResult:        func(r ToolResultEvent) { results = append(results, r) },
			OnApprovalRequested: func(ApprovalRequest) { approvals++ },
		},
	}

	res, err := a.Run(context.Background(), "a.txt را بخوان")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalText != "خواندم." {
		t.Errorf("FinalText = %q", res.FinalText)
	}
	if approvals != 0 {
		t.Errorf("read tool asked for approval %d times, want 0", approvals)
	}
	if len(toolCalls) != 1 || toolCalls[0] != "call_1:read_file" {
		t.Errorf("toolCalls = %v", toolCalls)
	}
	if len(results) != 1 || results[0].Status != ToolStatusOK || !strings.Contains(results[0].Output, "hello world") {
		t.Errorf("results = %+v", results)
	}

	// user, assistant(tool call), tool result, assistant(final)
	if len(res.Messages) != 4 {
		t.Fatalf("messages = %d, want 4: %+v", len(res.Messages), res.Messages)
	}
	if res.Messages[1].Role != provider.RoleAssistant || len(res.Messages[1].ToolCalls) != 1 {
		t.Errorf("assistant tool call message = %+v", res.Messages[1])
	}
	if res.Messages[2].Role != provider.RoleTool || res.Messages[2].ToolResult == nil ||
		res.Messages[2].ToolResult.CallID != "call_1" || res.Messages[2].ToolResult.IsError {
		t.Errorf("tool message = %+v", res.Messages[2])
	}
	if !strings.Contains(res.Messages[2].ToolResult.Content, "hello world") {
		t.Errorf("tool message content = %q", res.Messages[2].ToolResult.Content)
	}
	if res.Messages[3].Role != provider.RoleAssistant || res.Messages[3].Text != "خواندم." {
		t.Errorf("final message = %+v", res.Messages[3])
	}
	if res.Usage.InputTokens != 60 || res.Usage.OutputTokens != 12 || res.EstimatedUsage {
		t.Errorf("usage = %+v estimated=%v", res.Usage, res.EstimatedUsage)
	}

	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(reqs))
	}
	if len(reqs[1].Messages) != 3 {
		t.Errorf("second request has %d messages, want 3", len(reqs[1].Messages))
	}
	if reqs[1].Messages[2].Role != provider.RoleTool {
		t.Errorf("second request tool message missing: %+v", reqs[1].Messages)
	}
}

func TestRunEditFileApprovalAllow(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, root, "main.go", "package main\n\nfunc main() { println(\"hi\") }\n")
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			toolCallEvent(0, "call_1", "edit_file", `{"path":"main.go","old":"println(\"hi\")","new":"println(\"hello\")"}`),
			finishEvent(provider.FinishToolCalls),
		}},
		provider.MockResponse{Events: []provider.Event{
			textEvent("انجام شد."),
			finishEvent(provider.FinishStop),
		}},
	)
	var approvalReq ApprovalRequest
	var resolvedAllow bool
	resolvedCount := 0
	var result ToolResultEvent
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Approve: func(ctx context.Context, req ApprovalRequest) (bool, error) {
			approvalReq = req
			return true, nil
		},
		Callbacks: Callbacks{
			OnApprovalResolved: func(callID string, allow bool) {
				resolvedCount++
				resolvedAllow = allow
			},
			OnToolResult: func(r ToolResultEvent) { result = r },
		},
	}

	res, err := a.Run(context.Background(), "متن را عوض کن")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalText != "انجام شد." {
		t.Errorf("FinalText = %q", res.FinalText)
	}
	if approvalReq.Tool != "edit_file" || approvalReq.Permission != tools.PermWrite || approvalReq.CallID != "call_1" {
		t.Errorf("approval request = %+v", approvalReq)
	}
	if approvalReq.Summary != "Edit main.go" {
		t.Errorf("Summary = %q", approvalReq.Summary)
	}
	if approvalReq.PreviewKind != "diff" || !strings.Contains(approvalReq.Preview, "--- a/main.go") || !strings.Contains(approvalReq.Preview, "+func main() { println(\"hello\") }") {
		t.Errorf("Preview = kind %q\n%s", approvalReq.PreviewKind, approvalReq.Preview)
	}
	if resolvedCount != 1 || !resolvedAllow {
		t.Errorf("resolved = count %d allow %v", resolvedCount, resolvedAllow)
	}
	if result.Status != ToolStatusOK || result.Diff == "" {
		t.Errorf("tool result = %+v", result)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(got), "println(\"hello\")") {
		t.Errorf("file content = %q", got)
	}
	// Usage was not reported, so it must be estimated.
	if !res.EstimatedUsage || res.Usage.InputTokens == 0 || res.Usage.OutputTokens == 0 {
		t.Errorf("usage = %+v estimated=%v", res.Usage, res.EstimatedUsage)
	}
}

func TestRunEditFileApprovalDeny(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, root, "main.go", "package main\n")
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			toolCallEvent(0, "call_1", "edit_file", `{"path":"main.go","old":"package main","new":"package other"}`),
			finishEvent(provider.FinishToolCalls),
		}},
		provider.MockResponse{Events: []provider.Event{
			textEvent("باشه، تغییر نمی200cدهم."),
			finishEvent(provider.FinishStop),
		}},
	)
	var resolved *bool
	var result ToolResultEvent
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Approve:     func(ctx context.Context, req ApprovalRequest) (bool, error) { return false, nil },
		Callbacks: Callbacks{
			OnApprovalResolved: func(callID string, allow bool) { resolved = &allow },
			OnToolResult:       func(r ToolResultEvent) { result = r },
		},
	}

	res, err := a.Run(context.Background(), "تغییر بده")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalText != "باشه، تغییر نمی200cدهم." {
		t.Errorf("FinalText = %q", res.FinalText)
	}
	if resolved == nil || *resolved {
		t.Errorf("approval resolved = %v, want false", resolved)
	}
	if result.Status != ToolStatusDenied || !strings.Contains(result.Output, "permission denied") {
		t.Errorf("tool result = %+v", result)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "package main\n" {
		t.Errorf("file changed after deny: %q", got)
	}
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(reqs))
	}
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	if last.ToolResult == nil || !last.ToolResult.IsError || !strings.Contains(last.ToolResult.Content, "permission denied") {
		t.Errorf("denied tool message = %+v", last)
	}
}

func TestRunDangerousPathRaisesPermissionClass(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".ssh/config", "Host example\n")
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			toolCallEvent(0, "call_1", "edit_file", `{"path":".ssh/config","old":"Host example","new":"Host other"}`),
			finishEvent(provider.FinishToolCalls),
		}},
		provider.MockResponse{Events: []provider.Event{
			textEvent("done"),
			finishEvent(provider.FinishStop),
		}},
	)
	var approvalReq ApprovalRequest
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Approve: func(ctx context.Context, req ApprovalRequest) (bool, error) {
			approvalReq = req
			return false, nil
		},
	}
	if _, err := a.Run(context.Background(), "edit ssh config"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if approvalReq.Permission != tools.PermDangerous {
		t.Errorf("Permission = %q, want dangerous", approvalReq.Permission)
	}
	if approvalReq.Reason == "" || !strings.Contains(approvalReq.Summary, approvalReq.Reason) {
		t.Errorf("Reason = %q, Summary = %q", approvalReq.Reason, approvalReq.Summary)
	}
	if approvalReq.Target != ".ssh/config" {
		t.Errorf("Target = %q, want .ssh/config", approvalReq.Target)
	}
}

func TestRunSafeEditPermissionClassAndTarget(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "main.go", "hello\n")
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			toolCallEvent(0, "call_1", "edit_file", `{"path":"./main.go","old":"hello","new":"hi"}`),
			finishEvent(provider.FinishToolCalls),
		}},
		provider.MockResponse{Events: []provider.Event{
			textEvent("done"),
			finishEvent(provider.FinishStop),
		}},
	)
	var approvalReq ApprovalRequest
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Approve: func(ctx context.Context, req ApprovalRequest) (bool, error) {
			approvalReq = req
			return false, nil
		},
	}
	if _, err := a.Run(context.Background(), "edit main"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if approvalReq.Permission != tools.PermWrite {
		t.Errorf("Permission = %q, want write", approvalReq.Permission)
	}
	if approvalReq.Reason != "" || approvalReq.Summary != "Edit ./main.go" {
		t.Errorf("Reason = %q, Summary = %q", approvalReq.Reason, approvalReq.Summary)
	}
	if approvalReq.Target != "main.go" {
		t.Errorf("Target = %q, want main.go", approvalReq.Target)
	}
}

func TestRunNoApproverDeniesWrite(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, root, "a.txt", "old")
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			toolCallEvent(0, "call_1", "edit_file", `{"path":"a.txt","old":"old","new":"new"}`),
			finishEvent(provider.FinishToolCalls),
		}},
		provider.MockResponse{Events: []provider.Event{
			textEvent("done"),
			finishEvent(provider.FinishStop),
		}},
	)
	var result ToolResultEvent
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Callbacks:   Callbacks{OnToolResult: func(r ToolResultEvent) { result = r }},
	}
	if _, err := a.Run(context.Background(), "change it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != ToolStatusDenied {
		t.Errorf("status = %q, want denied", result.Status)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "old" {
		t.Errorf("file changed: %q", got)
	}
}

func TestRunApproverErrorAbortsRun(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", "old")
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		toolCallEvent(0, "call_1", "edit_file", `{"path":"a.txt","old":"old","new":"new"}`),
		finishEvent(provider.FinishToolCalls),
	}})
	errBoom := errors.New("prompt failed")
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Approve:     func(context.Context, ApprovalRequest) (bool, error) { return false, errBoom },
	}
	_, err := a.Run(context.Background(), "change it")
	if !errors.Is(err, errBoom) {
		t.Errorf("err = %v, want errBoom", err)
	}
}

func TestRunToolErrorReturnedToModel(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", "content")
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			// Ambiguous edit: old text not found. Preview must catch it before
			// any approval prompt.
			toolCallEvent(0, "call_1", "edit_file", `{"path":"a.txt","old":"missing","new":"x"}`),
			// Unknown tool.
			toolCallEvent(1, "call_2", "no_such_tool", `{}`),
			// Invalid JSON arguments.
			toolCallEvent(2, "call_3", "read_file", `{not json`),
			// Missing required argument.
			toolCallEvent(3, "call_4", "read_file", `{}`),
			finishEvent(provider.FinishToolCalls),
		}},
		provider.MockResponse{Events: []provider.Event{
			textEvent("خطاها را دیدم."),
			finishEvent(provider.FinishStop),
		}},
	)
	var results []ToolResultEvent
	var approvals int
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Approve: func(ctx context.Context, req ApprovalRequest) (bool, error) {
			approvals++
			return false, nil
		},
		Callbacks: Callbacks{OnToolResult: func(r ToolResultEvent) { results = append(results, r) }},
	}
	res, err := a.Run(context.Background(), "do things")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalText != "خطاها را دیدم." {
		t.Errorf("FinalText = %q", res.FinalText)
	}
	if approvals != 0 {
		t.Errorf("approvals = %d, want 0 (preview error should skip approval)", approvals)
	}
	if len(results) != 4 {
		t.Fatalf("results = %d, want 4: %+v", len(results), results)
	}
	for i, r := range results {
		if r.Status != ToolStatusError {
			t.Errorf("result[%d] status = %q, want error", i, r.Status)
		}
	}
	if !strings.Contains(results[0].Output, "old text not found") {
		t.Errorf("result[0] = %q", results[0].Output)
	}
	if !strings.Contains(results[1].Output, "unknown tool") || !strings.Contains(results[1].Output, "available_tools") {
		t.Errorf("result[1] = %q", results[1].Output)
	}
	if !strings.Contains(results[2].Output, "not valid JSON") {
		t.Errorf("result[2] = %q", results[2].Output)
	}
	if !strings.Contains(results[3].Output, "path is required") {
		t.Errorf("result[3] = %q", results[3].Output)
	}

	reqs := mock.Requests()
	msgs := reqs[1].Messages
	if len(msgs) != 6 {
		t.Fatalf("second request messages = %d, want 6", len(msgs))
	}
	for _, m := range msgs[2:] {
		if m.Role != provider.RoleTool || m.ToolResult == nil || !m.ToolResult.IsError {
			t.Errorf("expected error tool message, got %+v", m)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(m.ToolResult.Content), &parsed); err != nil || parsed["error"] == nil {
			t.Errorf("tool error content is not a JSON error object: %q", m.ToolResult.Content)
		}
	}
}

func TestRunProviderError(t *testing.T) {
	apiErr := &provider.APIError{Kind: provider.KindAuth, StatusCode: 401, Message: "bad key"}
	mock := provider.NewMock(provider.MockResponse{Err: apiErr})
	a := &Agent{Provider: mock, Model: "m", Registry: tools.NewDefaultRegistry(), ProjectRoot: t.TempDir()}
	_, err := a.Run(context.Background(), "hi")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if provider.KindOf(err) != provider.KindAuth {
		t.Errorf("KindOf = %q, want auth (err: %v)", provider.KindOf(err), err)
	}
	var got *provider.APIError
	if !errors.As(err, &got) || got.StatusCode != 401 {
		t.Errorf("err = %v, want APIError 401", err)
	}
}

func TestRunMaxSteps(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", "x")
	call := provider.MockResponse{Events: []provider.Event{
		toolCallEvent(0, "call", "read_file", `{"path":"a.txt"}`),
		finishEvent(provider.FinishToolCalls),
	}}
	mock := provider.NewMock(call, call, call)
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		MaxSteps:    2,
	}
	_, err := a.Run(context.Background(), "loop")
	if err == nil || !strings.Contains(err.Error(), "maximum of 2 tool steps") {
		t.Fatalf("err = %v, want max steps error", err)
	}
}

func TestRunFinishLengthCompletes(t *testing.T) {
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		textEvent("partial answer"),
		finishEvent(provider.FinishLength),
		usageEvent(3, 4),
	}})
	a := &Agent{Provider: mock, Model: "m", Registry: tools.NewDefaultRegistry(), ProjectRoot: t.TempDir()}
	res, err := a.Run(context.Background(), "write a lot")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinishReason != provider.FinishLength || res.FinalText != "partial answer" {
		t.Errorf("result = %+v", res)
	}
}

// blockingStream blocks in Next until the context is cancelled.
type blockingStream struct {
	closed atomic.Bool
}

func (s *blockingStream) Next(ctx context.Context) (provider.Event, error) {
	<-ctx.Done()
	return provider.Event{}, ctx.Err()
}

func (s *blockingStream) Close() error {
	s.closed.Store(true)
	return nil
}

type blockingProvider struct {
	stream *blockingStream
}

func (p *blockingProvider) Stream(ctx context.Context, req provider.Request) (provider.Stream, error) {
	return p.stream, nil
}

func TestRunCancelDuringStream(t *testing.T) {
	stream := &blockingStream{}
	a := &Agent{Provider: &blockingProvider{stream: stream}, Model: "m", Registry: tools.NewDefaultRegistry(), ProjectRoot: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.Run(ctx, "hi")
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if !stream.closed.Load() {
		t.Error("stream was not closed after cancel")
	}
}

func TestRunCancelDuringApproval(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, root, "a.txt", "old")
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		toolCallEvent(0, "call_1", "edit_file", `{"path":"a.txt","old":"old","new":"new"}`),
		finishEvent(provider.FinishToolCalls),
	}})
	approvalStarted := make(chan struct{})
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Approve: func(ctx context.Context, req ApprovalRequest) (bool, error) {
			close(approvalStarted)
			<-ctx.Done()
			return false, ctx.Err()
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.Run(ctx, "change")
		done <- err
	}()
	select {
	case <-approvalStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("approval was never requested")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	got, _ := os.ReadFile(path)
	if string(got) != "old" {
		t.Errorf("file changed after cancel: %q", got)
	}
}

func TestRunCanceledContextBeforeStart(t *testing.T) {
	mock := provider.NewMock()
	a := &Agent{Provider: mock, Model: "m", Registry: tools.NewDefaultRegistry(), ProjectRoot: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := a.Run(ctx, "hi")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if len(mock.Requests()) != 0 {
		t.Error("provider was called with a canceled context")
	}
}

func TestRunNilProvider(t *testing.T) {
	a := &Agent{}
	if _, err := a.Run(context.Background(), "hi"); err == nil {
		t.Error("expected error for nil provider")
	}
}

func TestRunNilRegistryUsesDefaults(t *testing.T) {
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		textEvent("ok"),
		finishEvent(provider.FinishStop),
	}})
	a := &Agent{Provider: mock, Model: "m"}
	if _, err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(mock.Requests()[0].Tools); got != 5 {
		t.Errorf("tool schemas = %d, want 5 default tools", got)
	}
}

func TestRunMultipleToolCallsInOrder(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", "alpha")
	writeFile(t, root, "b.txt", "beta")
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{
			// Provider streams tool calls out of order; the agent must sort by index.
			toolCallEvent(1, "call_2", "read_file", `{"path":"b.txt"}`),
			toolCallEvent(0, "call_1", "read_file", `{"path":"a.txt"}`),
			finishEvent(provider.FinishToolCalls),
		}},
		provider.MockResponse{Events: []provider.Event{
			textEvent("ok"),
			finishEvent(provider.FinishStop),
		}},
	)
	var order []string
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		Callbacks:   Callbacks{OnToolResult: func(r ToolResultEvent) { order = append(order, r.CallID+":"+strings.TrimSpace(r.Output)) }},
	}
	if _, err := a.Run(context.Background(), "read both"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Join(order, ",") != "call_1:alpha,call_2:beta" {
		t.Errorf("order = %v", order)
	}
}
