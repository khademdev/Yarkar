package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOpenAIStreamText(t *testing.T) {
	var got struct {
		path      string
		auth      string
		method    string
		model     string
		stream    bool
		messages  []map[string]any
		tools     []map[string]any
		maxTokens int
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path = r.URL.Path
		got.auth = r.Header.Get("Authorization")
		got.method = r.Method
		var body struct {
			Model     string           `json:"model"`
			Stream    bool             `json:"stream"`
			Messages  []map[string]any `json:"messages"`
			Tools     []map[string]any `json:"tools"`
			MaxTokens int              `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		got.model = body.Model
		got.stream = body.Stream
		got.messages = body.Messages
		got.tools = body.Tools
		got.maxTokens = body.MaxTokens

		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		events := []string{
			": keep-alive\n\n",
			"data: {\"choices\":[{\"delta\":{\"content\":\"سلام \"}}]}\n\n",
			"data: {\"choices\":[{\"delta\":{\"content\":\"دنیا\"}}]}\n\n",
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":4}}\n\n",
			"data: [DONE]\n\n",
		}
		for _, ev := range events {
			fmt.Fprint(w, ev)
			flusher.Flush()
		}
	}))
	defer srv.Close()

	p, err := NewOpenAI(OpenAIOptions{BaseURL: srv.URL + "/v1/", APIKey: "sk-test-key-123"})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	req := Request{
		Model:     "test-model",
		System:    "You are Yarkar.",
		Messages:  []Message{{Role: RoleUser, Text: "سلام"}},
		Tools:     []ToolSchema{{Name: "read_file", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)}},
		MaxTokens: 100,
	}
	stream, err := p.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, calls, usage, finish, err := ReadAll(context.Background(), stream)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if text != "سلام دنیا" {
		t.Errorf("text = %q", text)
	}
	if len(calls) != 0 {
		t.Errorf("calls = %v, want none", calls)
	}
	if usage.InputTokens != 10 || usage.OutputTokens != 4 {
		t.Errorf("usage = %+v", usage)
	}
	if finish != FinishStop {
		t.Errorf("finish = %q", finish)
	}

	if got.path != "/v1/chat/completions" {
		t.Errorf("path = %q", got.path)
	}
	if got.method != http.MethodPost {
		t.Errorf("method = %q", got.method)
	}
	if got.auth != "Bearer sk-test-key-123" {
		t.Errorf("auth = %q", got.auth)
	}
	if got.model != "test-model" || !got.stream || got.maxTokens != 100 {
		t.Errorf("request fields = %+v", got)
	}
	if len(got.messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(got.messages))
	}
	if got.messages[0]["role"] != "system" || got.messages[0]["content"] != "You are Yarkar." {
		t.Errorf("system message = %v", got.messages[0])
	}
	if got.messages[1]["role"] != "user" || got.messages[1]["content"] != "سلام" {
		t.Errorf("user message = %v", got.messages[1])
	}
	if len(got.tools) != 1 {
		t.Fatalf("tools = %d, want 1", len(got.tools))
	}
	fn := got.tools[0]["function"].(map[string]any)
	if got.tools[0]["type"] != "function" || fn["name"] != "read_file" {
		t.Errorf("tool = %v", got.tools[0])
	}
}

func TestOpenAIStreamSplitToolCallDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"a.go\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"list_dir","arguments":"{}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		}
		for _, ev := range events {
			fmt.Fprint(w, ev, "\n\n")
		}
	}))
	defer srv.Close()

	p, err := NewOpenAI(OpenAIOptions{BaseURL: srv.URL, APIKey: "k"})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	stream, err := p.Stream(context.Background(), Request{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Text: "hi"}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, calls, _, finish, err := ReadAll(context.Background(), stream)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if finish != FinishToolCalls {
		t.Errorf("finish = %q, want tool_calls", finish)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	if calls[0].ID != "call_1" || calls[0].Name != "read_file" || calls[0].Arguments != `{"path":"a.go"}` {
		t.Errorf("call[0] = %+v", calls[0])
	}
	if calls[1].ID != "call_2" || calls[1].Name != "list_dir" || calls[1].Arguments != "{}" {
		t.Errorf("call[1] = %+v", calls[1])
	}
}

func TestOpenAIRequestMessagesWithTools(t *testing.T) {
	var raw map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p, err := NewOpenAI(OpenAIOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	stream, err := p.Stream(context.Background(), Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Text: "fix it"},
			{Role: RoleAssistant, Text: "reading", ToolCalls: []ToolCall{{ID: "call_1", Name: "read_file", Arguments: `{"path":"a.go"}`}}},
			{Role: RoleTool, ToolResult: &ToolResult{CallID: "call_1", Name: "read_file", Content: "package main"}},
		},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	msgs := raw["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages = %d, want 3", len(msgs))
	}
	assistant := msgs[1].(map[string]any)
	tcs := assistant["tool_calls"].([]any)
	tc := tcs[0].(map[string]any)
	if tc["id"] != "call_1" || tc["type"] != "function" {
		t.Errorf("tool_call = %v", tc)
	}
	tool := msgs[2].(map[string]any)
	if tool["role"] != "tool" || tool["tool_call_id"] != "call_1" || tool["content"] != "package main" {
		t.Errorf("tool message = %v", tool)
	}
	opts := raw["stream_options"].(map[string]any)
	if opts["include_usage"] != true {
		t.Errorf("stream_options = %v", opts)
	}
}

func TestOpenAIHTTPErrors(t *testing.T) {
	cases := []struct {
		status int
		body   string
		kind   ErrorKind
	}{
		{http.StatusUnauthorized, `{"error":{"message":"bad key"}}`, KindAuth},
		{http.StatusForbidden, `{"error":{"message":"forbidden"}}`, KindAuth},
		{http.StatusTooManyRequests, `{"error":{"message":"slow down"}}`, KindRateLimit},
		{http.StatusInternalServerError, `{"error":{"message":"boom"}}`, KindOther},
		{http.StatusBadGateway, `plain gateway error`, KindOther},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("status_%d", tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()

			p, err := NewOpenAI(OpenAIOptions{BaseURL: srv.URL, APIKey: "sk-do-not-leak"})
			if err != nil {
				t.Fatalf("NewOpenAI: %v", err)
			}
			_, err = p.Stream(context.Background(), Request{Model: "m"})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if KindOf(err) != tc.kind {
				t.Errorf("KindOf = %q, want %q (err: %v)", KindOf(err), tc.kind, err)
			}
			if strings.Contains(err.Error(), "sk-do-not-leak") {
				t.Errorf("error leaked API key: %v", err)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error type %T, want *APIError", err)
			}
			if apiErr.StatusCode != tc.status {
				t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, tc.status)
			}
		})
	}
}

func TestOpenAIStreamErrorMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"error\":{\"message\":\"model overloaded\"}}\n\n")
	}))
	defer srv.Close()

	p, err := NewOpenAI(OpenAIOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	stream, err := p.Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer stream.Close()
	_, err = stream.Next(context.Background())
	if err == nil || !strings.Contains(err.Error(), "model overloaded") {
		t.Fatalf("err = %v, want provider stream error", err)
	}
}

func TestOpenAIMalformedChunk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {not json}\n\n")
	}))
	defer srv.Close()

	p, err := NewOpenAI(OpenAIOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	stream, err := p.Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer stream.Close()
	_, err = stream.Next(context.Background())
	if err == nil {
		t.Fatal("expected error for malformed chunk")
	}
	if KindOf(err) != KindOther {
		t.Errorf("KindOf = %q, want other", KindOf(err))
	}
}

func TestOpenAIStreamCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	p, err := NewOpenAI(OpenAIOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := p.Stream(ctx, Request{Model: "m"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer stream.Close()

	ev, err := stream.Next(ctx)
	if err != nil {
		t.Fatalf("first Next: %v", err)
	}
	if ev.Text != "first" {
		t.Fatalf("first text = %q", ev.Text)
	}

	cancel()
	done := make(chan error, 1)
	go func() {
		_, err := stream.Next(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error after cancel")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Next did not return promptly after cancel")
	}
}

func TestOpenAIClose(t *testing.T) {
	requestDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(requestDone)
	}))
	defer srv.Close()

	p, err := NewOpenAI(OpenAIOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	stream, err := p.Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if ev, err := stream.Next(context.Background()); err != nil || ev.Text != "hi" {
		t.Fatalf("Next = %+v, %v", ev, err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := stream.Next(context.Background()); !errors.Is(err, ErrStreamClosed) {
		t.Errorf("Next after Close err = %v, want ErrStreamClosed", err)
	}
	select {
	case <-requestDone:
	case <-time.After(3 * time.Second):
		t.Error("closing the stream did not end the server request")
	}
}

func TestOpenAINetworkErrorType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	p, err := NewOpenAI(OpenAIOptions{BaseURL: url, APIKey: "sk-do-not-leak"})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	_, err = p.Stream(context.Background(), Request{Model: "m"})
	if err == nil {
		t.Fatal("expected network error, got nil")
	}
	var netErr *NetworkError
	if !errors.As(err, &netErr) {
		t.Errorf("error type %T, want *NetworkError (err: %v)", err, err)
	}
	if KindOf(err) != KindOther {
		t.Errorf("KindOf = %q, want other", KindOf(err))
	}
	if strings.Contains(err.Error(), "sk-do-not-leak") {
		t.Errorf("error leaked API key: %v", err)
	}
}

func TestNewOpenAIValidation(t *testing.T) {
	if _, err := NewOpenAI(OpenAIOptions{}); err == nil {
		t.Error("expected error for empty base URL")
	}
	if _, err := NewOpenAI(OpenAIOptions{BaseURL: "ftp://example.com"}); err == nil {
		t.Error("expected error for non-http base URL")
	}
}

func TestOpenAIInvalidToolSchema(t *testing.T) {
	p, err := NewOpenAI(OpenAIOptions{BaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	_, err = p.Stream(context.Background(), Request{
		Model: "m",
		Tools: []ToolSchema{{Name: "bad", Parameters: json.RawMessage(`{not json`)}},
	})
	if err == nil {
		t.Fatal("expected error for invalid tool schema")
	}
}

func TestMockProvider(t *testing.T) {
	m := NewMock(
		MockResponse{Events: []Event{
			{Type: EventTextDelta, Text: "hello"},
			{Type: EventFinish, FinishReason: FinishStop},
		}},
		MockResponse{Events: []Event{{Type: EventTextDelta, Text: "partial"}}, Err: errors.New("boom"), ErrAt: 1},
	)

	stream, err := m.Stream(context.Background(), Request{Model: "m1"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, _, _, finish, err := ReadAll(context.Background(), stream)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if text != "hello" || finish != FinishStop {
		t.Errorf("text=%q finish=%q", text, finish)
	}

	stream, err = m.Stream(context.Background(), Request{Model: "m2"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _, _, _, err = ReadAll(context.Background(), stream)
	if err == nil || err.Error() != "boom" {
		t.Errorf("err = %v, want boom", err)
	}

	if _, err := m.Stream(context.Background(), Request{}); err == nil {
		t.Error("expected error when no scripted response is left")
	}
	reqs := m.Requests()
	if len(reqs) != 3 || reqs[0].Model != "m1" || reqs[1].Model != "m2" {
		t.Errorf("requests = %+v", reqs)
	}

	// Next on a closed mock stream returns ErrStreamClosed.
	closedMock := NewMock(MockResponse{Events: []Event{{Type: EventTextDelta, Text: "x"}}})
	s, err := closedMock.Stream(context.Background(), Request{})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := s.Next(context.Background()); !errors.Is(err, ErrStreamClosed) {
		t.Errorf("Next after Close err = %v", err)
	}
}
