package agent

import (
	"context"
	"testing"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/tools"
)

func TestRunIncludesHistory(t *testing.T) {
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		textEvent("پاسخ دوم"),
		finishEvent(provider.FinishStop),
	}})
	history := []provider.Message{
		{Role: provider.RoleUser, Text: "پیام اول"},
		{Role: provider.RoleAssistant, Text: "پاسخ اول"},
	}
	a := &Agent{
		Provider:    mock,
		Model:       "test-model",
		Registry:    tools.NewDefaultRegistry(),
		ProjectRoot: t.TempDir(),
		History:     history,
	}
	res, err := a.Run(context.Background(), "پیام دوم")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(reqs))
	}
	msgs := reqs[0].Messages
	if len(msgs) != 3 {
		t.Fatalf("request messages = %d, want 3: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != provider.RoleUser || msgs[0].Text != "پیام اول" ||
		msgs[1].Role != provider.RoleAssistant || msgs[1].Text != "پاسخ اول" ||
		msgs[2].Role != provider.RoleUser || msgs[2].Text != "پیام دوم" {
		t.Errorf("request messages = %+v", msgs)
	}
	if len(res.Messages) != 4 {
		t.Errorf("result messages = %d, want 4 (history + user + assistant)", len(res.Messages))
	}
	// The caller's history slice is not mutated.
	if len(history) != 2 || history[0].Text != "پیام اول" || history[1].Text != "پاسخ اول" {
		t.Errorf("caller history mutated: %+v", history)
	}
}

func TestRunWithoutHistoryUnchanged(t *testing.T) {
	mock := provider.NewMock(provider.MockResponse{Events: []provider.Event{
		textEvent("ok"),
		finishEvent(provider.FinishStop),
	}})
	a := &Agent{Provider: mock, Model: "m", Registry: tools.NewDefaultRegistry(), ProjectRoot: t.TempDir()}
	if _, err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	msgs := mock.Requests()[0].Messages
	if len(msgs) != 1 || msgs[0].Role != provider.RoleUser || msgs[0].Text != "hi" {
		t.Errorf("request messages = %+v, want only the user message", msgs)
	}
}
