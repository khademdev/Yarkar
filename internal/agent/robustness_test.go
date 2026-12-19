package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/tools"
)

func retryAgent(mock *provider.Mock, cbs Callbacks) *Agent {
	return &Agent{
		Provider:       mock,
		Model:          "m",
		Registry:       tools.NewRegistry(),
		ProjectRoot:    "",
		MaxRetries:     DefaultMaxRetries,
		RetryBaseDelay: time.Millisecond,
		Callbacks:      cbs,
	}
}

func okResponse(text string) provider.MockResponse {
	return provider.MockResponse{Events: []provider.Event{
		textEvent(text),
		finishEvent(provider.FinishStop),
	}}
}

func TestRunRetriesTransientProviderErrors(t *testing.T) {
	mock := provider.NewMock(
		provider.MockResponse{Err: &provider.APIError{Kind: provider.KindRateLimit, StatusCode: 429, Message: "slow down"}},
		provider.MockResponse{Err: &provider.APIError{Kind: provider.KindOther, StatusCode: 502, Message: "bad gateway"}},
		provider.MockResponse{Err: &provider.NetworkError{Err: errors.New("connection reset")}},
		okResponse("recovered"),
	)
	var attempts []int
	a := retryAgent(mock, Callbacks{OnRetry: func(attempt int, err error) {
		if err == nil {
			t.Error("OnRetry called with nil error")
		}
		attempts = append(attempts, attempt)
	}})
	res, err := a.Run(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalText != "recovered" {
		t.Errorf("FinalText = %q, want recovered", res.FinalText)
	}
	if got := len(mock.Requests()); got != 4 {
		t.Errorf("provider calls = %d, want 4 (3 retries + success)", got)
	}
	if len(attempts) != 3 || attempts[0] != 1 || attempts[1] != 2 || attempts[2] != 3 {
		t.Errorf("OnRetry attempts = %v, want [1 2 3]", attempts)
	}
}

func TestRunRetryStopsAtBound(t *testing.T) {
	boom := &provider.APIError{Kind: provider.KindOther, StatusCode: 503, Message: "unavailable"}
	mock := provider.NewMock(
		provider.MockResponse{Err: boom},
		provider.MockResponse{Err: boom},
		provider.MockResponse{Err: boom},
		provider.MockResponse{Err: boom},
	)
	a := retryAgent(mock, Callbacks{})
	a.MaxRetries = 2
	_, err := a.Run(context.Background(), "hi")
	if err == nil {
		t.Fatal("Run succeeded, want provider error")
	}
	var apiErr *provider.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 503 {
		t.Errorf("err = %v, want APIError 503", err)
	}
	if got := len(mock.Requests()); got != 3 {
		t.Errorf("provider calls = %d, want 3 (initial + 2 retries)", got)
	}
}

func TestRunDoesNotRetryAuthOrValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"auth 401", &provider.APIError{Kind: provider.KindAuth, StatusCode: 401, Message: "bad key"}},
		{"auth 403", &provider.APIError{Kind: provider.KindAuth, StatusCode: 403, Message: "forbidden"}},
		{"bad request 400", &provider.APIError{Kind: provider.KindOther, StatusCode: 400, Message: "invalid model"}},
		{"context overflow", &provider.APIError{Kind: provider.KindOther, StatusCode: 400, Message: "maximum context length exceeded"}},
		{"malformed stream", &provider.APIError{Kind: provider.KindOther, Message: "malformed stream chunk from provider"}},
		{"validation", errors.New("provider: tool has invalid JSON Schema")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := provider.NewMock(provider.MockResponse{Err: tc.err})
			a := retryAgent(mock, Callbacks{OnRetry: func(int, error) {
				t.Error("OnRetry called for non-retryable error")
			}})
			_, err := a.Run(context.Background(), "hi")
			if err == nil {
				t.Fatal("Run succeeded, want error")
			}
			if got := len(mock.Requests()); got != 1 {
				t.Errorf("provider calls = %d, want 1 (no retry)", got)
			}
			if provider.KindOf(err) != provider.KindOf(tc.err) {
				t.Errorf("KindOf = %q, want %q", provider.KindOf(err), provider.KindOf(tc.err))
			}
		})
	}
}

