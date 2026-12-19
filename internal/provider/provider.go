// Package provider defines the model provider abstraction and its
// OpenAI-compatible implementation.
//
// A provider streams one chat completion that may contain text and tool
// calls. The agent loop consumes Events until the stream returns io.EOF.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Role identifies the author of a Message.
type Role string

// Message roles.
const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ToolCall is a complete tool call requested by the model.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // raw JSON object text as sent by the model
}

// ToolResult is the result of one tool call, sent back to the model.
type ToolResult struct {
	CallID  string
	Name    string
	Content string
	IsError bool
}

// Message is one chat message. User and system messages use Text. Assistant
// messages use Text and/or ToolCalls. Tool messages use ToolResult.
type Message struct {
	Role       Role
	Text       string
	ToolCalls  []ToolCall
	ToolResult *ToolResult
}

// ToolSchema describes a tool to the model.
type ToolSchema struct {
	Name        string
	Description string
	Parameters  json.RawMessage // JSON Schema for the arguments object
}

// Request is one chat completion request.
type Request struct {
	Model       string
	System      string
	Messages    []Message
	Tools       []ToolSchema
	MaxTokens   int
	Temperature float64 // 0 means provider default
}

// EventType identifies the kind of stream Event.
type EventType string

// Stream event types.
const (
	EventTextDelta     EventType = "text_delta"
	EventToolCallDelta EventType = "tool_call_delta"
	EventUsage         EventType = "usage"
	EventFinish        EventType = "finish"
)

// ToolCallDelta is a fragment of a tool call. The first fragment for an index
// carries ID and Name; later fragments carry Arguments pieces.
type ToolCallDelta struct {
	Index     int
	ID        string
	Name      string
	Arguments string
}

// Usage is the token usage reported by the provider.
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// Event is a small union: exactly one field group is set, chosen by Type.
type Event struct {
	Type         EventType
	Text         string        // EventTextDelta
	ToolCall     ToolCallDelta // EventToolCallDelta
	Usage        Usage         // EventUsage
	FinishReason string        // EventFinish: stop, tool_calls, length, or ""
}

// Finish reason values used by EventFinish.
const (
	FinishStop      = "stop"
	FinishToolCalls = "tool_calls"
	FinishLength    = "length"
)

// Stream yields events for one completion. Next returns io.EOF when the stream
// ends normally. Close must always be called.
type Stream interface {
	Next(ctx context.Context) (Event, error)
	Close() error
}

// Provider starts a streaming completion.
type Provider interface {
	Stream(ctx context.Context, req Request) (Stream, error)
}

// ErrorKind classifies provider errors for callers and protocol error codes.
type ErrorKind string

// Provider error kinds.
const (
	KindAuth      ErrorKind = "auth"
	KindRateLimit ErrorKind = "rate_limit"
	KindOther     ErrorKind = "other"
)

// APIError is an error returned by the model endpoint. It never contains the
// API key.
type APIError struct {
	Kind       ErrorKind
	StatusCode int
	Message    string
}

// Error implements error.
func (e *APIError) Error() string {
	if e.StatusCode > 0 {
		return fmt.Sprintf("provider error (%s, HTTP %d): %s", e.Kind, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("provider error (%s): %s", e.Kind, e.Message)
}

// NetworkError wraps a transport or stream-read failure (for example a reset
// connection or a DNS failure). It marks errors that can succeed on retry.
// The message never contains request headers or the API key.
type NetworkError struct {
	Err error
}

// Error implements error.
func (e *NetworkError) Error() string { return e.Err.Error() }

// Unwrap returns the underlying transport error.
func (e *NetworkError) Unwrap() error { return e.Err }

// KindOf returns the kind of a provider error, or KindOther for other errors.
func KindOf(err error) ErrorKind {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Kind
	}
	return KindOther
}

// ErrStreamClosed is returned by Next after Close.
var ErrStreamClosed = errors.New("provider: stream closed")

// ReadAll drains a stream into complete text, tool calls, usage, and finish
// reason. It is a helper for tests and simple callers; the agent loop reads
// events directly so it can stream deltas.
func ReadAll(ctx context.Context, s Stream) (text string, calls []ToolCall, usage Usage, finish string, err error) {
	defer func() {
		if cerr := s.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	byIndex := map[int]*ToolCall{}
	var order []int
	for {
		ev, err := s.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, Usage{}, "", err
		}
		switch ev.Type {
		case EventTextDelta:
			text += ev.Text
		case EventToolCallDelta:
			d := ev.ToolCall
			tc, ok := byIndex[d.Index]
			if !ok {
				tc = &ToolCall{}
				byIndex[d.Index] = tc
				order = append(order, d.Index)
			}
			if d.ID != "" {
				tc.ID = d.ID
			}
			if d.Name != "" {
				tc.Name = d.Name
			}
			tc.Arguments += d.Arguments
		case EventUsage:
			usage = ev.Usage
		case EventFinish:
			finish = ev.FinishReason
		}
	}
	for _, idx := range order {
		calls = append(calls, *byIndex[idx])
	}
	return text, calls, usage, finish, nil
}
