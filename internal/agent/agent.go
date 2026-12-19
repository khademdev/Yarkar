// Package agent runs the agent loop: it streams one model completion, runs
// requested tool calls after the required approval, feeds results back, and
// repeats until the model returns a final answer.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/tools"
)

// DefaultMaxSteps bounds how many provider calls one run may make.
const DefaultMaxSteps = 16

// Retry defaults for transient provider errors.
const (
	// DefaultMaxRetries is the number of retries after a transient provider
	// error when Agent.MaxRetries is zero.
	DefaultMaxRetries = 3
	// DefaultRetryBaseDelay is the first backoff delay when
	// Agent.RetryBaseDelay is zero. Each retry doubles the delay.
	DefaultRetryBaseDelay = 250 * time.Millisecond
	// maxRetryDelay caps the exponential backoff delay.
	maxRetryDelay = 4 * time.Second
)

// Tool result status values reported in ToolResultEvent.
const (
	ToolStatusOK     = "ok"
	ToolStatusError  = "error"
	ToolStatusDenied = "denied"
)

// ApprovalRequest describes a tool call that needs the user's permission.
type ApprovalRequest struct {
	CallID      string
	Tool        string
	Permission  tools.PermissionClass
	Summary     string
	PreviewKind string // "diff", "path", or "command"
	Preview     string
	// Reason explains why a call is dangerous (empty for other classes).
	Reason string
	// Target is the normalized target used for session-scoped grants: the
	// resolved project-root relative path for file tools, or the normalized
	// command for run_command.
	Target string
}

// Approver asks the user for permission and returns whether the call may run.
// It must return promptly when ctx is done.
type Approver func(ctx context.Context, req ApprovalRequest) (allow bool, err error)

// ToolResultEvent is the outcome of one tool call, after approval and
// execution (or denial).
type ToolResultEvent struct {
	CallID    string
	Name      string
	Status    string
	Output    string
	Diff      string
	Truncated bool
}

// Callbacks receive streamed progress. Nil callbacks are skipped.
type Callbacks struct {
	OnTextDelta         func(delta string)
	OnMessageCompleted  func(text, finishReason string)
	OnToolCall          func(call provider.ToolCall)
	OnApprovalRequested func(req ApprovalRequest)
	OnApprovalResolved  func(callID string, allow bool)
	OnToolResult        func(res ToolResultEvent)
	OnUsage             func(usage provider.Usage, estimated bool)
	// OnRetry is called before waiting to retry a transient provider error.
	// attempt is 1 for the first retry.
	OnRetry func(attempt int, err error)
}

// Result is the outcome of one successful run.
type Result struct {
	// Messages is the full conversation: the supplied history (if any),
	// followed by the user message and ending with the final assistant message.
	Messages       []provider.Message
	FinalText      string
	FinishReason   string
	Usage          provider.Usage
	EstimatedUsage bool
}

// Agent executes one run at a time. Configure it before calling Run; do not
// mutate it while a run is active.
type Agent struct {
	Provider     provider.Provider
	Model        string
	Registry     *tools.Registry
	ProjectRoot  string
	SystemPrompt string
	// Approve is required for write, execute, and dangerous tools. When it is
	// nil, those tools are denied.
	Approve   Approver
	Callbacks Callbacks
	// History is optional prior conversation (oldest first) sent before the
	// new user message. The agent does not mutate the slice.
	History []provider.Message
	// MaxSteps bounds provider calls per run. Zero means DefaultMaxSteps.
	MaxSteps int
	// CommandTimeout bounds one run_command call. Zero means the tool
	// default of 60 seconds.
	CommandTimeout time.Duration
	// ContextWindow is the model context window in tokens. Zero uses
	// DefaultContextWindow. When the request reaches 70% of the window,
	// older turns are summarized.
	ContextWindow int
	// MaxRetries bounds retries for transient provider errors (429, 5xx,
	// 408, and network failures). Zero means DefaultMaxRetries; a negative
	// value disables retries.
	MaxRetries int
	// RetryBaseDelay is the first backoff delay for retries. Zero means
	// DefaultRetryBaseDelay. Each retry doubles the delay, capped at 4s.
	RetryBaseDelay time.Duration
}

