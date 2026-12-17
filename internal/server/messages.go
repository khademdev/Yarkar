package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/session"
)

// ContentPart is one part of a Message (docs/protocol.md section 4.3).
// Pointer fields are used where an empty string is still meaningful, so the
// JSON always includes "text" for text parts and "output" for tool results.
type ContentPart struct {
	Type      string          `json:"type"`
	Text      *string         `json:"text,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Status    string          `json:"status,omitempty"`
	Output    *string         `json:"output,omitempty"`
}

// Message is the protocol Message object rebuilt from stored events.
type Message struct {
	ID        string        `json:"id"`
	SessionID string        `json:"session_id"`
	RunID     string        `json:"run_id"`
	Role      string        `json:"role"`
	CreatedAt time.Time     `json:"created_at"`
	Content   []ContentPart `json:"content"`
}

// handleGetMessages implements GET /v1/sessions/{session_id}/messages.
func (s *Server) handleGetMessages(w http.ResponseWriter, r *http.Request, sessionID string) {
	if _, err := s.store.Get(sessionID); err != nil {
		writeStoreError(w, err)
		return
	}
	events, err := s.store.Events(sessionID, 0)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Messages []Message `json:"messages"`
	}{Messages: buildMessages(sessionID, events)})
}

// providerHistory rebuilds the model conversation from stored events: user
// texts, assistant texts and tool calls, and tool results (with IsError set
// for error and denied statuses). It shares reconstruction with GET /messages.
func providerHistory(events []session.Event) []provider.Message {
	msgs := buildMessages("", events)
	out := make([]provider.Message, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case "user":
			var text string
			for _, p := range m.Content {
				if p.Type == "text" && p.Text != nil {
					text += *p.Text
				}
			}
			out = append(out, provider.Message{Role: provider.RoleUser, Text: text})
		case "assistant":
			pm := provider.Message{Role: provider.RoleAssistant}
			for _, p := range m.Content {
				switch p.Type {
				case "text":
					if p.Text == nil {
						continue
					}
					if pm.Text != "" {
						pm.Text += "\n"
					}
					pm.Text += *p.Text
				case "tool_call":
					args := string(p.Arguments)
					if args == "" {
						args = "{}"
					}
					pm.ToolCalls = append(pm.ToolCalls, provider.ToolCall{
						ID:        p.CallID,
						Name:      p.Name,
						Arguments: args,
					})
				}
			}
			if pm.Text == "" && len(pm.ToolCalls) == 0 {
				continue
			}
			out = append(out, pm)
		case "tool":
			for _, p := range m.Content {
				if p.Type != "tool_result" {
					continue
				}
				content := ""
				if p.Output != nil {
					content = *p.Output
				}
				out = append(out, provider.Message{
					Role: provider.RoleTool,
					ToolResult: &provider.ToolResult{
						CallID:  p.CallID,
						Name:    p.Name,
						Content: content,
						IsError: p.Status != "ok",
					},
				})
			}
		}
	}
	return out
}

type runInfo struct {
	firstAssistantID string
	lastAssistantID  string
}

// buildMessages reconstructs user, assistant, and tool messages from the
// event stream. Events with unknown types or malformed data are ignored, so
// older clients can still read sessions that contain newer events.
func buildMessages(sessionID string, events []session.Event) []Message {
	out := make([]Message, 0)
	byID := make(map[string]int) // message id -> index in out
	runs := make(map[string]*runInfo)
	lastUserIdx := -1

	ensureAssistant := func(runID, messageID string, ts time.Time) int {
		if messageID == "" {
			return -1
		}
		if idx, ok := byID[messageID]; ok {
			return idx
		}
		out = append(out, Message{
			ID:        messageID,
			SessionID: sessionID,
			RunID:     runID,
			Role:      "assistant",
			CreatedAt: ts.UTC(),
			Content:   make([]ContentPart, 0),
		})
		byID[messageID] = len(out) - 1
		return len(out) - 1
	}

	for _, ev := range events {
		switch ev.Type {
		case "user.message":
			var data struct {
				MessageID string `json:"message_id"`
				Text      string `json:"text"`
			}
			if json.Unmarshal(ev.Data, &data) != nil || data.MessageID == "" {
				continue
			}
			text := data.Text
			out = append(out, Message{
				ID:        data.MessageID,
				SessionID: sessionID,
				Role:      "user",
				CreatedAt: ev.TS.UTC(),
				Content:   []ContentPart{{Type: "text", Text: &text}},
			})
			lastUserIdx = len(out) - 1

		case "run.started":
			var data struct {
				RunID              string `json:"run_id"`
				AssistantMessageID string `json:"assistant_message_id"`
			}
			if json.Unmarshal(ev.Data, &data) != nil || data.RunID == "" {
				continue
			}
			runs[data.RunID] = &runInfo{firstAssistantID: data.AssistantMessageID}
			if lastUserIdx >= 0 && out[lastUserIdx].RunID == "" {
				out[lastUserIdx].RunID = data.RunID
			}

		case "message.delta":
			var data struct {
				RunID     string `json:"run_id"`
				MessageID string `json:"message_id"`
				Delta     string `json:"delta"`
			}
			if json.Unmarshal(ev.Data, &data) != nil {
				continue
			}
			idx := ensureAssistant(data.RunID, data.MessageID, ev.TS)
			if idx < 0 {
				continue
			}
			info := runs[data.RunID]
			if info == nil {
				info = &runInfo{}
				runs[data.RunID] = info
			}
			info.lastAssistantID = data.MessageID
			content := out[idx].Content
			if n := len(content); n > 0 && content[n-1].Type == "text" && content[n-1].Text != nil {
				*content[n-1].Text += data.Delta
			} else {
				delta := data.Delta
				out[idx].Content = append(content, ContentPart{Type: "text", Text: &delta})
			}

		case "message.completed":
			var data struct {
				RunID     string `json:"run_id"`
				MessageID string `json:"message_id"`
			}
			if json.Unmarshal(ev.Data, &data) != nil {
				continue
			}
			if ensureAssistant(data.RunID, data.MessageID, ev.TS) < 0 {
				continue
			}
			info := runs[data.RunID]
			if info == nil {
				info = &runInfo{firstAssistantID: data.MessageID}
				runs[data.RunID] = info
			}
			info.lastAssistantID = data.MessageID

		case "tool.call":
			var data struct {
				RunID     string          `json:"run_id"`
				CallID    string          `json:"call_id"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(ev.Data, &data) != nil {
				continue
			}
			info := runs[data.RunID]
			targetID := ""
			if info != nil {
				targetID = info.lastAssistantID
				if targetID == "" {
					targetID = info.firstAssistantID
				}
			}
			if targetID == "" {
				targetID = fmt.Sprintf("msg_e%d", ev.Seq)
			}
			idx := ensureAssistant(data.RunID, targetID, ev.TS)
			if idx < 0 {
				continue
			}
			args := data.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			out[idx].Content = append(out[idx].Content, ContentPart{
				Type:      "tool_call",
				CallID:    data.CallID,
				Name:      data.Name,
				Arguments: args,
			})

		case "tool.result":
			var data struct {
				RunID  string `json:"run_id"`
				CallID string `json:"call_id"`
				Name   string `json:"name"`
				Status string `json:"status"`
				Output string `json:"output"`
			}
			if json.Unmarshal(ev.Data, &data) != nil {
				continue
			}
			msgID := "msg_" + data.CallID
			if data.CallID == "" {
				msgID = fmt.Sprintf("msg_e%d", ev.Seq)
			}
			output := data.Output
			out = append(out, Message{
				ID:        msgID,
				SessionID: sessionID,
				RunID:     data.RunID,
				Role:      "tool",
				CreatedAt: ev.TS.UTC(),
				Content: []ContentPart{{
					Type:   "tool_result",
					CallID: data.CallID,
					Name:   data.Name,
					Status: data.Status,
					Output: &output,
				}},
			})
		}
	}
	return out
}