func TestRunRetryHonorsCancellationDuringBackoff(t *testing.T) {
	mock := provider.NewMock(
		provider.MockResponse{Err: &provider.APIError{Kind: provider.KindRateLimit, StatusCode: 429, Message: "slow down"}},
		okResponse("unused"),
	)
	retrying := make(chan struct{})
	a := retryAgent(mock, Callbacks{OnRetry: func(int, error) { close(retrying) }})
	a.RetryBaseDelay = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.Run(ctx, "hi")
		done <- err
	}()
	select {
	case <-retrying:
	case <-time.After(3 * time.Second):
		t.Fatal("OnRetry was never called")
	}
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return promptly after cancel during backoff")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("cancel took %s, want prompt return", elapsed)
	}
	if got := len(mock.Requests()); got != 1 {
		t.Errorf("provider calls = %d, want 1 (no retry after cancel)", got)
	}
}

func TestRunNoRetryAfterPartialOutput(t *testing.T) {
	mock := provider.NewMock(
		provider.MockResponse{
			Events: []provider.Event{textEvent("partial ")},
			Err:    &provider.APIError{Kind: provider.KindOther, StatusCode: 500, Message: "boom"},
			ErrAt:  1,
		},
		okResponse("should not be used"),
	)
	var deltas []string
	a := retryAgent(mock, Callbacks{OnTextDelta: func(d string) { deltas = append(deltas, d) }})
	_, err := a.Run(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want stream error boom", err)
	}
	if got := len(mock.Requests()); got != 1 {
		t.Errorf("provider calls = %d, want 1 (no retry after text was streamed)", got)
	}
	if strings.Join(deltas, "") != "partial " {
		t.Errorf("deltas = %q, want partial output without duplication", deltas)
	}
}

func TestRunToolCallsFinishWithoutToolCalls(t *testing.T) {
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		textEvent("I will fix the bug."),
		finishEvent(provider.FinishToolCalls),
		usageEvent(7, 3),
	}})
	var usage provider.Usage
	var gotUsage bool
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewRegistry(),
		ProjectRoot: t.TempDir(),
		Callbacks:   Callbacks{OnUsage: func(u provider.Usage, _ bool) { usage, gotUsage = u, true }},
	}
	_, err := a.Run(context.Background(), "fix it")
	if err == nil {
		t.Fatal("Run succeeded, want error for missing tool calls")
	}
	if !strings.Contains(err.Error(), "tool_calls") || !strings.Contains(err.Error(), "no tool calls") {
		t.Errorf("err = %v, want clear missing tool calls error", err)
	}
	if !gotUsage || usage.InputTokens != 7 || usage.OutputTokens != 3 {
		t.Errorf("usage = %+v emitted=%v, want 7/3 emitted", usage, gotUsage)
	}
}

func TestRunMaxStepsEmitsUsage(t *testing.T) {
	call := provider.MockResponse{Events: []provider.Event{
		toolCallEvent(0, "call", "read_file", `{"path":"a.txt"}`),
		finishEvent(provider.FinishToolCalls),
		usageEvent(10, 2),
	}}
	root := t.TempDir()
	writeFile(t, root, "a.txt", "x")
	mock := provider.NewMock(call, call)
	var usage provider.Usage
	var gotUsage bool
	a := &Agent{
		Provider:    mock,
		Model:       "m",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: root,
		MaxSteps:    2,
		Callbacks:   Callbacks{OnUsage: func(u provider.Usage, _ bool) { usage, gotUsage = u, true }},
	}
	_, err := a.Run(context.Background(), "loop")
	if err == nil || !strings.Contains(err.Error(), "maximum of 2 tool steps") {
		t.Fatalf("err = %v, want max steps error", err)
	}
	if !gotUsage || usage.InputTokens != 20 || usage.OutputTokens != 4 {
		t.Errorf("usage = %+v emitted=%v, want 20/4 emitted", usage, gotUsage)
	}
}