// Run executes the loop for one user message. It returns ctx.Err() when the
// context is cancelled, and a provider error when the model call fails.
func (a *Agent) Run(ctx context.Context, userText string) (Result, error) {
	if a.Provider == nil {
		return Result{}, errors.New("agent: provider is not set")
	}
	registry := a.Registry
	if registry == nil {
		registry = tools.NewDefaultRegistry()
	}
	maxSteps := a.MaxSteps
	if maxSteps <= 0 {
		maxSteps = DefaultMaxSteps
	}
	env := tools.ToolEnv{ProjectRoot: a.ProjectRoot, CommandTimeout: a.CommandTimeout}
	schemas := toolSchemas(registry)
	window := a.ContextWindow
	if window <= 0 {
		window = DefaultContextWindow
	}
	baseTokens := estimateBaseTokens(a.SystemPrompt, schemas)

	messages := make([]provider.Message, 0, len(a.History)+1)
	messages = append(messages, a.History...)
	messages = append(messages, provider.Message{Role: provider.RoleUser, Text: userText})
	var totalUsage provider.Usage
	estimated := false
	overflowRetried := false

	for step := 0; step < maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		next, su, gotSU, changed, err := a.prepareMessages(ctx, messages, baseTokens, window, false)
		if err != nil {
			return Result{}, err
		}
		if changed {
			messages = next
			totalUsage.InputTokens += su.InputTokens
			totalUsage.OutputTokens += su.OutputTokens
			if !gotSU {
				estimated = true
			}
		}
		req := provider.Request{
			Model:    a.Model,
			System:   a.SystemPrompt,
			Messages: append([]provider.Message(nil), messages...),
			Tools:    schemas,
		}
		text, calls, usage, finish, gotUsage, err := a.streamOnce(ctx, req)
		if err != nil {
			// The provider rejected the request as too large. Summarize older
			// turns and retry once, even when the estimate was below threshold.
			if isContextOverflow(err) && !overflowRetried {
				next, su, gotSU, changed, serr := a.prepareMessages(ctx, messages, baseTokens, window, true)
				if serr != nil {
					return Result{}, serr
				}
				if changed {
					overflowRetried = true
					messages = next
					totalUsage.InputTokens += su.InputTokens
					totalUsage.OutputTokens += su.OutputTokens
					if !gotSU {
						estimated = true
					}
					step--
					continue
				}
			}
			return Result{}, err
		}

		if gotUsage {
			totalUsage.InputTokens += usage.InputTokens
			totalUsage.OutputTokens += usage.OutputTokens
		} else {
			estimated = true
			totalUsage.InputTokens += estimateRequestTokens(req)
			totalUsage.OutputTokens += estimateOutputTokens(text, calls)
		}

		if finish == "" {
			if len(calls) > 0 {
				finish = provider.FinishToolCalls
			} else {
				finish = provider.FinishStop
			}
		}

		messages = append(messages, provider.Message{
			Role:      provider.RoleAssistant,
			Text:      text,
			ToolCalls: calls,
		})
		if cb := a.Callbacks.OnMessageCompleted; cb != nil {
			cb(text, finish)
		}

		if len(calls) == 0 {
			if cb := a.Callbacks.OnUsage; cb != nil {
				cb(totalUsage, estimated)
			}
			// A model that claims it finished with tool calls but sent none is
			// a provider/model anomaly; fail clearly instead of ending silently.
			if finish == provider.FinishToolCalls {
				return Result{}, fmt.Errorf("agent: model finished with %q but returned no tool calls", finish)
			}
			return Result{
				Messages:       messages,
				FinalText:      text,
				FinishReason:   finish,
				Usage:          totalUsage,
				EstimatedUsage: estimated,
			}, nil
		}

		for _, call := range calls {
			msg, err := a.runTool(ctx, call, env)
			if err != nil {
				return Result{}, err
			}
			messages = append(messages, msg)
		}
	}

	// Emit usage before failing so clients see the tokens already spent.
	if cb := a.Callbacks.OnUsage; cb != nil {
		cb(totalUsage, estimated)
	}
	return Result{}, fmt.Errorf("agent: reached the maximum of %d tool steps without a final answer; raise max_steps or simplify the task", maxSteps)
}

