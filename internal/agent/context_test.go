package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/tools"
)

func TestSummarizeOverThreshold(t *testing.T) {
	oldUser := "User said: " + strings.Repeat("old detail ", 600)
	persian := "این متن فارسی است:\n```go\nfmt.Println(\"سلام\")\n```"
	oldAssistant := strings.Repeat("assistant note ", 670)
	history := []provider.Message{
		{Role: provider.RoleUser, Text: oldUser + "\n" + persian},
		{Role: provider.RoleAssistant, Text: oldAssistant},
		{Role: provider.RoleUser, Text: "middle question"},
		{Role: provider.RoleAssistant, Text: "middle answer"},
	}
	summaryText := "خلاصه: کار قبلی انجام شد.\n```go\nfmt.Println(\"سلام\")\n```"
	mock := provider.NewMock(
		provider.MockResponse{Events: []provider.Event{textEvent(summaryText), finishEvent(provider.FinishStop)}},
		provider.MockResponse{Events: []provider.Event{textEvent("final answer"), finishEvent(provider.FinishStop)}},
	)
	a := &Agent{
		Provider:      mock,
		Model:         "m",
		Registry:      tools.NewRegistry(tools.NewReadFile()),
		ProjectRoot:   t.TempDir(),
		SystemPrompt:  "system prompt",
		History:       history,
		ContextWindow: 4000,
	}
	res, err := a.Run(context.Background(), "new question")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalText != "final answer" {
		t.Errorf("FinalText = %q, want final answer", res.FinalText)
	}
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2 (summary + answer)", len(reqs))
	}

	sreq := reqs[0]
	if sreq.System != summarySystemPrompt || len(sreq.Tools) != 0 || len(sreq.Messages) != 1 {
		t.Fatalf("summary request = %+v", sreq)
	}
	transcript := sreq.Messages[0].Text
	if !strings.Contains(transcript, persian) {
		t.Errorf("summary transcript changed Persian text or code block:\n%s", transcript)
	}
	if !strings.Contains(transcript, "User said: old detail") || !strings.Contains(transcript, "assistant note") {
		t.Errorf("summary transcript missing older messages:\n%s", transcript)
	}

	req := reqs[1]
	if req.System != "system prompt" {
		t.Errorf("system prompt changed: %q", req.System)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "read_file" {
		t.Errorf("tool schemas changed: %+v", req.Tools)
	}
	if len(req.Messages) != 4 {
		t.Fatalf("request messages = %d, want 4 (summary + recent turn)", len(req.Messages))
	}
	first := req.Messages[0]
	if first.Role != provider.RoleUser || first.Text != summaryPrefix+summaryText {
		t.Errorf("summary message = %+v, want exact summary text without normalization", first)
	}
	for _, m := range req.Messages[1:] {
		if strings.Contains(m.Text, "old detail") || strings.Contains(m.Text, "assistant note") {
			t.Errorf("older raw text leaked into recent part: %+v", m)
		}
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != provider.RoleUser || last.Text != "new question" {
		t.Errorf("last message = %+v, want the current user message", last)
	}
}

func TestNoSummarizeBelowThreshold(t *testing.T) {
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		textEvent("ok"),
		finishEvent(provider.FinishStop),
	}})
	history := []provider.Message{
		{Role: provider.RoleUser, Text: "first"},
		{Role: provider.RoleAssistant, Text: "reply"},
	}
	a := &Agent{
		Provider:      mock,
		Model:         "m",
		Registry:      tools.NewRegistry(),
		ProjectRoot:   t.TempDir(),
		History:       history,
		ContextWindow: 128000,
	}
	if _, err := a.Run(context.Background(), "next"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(reqs))
	}
	msgs := reqs[0].Messages
	if len(msgs) != 3 || msgs[0].Text != "first" || msgs[1].Text != "reply" || msgs[2].Text != "next" {
		t.Errorf("messages = %+v, want untouched history plus new message", msgs)
	}
}

func TestPlanSummarySplitKeepsToolPairs(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleUser, Text: strings.Repeat("a", 400)},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{
			ID:        "c1",
			Name:      "read_file",
			Arguments: `{"path":"` + strings.Repeat("p", 400) + `"}`,
		}}},
		{Role: provider.RoleTool, ToolResult: &provider.ToolResult{
			CallID:  "c1",
			Name:    "read_file",
			Content: strings.Repeat("r", 800),
		}},
		{Role: provider.RoleAssistant, Text: "answer"},
		{Role: provider.RoleUser, Text: "next"},
	}
	reserve := estimateTokens(summaryPrefix) + summaryReserveTokens

	// The budget fits the suffix from message 3, but message 2 is a tool
	// result, so the split must skip it and keep the tool pair together.
	threshold := estimateMessagesTokens(msgs[2:]) + reserve + 10
	if split := planSummarySplit(msgs, 0, threshold); split != 3 {
		t.Errorf("split = %d, want 3 (must not start recent with a tool result)", split)
	}

	// Enough budget for the tool call group: splitting at message 1 keeps the
	// assistant tool call and its result in the recent part.
	threshold = estimateMessagesTokens(msgs[1:]) + reserve + 10
	if split := planSummarySplit(msgs, 0, threshold); split != 1 {
		t.Errorf("split = %d, want 1", split)
	}

	// No budget at all: summarize everything before the latest user message.
	if split := planSummarySplit(msgs, 0, 1); split != 4 {
		t.Errorf("split = %d, want 4 (latest user turn stays recent)", split)
	}

	// Only the current user message: nothing to summarize.
	if split := planSummarySplit(msgs[4:], 0, 1); split != 0 {
		t.Errorf("split = %d, want 0", split)
	}
}

