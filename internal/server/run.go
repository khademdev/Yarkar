package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/khademdev/yarkar/internal/agent"
	"github.com/khademdev/yarkar/internal/i18n"
	"github.com/khademdev/yarkar/internal/provider"
)

// activeRun is one in-flight agent run for a session. Its context is derived
// from the server context so shutdown cancels every run.
type activeRun struct {
	id        string
	sessionID string
	ctx       context.Context
	cancel    context.CancelFunc
}

// handleStartRun implements POST /v1/sessions/{session_id}/messages.
func (s *Server) handleStartRun(w http.ResponseWriter, r *http.Request, sessionID string) {
	if _, err := s.store.Get(sessionID); err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	trimmed := strings.TrimSpace(req.Text)
	if trimmed == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "text must be non-empty")
		return
	}
	if s.provider == nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "provider is not configured")
		return
	}
	text := i18n.Normalize(trimmed)

	runID := newID("run_")
	userMsgID := newID("msg_")
	assistantMsgID := newID("msg_")
	runCtx, cancel := context.WithCancel(s.ctx)
	run := &activeRun{
		id:        runID,
		sessionID: sessionID,
		ctx:       runCtx,
		cancel:    cancel,
	}

	s.runsMu.Lock()
	if s.runs[sessionID] != nil {
		s.runsMu.Unlock()
		cancel()
		writeError(w, http.StatusConflict, "session_busy", "a run is already active in this session")
		return
	}
	s.runs[sessionID] = run
	s.runsMu.Unlock()

	unregister := func() {
		s.runsMu.Lock()
		if s.runs[sessionID] == run {
			delete(s.runs, sessionID)
		}
		s.runsMu.Unlock()
		cancel()
	}

	// Read prior history after the run is registered and before storing the
	// new user.message, so the current message is not duplicated and no other
	// run can add events to this session in between.
	priorEvents, err := s.store.Events(sessionID, 0)
	if err != nil {
		unregister()
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to read session history")
		return
	}
	history := providerHistory(priorEvents)

	if _, err := s.appendEvent(sessionID, "user.message", map[string]any{
		"message_id": userMsgID,
		"text":       text,
	}); err != nil {
		unregister()
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to store user message")
		return
	}

	s.runWG.Add(1)
	go s.executeRun(run, assistantMsgID, text, history)

	writeJSON(w, http.StatusAccepted, struct {
		RunID     string `json:"run_id"`
		MessageID string `json:"message_id"`
	}{RunID: runID, MessageID: userMsgID})
}

// executeRun drives the agent loop for one run and stores every protocol
// event in order. It always ends with exactly one terminal event.
func (s *Server) executeRun(run *activeRun, assistantMsgID, userText string, history []provider.Message) {
	defer s.runWG.Done()
	defer run.cancel()

	assistantID := assistantMsgID
	s.appendEvent(run.sessionID, "run.started", map[string]any{
		"run_id":               run.id,
		"assistant_message_id": assistantMsgID,
	})
	var agentErr error

	ensureAssistantID := func() string {
		if assistantID == "" {
			assistantID = newID("msg_")
		}
		return assistantID
	}

	a := &agent.Agent{
		Provider:       s.provider,
		Model:          s.model,
		Registry:       s.registry,
		ProjectRoot:    s.projectRoot,
		SystemPrompt:   s.systemPrompt,
		History:        history,
		MaxSteps:       s.maxSteps,
		CommandTimeout: s.commandTimeout,
		ContextWindow:  s.contextWindow,
		Approve: func(ctx context.Context, req agent.ApprovalRequest) (bool, error) {
			return s.requestApproval(run, ctx, req)
		},
		Callbacks: agent.Callbacks{
			OnTextDelta: func(delta string) {
				s.appendEvent(run.sessionID, "message.delta", map[string]any{
					"run_id":     run.id,
					"message_id": ensureAssistantID(),
					"delta":      delta,
				})
			},
			OnMessageCompleted: func(_, finishReason string) {
				s.appendEvent(run.sessionID, "message.completed", map[string]any{
					"run_id":        run.id,
					"message_id":    ensureAssistantID(),
					"finish_reason": finishReason,
				})
				// The next provider step is a new assistant message.
				assistantID = ""
			},
			OnToolCall: func(call provider.ToolCall) {
				s.appendEvent(run.sessionID, "tool.call", map[string]any{
					"run_id":    run.id,
					"call_id":   call.ID,
					"name":      call.Name,
					"arguments": parseArgumentsObject(call.Arguments),
				})
			},
			OnToolResult: func(res agent.ToolResultEvent) {
				var diff any
				if res.Diff != "" {
					diff = res.Diff
				}
				s.appendEvent(run.sessionID, "tool.result", map[string]any{
					"run_id":    run.id,
					"call_id":   res.CallID,
					"name":      res.Name,
					"status":    res.Status,
					"output":    res.Output,
					"truncated": res.Truncated,
					"diff":      diff,
				})
			},
			OnUsage: func(usage provider.Usage, estimated bool) {
				s.appendEvent(run.sessionID, "usage", map[string]any{
					"run_id":        run.id,
					"input_tokens":  usage.InputTokens,
					"output_tokens": usage.OutputTokens,
					"estimated":     estimated,
					"cost_usd":      nil,
				})
			},
		},
	}

	res, agentErr := a.Run(run.ctx, userText)

	if run.ctx.Err() != nil {
		s.finishRun(run, "run.cancelled", map[string]any{
			"run_id": run.id,
		})
		return
	}
	if agentErr != nil {
		s.finishRun(run, "run.failed", map[string]any{
			"run_id": run.id,
			"error":  runErrorObject(agentErr),
		})
		return
	}
	// Report the model's actual final finish reason so truncation (for example
	// "length") is visible to clients instead of being reported as "stop".
	finishReason := res.FinishReason
	if finishReason == "" {
		finishReason = provider.FinishStop
	}
	s.finishRun(run, "run.completed", map[string]any{
		"run_id":        run.id,
		"finish_reason": finishReason,
	})
}