// streamOnce performs one provider call and collects the full assistant turn.
// Transient errors are retried with bounded exponential backoff, but only
// while no streamed text has been delivered to callbacks, so a retry never
// duplicates output. Auth and validation errors are never retried.
func (a *Agent) streamOnce(ctx context.Context, req provider.Request) (string, []provider.ToolCall, provider.Usage, string, bool, error) {
	retries := a.MaxRetries
	if retries == 0 {
		retries = DefaultMaxRetries
	}
	if retries < 0 {
		retries = 0
	}
	base := a.RetryBaseDelay
	if base <= 0 {
		base = DefaultRetryBaseDelay
	}
	for attempt := 0; ; attempt++ {
		text, calls, usage, finish, gotUsage, emitted, err := a.streamOnceAttempt(ctx, req)
		if err == nil {
			return text, calls, usage, finish, gotUsage, nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return "", nil, provider.Usage{}, "", false, cerr
		}
		if emitted || attempt >= retries || !isRetryableProviderError(err) {
			return "", nil, provider.Usage{}, "", false, err
		}
		if cb := a.Callbacks.OnRetry; cb != nil {
			cb(attempt+1, err)
		}
		timer := time.NewTimer(retryDelay(base, attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", nil, provider.Usage{}, "", false, ctx.Err()
		case <-timer.C:
		}
	}
}

// streamOnceAttempt performs one provider stream attempt. emitted reports
// whether any text delta was delivered to callbacks before an error.
func (a *Agent) streamOnceAttempt(ctx context.Context, req provider.Request) (text string, calls []provider.ToolCall, usage provider.Usage, finish string, gotUsage, emitted bool, err error) {
	stream, err := a.Provider.Stream(ctx, req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", nil, provider.Usage{}, "", false, false, cerr
		}
		return "", nil, provider.Usage{}, "", false, false, err
	}
	defer func() {
		if cerr := stream.Close(); cerr != nil && err == nil && !errors.Is(cerr, provider.ErrStreamClosed) {
			err = fmt.Errorf("agent: close stream: %w", cerr)
		}
	}()

	byIndex := make(map[int]*callAccumulator)
	var order []int
	for {
		ev, nerr := stream.Next(ctx)
		if errors.Is(nerr, io.EOF) {
			break
		}
		if nerr != nil {
			if cerr := ctx.Err(); cerr != nil {
				return "", nil, provider.Usage{}, "", false, emitted, cerr
			}
			return "", nil, provider.Usage{}, "", false, emitted, fmt.Errorf("agent: stream: %w", nerr)
		}
		switch ev.Type {
		case provider.EventTextDelta:
			text += ev.Text
			emitted = true
			if cb := a.Callbacks.OnTextDelta; cb != nil {
				cb(ev.Text)
			}
		case provider.EventToolCallDelta:
			d := ev.ToolCall
			acc := byIndex[d.Index]
			if acc == nil {
				acc = &callAccumulator{}
				byIndex[d.Index] = acc
				order = append(order, d.Index)
			}
			if d.ID != "" {
				acc.id = d.ID
			}
			if d.Name != "" {
				acc.name = d.Name
			}
			acc.args.WriteString(d.Arguments)
		case provider.EventUsage:
			usage = ev.Usage
			gotUsage = true
		case provider.EventFinish:
			if ev.FinishReason != "" {
				finish = ev.FinishReason
			}
		}
	}

	sort.Ints(order)
	calls = make([]provider.ToolCall, 0, len(order))
	for _, idx := range order {
		acc := byIndex[idx]
		args := strings.TrimSpace(acc.args.String())
		if args == "" {
			args = "{}"
		}
		calls = append(calls, provider.ToolCall{ID: acc.id, Name: acc.name, Arguments: args})
	}
	return text, calls, usage, finish, gotUsage, emitted, nil
}

// isRetryableProviderError reports whether err is a transient provider error:
// rate limits, 408/5xx responses, and transport failures. Auth, validation,
// context overflow, and unknown errors are not retried.
func isRetryableProviderError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *provider.APIError
	if errors.As(err, &apiErr) {
		if apiErr.Kind == provider.KindRateLimit {
			return true
		}
		switch {
		case apiErr.StatusCode == 408, apiErr.StatusCode == 429, apiErr.StatusCode >= 500:
			return true
		}
		return false
	}
	var netErr *provider.NetworkError
	return errors.As(err, &netErr)
}

