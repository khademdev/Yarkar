package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const maxErrorBody = 8 << 10

// OpenAIOptions configures the OpenAI-compatible provider.
type OpenAIOptions struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

// OpenAI calls an OpenAI-compatible /chat/completions endpoint with
// stream=true. It works with OpenAI, OpenRouter, Ollama, LM Studio, and other
// compatible servers.
type OpenAI struct {
	endpoint string
	apiKey   string
	client   *http.Client
}

// NewOpenAI validates the options and returns an OpenAI-compatible provider.
func NewOpenAI(opts OpenAIOptions) (*OpenAI, error) {
	base := strings.TrimRight(opts.BaseURL, "/")
	if base == "" {
		return nil, errors.New("provider: base URL is required")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return nil, fmt.Errorf("provider: base URL %q must start with http:// or https://", base)
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Transport: newTransport(platformSystemProxy())}
	}
	return &OpenAI{
		endpoint: base + "/chat/completions",
		apiKey:   opts.APIKey,
		client:   client,
	}, nil
}

// wire request and response types (unexported).

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Name       string         `json:"name,omitempty"`
}

type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireToolFunction `json:"function"`
}

type wireToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireTool struct {
	Type     string       `json:"type"`
	Function wireToolSpec `json:"function"`
}

type wireToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type wireRequest struct {
	Model         string        `json:"model"`
	Messages      []wireMessage `json:"messages"`
	Tools         []wireTool    `json:"tools,omitempty"`
	Stream        bool          `json:"stream"`
	StreamOptions *streamOpts   `json:"stream_options,omitempty"`
	MaxTokens     int           `json:"max_tokens,omitempty"`
	Temperature   float64       `json:"temperature,omitempty"`
}

type streamOpts struct {
	IncludeUsage bool `json:"include_usage"`
}

// Stream sends the request and returns a streaming response.
func (p *OpenAI) Stream(ctx context.Context, req Request) (Stream, error) {
	body, err := p.buildBody(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("provider: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, &NetworkError{Err: fmt.Errorf("provider: request failed: %w", err)}
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		msg := readErrorMessage(resp.Body)
		msg += currentAuthProxyHint(resp.StatusCode)
		kind := KindOther
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			kind = KindAuth
		case http.StatusTooManyRequests:
			kind = KindRateLimit
		}
		return nil, &APIError{Kind: kind, StatusCode: resp.StatusCode, Message: msg}
	}
	return newOpenAIStream(resp.Body), nil
}

func (p *OpenAI) buildBody(req Request) ([]byte, error) {
	msgs := make([]wireMessage, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, wireMessage{Role: string(RoleSystem), Content: req.System})
	}
	for i, m := range req.Messages {
		wm := wireMessage{Role: string(m.Role), Content: m.Text}
		switch m.Role {
		case RoleAssistant:
			for _, tc := range m.ToolCalls {
				args := tc.Arguments
				if args == "" {
					args = "{}"
				}
				wm.ToolCalls = append(wm.ToolCalls, wireToolCall{
					ID:       tc.ID,
					Type:     "function",
					Function: wireToolFunction{Name: tc.Name, Arguments: args},
				})
			}
		case RoleTool:
			if m.ToolResult == nil {
				return nil, fmt.Errorf("provider: message %d has role tool but no tool result", i)
			}
			wm.ToolCallID = m.ToolResult.CallID
			wm.Name = m.ToolResult.Name
			wm.Content = m.ToolResult.Content
		}
		msgs = append(msgs, wm)
	}

	var tools []wireTool
	for _, t := range req.Tools {
		params := t.Parameters
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		if !json.Valid(params) {
			return nil, fmt.Errorf("provider: tool %q has invalid JSON Schema", t.Name)
		}
		tools = append(tools, wireTool{
			Type:     "function",
			Function: wireToolSpec{Name: t.Name, Description: t.Description, Parameters: params},
		})
	}

	wire := wireRequest{
		Model:         req.Model,
		Messages:      msgs,
		Tools:         tools,
		Stream:        true,
		StreamOptions: &streamOpts{IncludeUsage: true},
		MaxTokens:     req.MaxTokens,
		Temperature:   req.Temperature,
	}
	return json.Marshal(wire)
}