func TestProviderOverflowSummarizesAndRetries(t *testing.T) {
	history := []provider.Message{
		{Role: provider.RoleUser, Text: "earlier question"},
		{Role: provider.RoleAssistant, Text: "earlier answer"},
	}
	mock := provider.NewMock(
		provider.MockResponse{Err: &provider.APIError{StatusCode: 400, Message: "maximum context length exceeded"}},
		provider.MockResponse{Events: []provider.Event{textEvent("SUMMARY"), finishEvent(provider.FinishStop)}},
		provider.MockResponse{Events: []provider.Event{textEvent("answer"), finishEvent(provider.FinishStop)}},
	)
	a := &Agent{
		Provider:      mock,
		Model:         "m",
		Registry:      tools.NewRegistry(),
		ProjectRoot:   t.TempDir(),
		History:       history,
		ContextWindow: 100000,
	}
	res, err := a.Run(context.Background(), "now")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalText != "answer" {
		t.Errorf("FinalText = %q, want answer", res.FinalText)
	}
	reqs := mock.Requests()
	if len(reqs) != 3 {
		t.Fatalf("provider calls = %d, want 3 (failed, summary, retry)", len(reqs))
	}
	if reqs[1].System != summarySystemPrompt || len(reqs[1].Tools) != 0 {
		t.Errorf("summary request = %+v", reqs[1])
	}
	if got := reqs[1].Messages[0].Text; got != "User:\nearlier question\n\nAssistant:\nearlier answer" {
		t.Errorf("summary transcript = %q", got)
	}
	msgs := reqs[2].Messages
	if len(msgs) != 2 || msgs[0].Text != summaryPrefix+"SUMMARY" || msgs[1].Text != "now" {
		t.Errorf("retry messages = %+v", msgs)
	}
}

func TestOverflowWithoutOlderMessagesReturnsError(t *testing.T) {
	overflow := &provider.APIError{StatusCode: 400, Message: "maximum context length exceeded"}
	mock := provider.NewMock(provider.MockResponse{Err: overflow})
	a := &Agent{
		Provider:      mock,
		Model:         "m",
		Registry:      tools.NewRegistry(),
		ProjectRoot:   t.TempDir(),
		ContextWindow: 100000,
	}
	_, err := a.Run(context.Background(), "hi")
	if err == nil {
		t.Fatal("Run succeeded, want overflow error")
	}
	var apiErr *provider.APIError
	if !errors.As(err, &apiErr) || apiErr.Message != overflow.Message {
		t.Errorf("err = %v, want provider overflow error", err)
	}
	if len(mock.Requests()) != 1 {
		t.Errorf("provider calls = %d, want 1", len(mock.Requests()))
	}
}

func TestSummarizeErrorReturned(t *testing.T) {
	history := []provider.Message{
		{Role: provider.RoleUser, Text: strings.Repeat("x", 8000)},
		{Role: provider.RoleAssistant, Text: strings.Repeat("y", 8000)},
	}
	mock := provider.NewMock(provider.MockResponse{
		Err: &provider.APIError{Kind: provider.KindRateLimit, StatusCode: 429, Message: "rate limited"},
	})
	a := &Agent{
		Provider:      mock,
		Model:         "m",
		Registry:      tools.NewRegistry(),
		ProjectRoot:   t.TempDir(),
		History:       history,
		ContextWindow: 2000,
	}
	_, err := a.Run(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "summarize history") {
		t.Fatalf("err = %v, want summarize history error", err)
	}
	if len(mock.Requests()) != 1 {
		t.Errorf("provider calls = %d, want 1", len(mock.Requests()))
	}
}

func TestRenderTranscriptPreservesText(t *testing.T) {
	user := "سؤال با حرف عربی ي و کد:\n```go\nx := 1\n```"
	msgs := []provider.Message{
		{Role: provider.RoleUser, Text: user},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{
			ID:        "c1",
			Name:      "read_file",
			Arguments: `{"path":"a.go"}`,
		}}},
		{Role: provider.RoleTool, ToolResult: &provider.ToolResult{
			CallID:  "c1",
			Name:    "read_file",
			Content: "package a\n",
		}},
	}
	out := renderTranscript(msgs)
	for _, want := range []string{
		user,
		`Assistant tool call: read_file {"path":"a.go"}`,
		"Tool result (read_file, ok):\npackage a",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("transcript missing %q:\n%s", want, out)
		}
	}
}