// retryDelay returns the backoff delay for the given zero-based retry index.
func retryDelay(base time.Duration, attempt int) time.Duration {
	d := base
	for i := 0; i < attempt; i++ {
		d *= 2
		if d >= maxRetryDelay || d <= 0 {
			return maxRetryDelay
		}
	}
	if d > maxRetryDelay {
		return maxRetryDelay
	}
	return d
}

type callAccumulator struct {
	id   string
	name string
	args strings.Builder
}

// runTool executes one tool call with permission checks and returns the tool
// message to add to the conversation. An error return aborts the run (for
// example cancellation or an approval callback failure); tool failures are
// returned to the model as structured tool messages instead.
func (a *Agent) runTool(ctx context.Context, call provider.ToolCall, env tools.ToolEnv) (provider.Message, error) {
	if err := ctx.Err(); err != nil {
		return provider.Message{}, err
	}
	if cb := a.Callbacks.OnToolCall; cb != nil {
		cb(call)
	}
	toolMsg := func(content string, isErr bool) provider.Message {
		return provider.Message{
			Role: provider.RoleTool,
			ToolResult: &provider.ToolResult{
				CallID:  call.ID,
				Name:    call.Name,
				Content: content,
				IsError: isErr,
			},
		}
	}
	fail := func(status, msg string) provider.Message {
		content := encodeToolError(msg, nil)
		a.emitToolResult(ToolResultEvent{CallID: call.ID, Name: call.Name, Status: status, Output: content})
		return toolMsg(content, true)
	}

	registry := a.Registry
	if registry == nil {
		registry = tools.NewDefaultRegistry()
	}
	tool, ok := registry.Get(call.Name)
	if !ok {
		content := encodeToolError(
			fmt.Sprintf("unknown tool %q", call.Name),
			map[string]any{"available_tools": registry.Names()},
		)
		a.emitToolResult(ToolResultEvent{CallID: call.ID, Name: call.Name, Status: ToolStatusError, Output: content})
		return toolMsg(content, true), nil
	}

	args := json.RawMessage(call.Arguments)
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if !json.Valid(args) {
		return fail(ToolStatusError, fmt.Sprintf("arguments for tool %q are not valid JSON; send a JSON object", tool.Name())), nil
	}

	previewKind := "path"
	preview := pathPreview(args)
	if p, ok := tool.(tools.Previewer); ok {
		kind, text, perr := p.Preview(ctx, args, env)
		if perr != nil {
			if cerr := ctx.Err(); cerr != nil {
				return provider.Message{}, cerr
			}
			return fail(ToolStatusError, perr.Error()), nil
		}
		previewKind, preview = kind, text
	}

	permission := tool.Permission()
	reason := ""
	if c, ok := tool.(tools.Classifier); ok {
		if cls, r := c.Classify(args, env); cls != "" {
			permission = cls
			reason = r
		}
	}
	if permission != tools.PermRead {
		summary := approvalSummary(tool.Name(), args)
		if reason != "" {
			summary += " - " + reason
		}
		target := ""
		if k, ok := tool.(tools.ApprovalKeyer); ok {
			target = k.ApprovalKey(args, env)
		}
		if target == "" {
			target = compactArgs(args)
		}
		req := ApprovalRequest{
			CallID:      call.ID,
			Tool:        tool.Name(),
			Permission:  permission,
			Summary:     summary,
			PreviewKind: previewKind,
			Preview:     preview,
			Reason:      reason,
			Target:      target,
		}
		if cb := a.Callbacks.OnApprovalRequested; cb != nil {
			cb(req)
		}
		allow := false
		if a.Approve != nil {
			var aerr error
			allow, aerr = a.Approve(ctx, req)
			if aerr != nil {
				if cerr := ctx.Err(); cerr != nil {
					return provider.Message{}, cerr
				}
				return provider.Message{}, fmt.Errorf("agent: approval for %s: %w", tool.Name(), aerr)
			}
		}
		if cb := a.Callbacks.OnApprovalResolved; cb != nil {
			cb(call.ID, allow)
		}
		if !allow {
			content := encodeToolError(
				fmt.Sprintf("permission denied for tool %q; the user did not allow this action", tool.Name()),
				map[string]any{"hint": "Do not retry the same action. Ask the user what they want instead."},
			)
			a.emitToolResult(ToolResultEvent{CallID: call.ID, Name: tool.Name(), Status: ToolStatusDenied, Output: content})
			return toolMsg(content, true), nil
		}
	}

	if err := ctx.Err(); err != nil {
		return provider.Message{}, err
	}
	result, err := tool.Execute(ctx, args, env)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return provider.Message{}, cerr
		}
		return fail(ToolStatusError, err.Error()), nil
	}

	a.emitToolResult(ToolResultEvent{
		CallID:    call.ID,
		Name:      tool.Name(),
		Status:    ToolStatusOK,
		Output:    result.Output,
		Diff:      result.Diff,
		Truncated: result.Truncated,
	})
	return toolMsg(result.Output, false), nil
}