// readErrorMessage extracts a provider error message without any request
// headers or keys.
func readErrorMessage(r io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(r, maxErrorBody))
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return "empty error response"
	}
	var parsed struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &parsed) == nil {
		if parsed.Error != nil && parsed.Error.Message != "" {
			return truncateText(parsed.Error.Message, 500)
		}
		if parsed.Message != "" {
			return truncateText(parsed.Message, 500)
		}
	}
	return truncateText(strings.TrimSpace(string(data)), 500)
}

func truncateText(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

// wireChunk is one SSE data payload from the streaming endpoint.
type wireChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// openAIStream parses SSE chunks lazily so text reaches the caller as soon as
// each network event arrives.
type openAIStream struct {
	body   io.ReadCloser
	reader *bufio.Reader
	queue  []Event
	closed bool
	done   bool
}

func newOpenAIStream(body io.ReadCloser) *openAIStream {
	return &openAIStream{body: body, reader: bufio.NewReaderSize(body, 32<<10)}
}

// Next returns the next event or io.EOF.
func (s *openAIStream) Next(ctx context.Context) (Event, error) {
	if s.closed {
		return Event{}, ErrStreamClosed
	}
	for {
		if err := ctx.Err(); err != nil {
			return Event{}, err
		}
		if len(s.queue) > 0 {
			ev := s.queue[0]
			s.queue = s.queue[1:]
			return ev, nil
		}
		if s.done {
			return Event{}, io.EOF
		}
		data, err := s.readEvent(ctx)
		if errors.Is(err, io.EOF) {
			s.done = true
			return Event{}, io.EOF
		}
		if err != nil {
			return Event{}, err
		}
		if err := s.handleData(data); err != nil {
			return Event{}, err
		}
	}
}

// readEvent reads one SSE event and returns its joined data lines. Comments
// and blank keep-alives are skipped.
func (s *openAIStream) readEvent(ctx context.Context) (string, error) {
	var data []string
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line, err := s.reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", &NetworkError{Err: fmt.Errorf("provider: read stream: %w", err)}
		}
		trimmed := strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(trimmed, "data:"):
			value := strings.TrimPrefix(trimmed, "data:")
			value = strings.TrimPrefix(value, " ")
			data = append(data, value)
		case trimmed == "":
			if len(data) > 0 {
				return strings.Join(data, "\n"), nil
			}
		default:
			// Comments (:), event:, id:, retry:, and unknown fields; ignore.
		}
		if errors.Is(err, io.EOF) {
			if len(data) > 0 {
				return strings.Join(data, "\n"), nil
			}
			return "", io.EOF
		}
	}
}

func (s *openAIStream) handleData(data string) error {
	if strings.TrimSpace(data) == "" {
		return nil
	}
	if strings.TrimSpace(data) == "[DONE]" {
		s.done = true
		return nil
	}
	var chunk wireChunk
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return &APIError{Kind: KindOther, Message: "malformed stream chunk from provider"}
	}
	if chunk.Error != nil && chunk.Error.Message != "" {
		return &APIError{Kind: KindOther, Message: truncateText(chunk.Error.Message, 500)}
	}
	for _, choice := range chunk.Choices {
		if choice.Delta.Content != "" {
			s.queue = append(s.queue, Event{Type: EventTextDelta, Text: choice.Delta.Content})
		}
		for _, tc := range choice.Delta.ToolCalls {
			s.queue = append(s.queue, Event{
				Type: EventToolCallDelta,
				ToolCall: ToolCallDelta{
					Index:     tc.Index,
					ID:        tc.ID,
					Name:      tc.Function.Name,
					Arguments: tc.Function.Arguments,
				},
			})
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			s.queue = append(s.queue, Event{Type: EventFinish, FinishReason: *choice.FinishReason})
		}
	}
	if chunk.Usage != nil {
		s.queue = append(s.queue, Event{
			Type:  EventUsage,
			Usage: Usage{InputTokens: chunk.Usage.PromptTokens, OutputTokens: chunk.Usage.CompletionTokens},
		})
	}
	return nil
}

// Close closes the response body. It is safe to call more than once.
func (s *openAIStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.body.Close()
}