// finishRun removes the run from the active map and persists the terminal
// event while holding the runs lock, so a new run cannot store events before
// this run's terminal event. The broadcast happens after unlocking.
func (s *Server) finishRun(run *activeRun, eventType string, data any) {
	s.runsMu.Lock()
	if s.runs[run.sessionID] == run {
		delete(s.runs, run.sessionID)
	}
	ev, err := s.persistEvent(run.sessionID, eventType, data)
	s.runsMu.Unlock()
	if err == nil {
		s.hub.publish(run.sessionID, ev)
	}
}

// parseArgumentsObject returns the tool arguments as a JSON object for the
// tool.call event. Invalid JSON becomes an empty object; the agent still sees
// the original arguments and reports the validation error to the model.
func parseArgumentsObject(raw string) json.RawMessage {
	if strings.TrimSpace(raw) != "" {
		var v map[string]any
		if err := json.Unmarshal([]byte(raw), &v); err == nil && v != nil {
			b, err := json.Marshal(v)
			if err == nil {
				return b
			}
		}
	}
	return json.RawMessage(`{}`)
}

// runErrorObject maps a run error to the protocol error object without
// including secrets.
func runErrorObject(err error) map[string]any {
	code := "internal_error"
	switch provider.KindOf(err) {
	case provider.KindAuth:
		code = "provider_auth"
	case provider.KindRateLimit:
		code = "provider_rate_limit"
	default:
		var apiErr *provider.APIError
		var netErr *provider.NetworkError
		if errors.As(err, &apiErr) || errors.As(err, &netErr) {
			code = "provider_error"
		} else if errors.Is(err, context.DeadlineExceeded) {
			code = "provider_error"
		}
	}
	msg := err.Error()
	if strings.Contains(strings.ToLower(msg), "maximum context length") ||
		strings.Contains(strings.ToLower(msg), "context length exceeded") {
		code = "context_overflow"
	}
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	return map[string]any{"code": code, "message": msg}
}

// handleCancel implements POST /v1/sessions/{session_id}/cancel.
func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request, sessionID string) {
	if _, err := s.store.Get(sessionID); err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		RunID string `json:"run_id"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	s.runsMu.Lock()
	run := s.runs[sessionID]
	if run == nil {
		s.runsMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]bool{"cancelled": false})
		return
	}
	if req.RunID != "" && req.RunID != run.id {
		activeID := run.id
		s.runsMu.Unlock()
		writeErrorDetails(w, http.StatusConflict, "bad_request", "run_id does not match the active run", map[string]string{
			"active_run_id": activeID,
		})
		return
	}
	run.cancel()
	s.runsMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
}