func (a *Agent) emitToolResult(ev ToolResultEvent) {
	if cb := a.Callbacks.OnToolResult; cb != nil {
		cb(ev)
	}
}

func toolSchemas(registry *tools.Registry) []provider.ToolSchema {
	list := registry.List()
	out := make([]provider.ToolSchema, 0, len(list))
	for _, t := range list {
		out = append(out, provider.ToolSchema{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  t.Schema(),
		})
	}
	return out
}

// encodeToolError returns a JSON object the model can read and act on.
func encodeToolError(msg string, extra map[string]any) string {
	m := make(map[string]any, len(extra)+1)
	m["error"] = msg
	for k, v := range extra {
		m[k] = v
	}
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, msg)
	}
	return string(b)
}

// pathPreview extracts the path argument for a preview when a tool has no
// Previewer.
func pathPreview(args json.RawMessage) string {
	var v struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &v); err == nil {
		return v.Path
	}
	return ""
}

// compactArgs returns the tool arguments as compact JSON, used as the
// session-approval target when a tool has no ApprovalKeyer.
func compactArgs(args json.RawMessage) string {
	var b bytes.Buffer
	if err := json.Compact(&b, args); err != nil {
		return strings.TrimSpace(string(args))
	}
	return b.String()
}

// approvalSummary builds a short human-readable line for the approval prompt.
func approvalSummary(toolName string, args json.RawMessage) string {
	if toolName == "run_command" {
		var v struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(args, &v); err != nil || strings.TrimSpace(v.Command) == "" {
			return toolName
		}
		return "Run " + strings.TrimSpace(v.Command)
	}
	path := pathPreview(args)
	if path == "" {
		return toolName
	}
	switch toolName {
	case "edit_file":
		return "Edit " + path
	default:
		return toolName + " " + path
	}
}

// estimateRequestTokens approximates input tokens for a request. ASCII text
// uses about four characters per token; non-ASCII text (for example Persian)
// counts as one token per character.
func estimateRequestTokens(req provider.Request) int {
	total := estimateTokens(req.System)
	for _, m := range req.Messages {
		total += 4
		total += estimateTokens(m.Text)
		for _, tc := range m.ToolCalls {
			total += estimateTokens(tc.Name) + estimateTokens(tc.Arguments)
		}
		if m.ToolResult != nil {
			total += estimateTokens(m.ToolResult.Name) + estimateTokens(m.ToolResult.Content)
		}
	}
	for _, t := range req.Tools {
		total += estimateTokens(t.Name) + estimateTokens(t.Description) + estimateTokens(string(t.Parameters))
	}
	if total == 0 {
		total = 1
	}
	return total
}

func estimateOutputTokens(text string, calls []provider.ToolCall) int {
	total := estimateTokens(text)
	for _, c := range calls {
		total += estimateTokens(c.Name) + estimateTokens(c.Arguments)
	}
	if total == 0 {
		total = 1
	}
	return total
}

func estimateTokens(s string) int {
	if s == "" {
		return 0
	}
	ascii, nonASCII := 0, 0
	for _, r := range s {
		if r < utf8.RuneSelf {
			ascii++
		} else {
			nonASCII++
		}
	}
	n := ascii/4 + nonASCII
	if n == 0 {
		n = 1
	}
	return n
}
