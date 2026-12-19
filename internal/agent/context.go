package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/khademdev/yarkar/internal/provider"
)

const (
	// DefaultContextWindow is the model context window in tokens used when
	// Agent.ContextWindow is zero.
	DefaultContextWindow = 128000
	// ContextSummarizePercent is the share of the context window at which
	// older turns are summarized.
	ContextSummarizePercent = 70
	// summaryPrefix starts the user message that carries the summary, so a
	// summary can be detected when scanning for the latest user message.
	summaryPrefix = "Summary of earlier conversation:\n"
	// summaryReserveTokens keeps room for the summary text when choosing how
	// many recent messages to keep.
	summaryReserveTokens = 256
)

// summarySystemPrompt is the system prompt for the summarization call. It is
// separate from the coding agent prompt and never calls tools.
const summarySystemPrompt = `You summarize the earlier part of a conversation between a user and a coding agent.
Write a short, factual summary that keeps:
- the user's goals, decisions, and constraints
- file paths, command names, code identifiers, and error messages
- what tool calls did and their results
Keep code, paths, commands, and identifiers exactly as written. Do not add facts that are not in the transcript.
Reply with only the summary text, in the same language as the conversation.
`

// isContextOverflow reports whether err is a provider error caused by the
// request exceeding the model context window.
func isContextOverflow(err error) bool {
	var apiErr *provider.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	msg := strings.ToLower(apiErr.Message)
	for _, needle := range []string{
		"maximum context length",
		"context length exceeded",
		"context_length_exceeded",
		"too many tokens",
		"prompt is too long",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func isSummaryMessage(m provider.Message) bool {
	return m.Role == provider.RoleUser && strings.HasPrefix(m.Text, summaryPrefix)
}

// estimateBaseTokens counts the tokens of the system prompt and tool schemas.
func estimateBaseTokens(system string, schemas []provider.ToolSchema) int {
	total := estimateTokens(system)
	for _, t := range schemas {
		total += estimateTokens(t.Name) + estimateTokens(t.Description) + estimateTokens(string(t.Parameters))
	}
	return total
}

func estimateMessageTokens(m provider.Message) int {
	total := 4 + estimateTokens(m.Text)
	for _, tc := range m.ToolCalls {
		total += estimateTokens(tc.Name) + estimateTokens(tc.Arguments)
	}
	if m.ToolResult != nil {
		total += estimateTokens(m.ToolResult.Name) + estimateTokens(m.ToolResult.Content)
	}
	return total
}

func estimateMessagesTokens(msgs []provider.Message) int {
	total := 0
	for _, m := range msgs {
		total += estimateMessageTokens(m)
	}
	return total
}

// lastUserIndex returns the index of the latest user message that is not a
// summary, or -1 when there is none.
func lastUserIndex(messages []provider.Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == provider.RoleUser && !isSummaryMessage(messages[i]) {
			return i
		}
	}
	return -1
}

// planSummarySplit chooses how many leading messages to summarize so the
// recent suffix fits the budget. It never splits a tool call from its tool
// results (the suffix never starts with a tool message) and never summarizes
// the latest user message, so the current turn stays intact. It returns 0
// when there are no older messages to summarize.
func planSummarySplit(messages []provider.Message, baseTokens, threshold int) int {
	lastUser := lastUserIndex(messages)
	if lastUser <= 0 {
		return 0
	}
	reserve := estimateTokens(summaryPrefix) + summaryReserveTokens
	limit := threshold - baseTokens - reserve
	n := len(messages)
	suffix := make([]int, n+1)
	for i := n - 1; i >= 0; i-- {
		suffix[i] = suffix[i+1] + estimateMessageTokens(messages[i])
	}
	for split := 1; split <= lastUser; split++ {
		if messages[split].Role == provider.RoleTool {
			continue
		}
		if suffix[split] <= limit {
			return split
		}
	}
	// Even the current turn is over budget; keep it and summarize everything
	// before the latest user message.
	return lastUser
}

// renderTranscript formats older messages for the summarization call. Text is
// copied verbatim, so code blocks and Persian text are not altered.
func renderTranscript(msgs []provider.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		switch m.Role {
		case provider.RoleUser:
			b.WriteString("User:\n")
			b.WriteString(m.Text)
			b.WriteString("\n\n")
		case provider.RoleAssistant:
			if strings.TrimSpace(m.Text) != "" {
				b.WriteString("Assistant:\n")
				b.WriteString(m.Text)
				b.WriteString("\n\n")
			}
			for _, c := range m.ToolCalls {
				b.WriteString("Assistant tool call: ")
				b.WriteString(c.Name)
				b.WriteString(" ")
				b.WriteString(c.Arguments)
				b.WriteString("\n\n")
			}
		case provider.RoleTool:
			if m.ToolResult != nil {
				status := "ok"
				if m.ToolResult.IsError {
					status = "error"
				}
				b.WriteString("Tool result (")
				b.WriteString(m.ToolResult.Name)
				b.WriteString(", ")
				b.WriteString(status)
				b.WriteString("):\n")
				b.WriteString(m.ToolResult.Content)
				b.WriteString("\n\n")
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// prepareMessages replaces older turns with one summary message when the
// estimated request tokens exceed threshold, or when force is true. The
// summary message is a user message at the start; the system prompt, tool
// schemas, and recent messages are left intact.
func (a *Agent) prepareMessages(ctx context.Context, messages []provider.Message, baseTokens, window int, force bool) (out []provider.Message, usage provider.Usage, gotUsage bool, changed bool, err error) {
	threshold := window * ContextSummarizePercent / 100
	split := 0
	if force {
		if idx := lastUserIndex(messages); idx > 0 {
			split = idx
		}
	} else if baseTokens+estimateMessagesTokens(messages) > threshold {
		split = planSummarySplit(messages, baseTokens, threshold)
	}
	if split <= 0 {
		return messages, provider.Usage{}, false, false, nil
	}
	summary, su, got, err := a.summarizeMessages(ctx, messages[:split])
	if err != nil {
		return nil, provider.Usage{}, false, false, fmt.Errorf("agent: summarize history: %w", err)
	}
	next := make([]provider.Message, 0, 1+len(messages)-split)
	next = append(next, provider.Message{Role: provider.RoleUser, Text: summaryPrefix + summary})
	next = append(next, messages[split:]...)
	return next, su, got, true, nil
}

// summarizeMessages asks the model for a summary of msgs. It does not run any
// tools and does not normalize the transcript or the summary text.
func (a *Agent) summarizeMessages(ctx context.Context, msgs []provider.Message) (string, provider.Usage, bool, error) {
	req := provider.Request{
		Model:  a.Model,
		System: summarySystemPrompt,
		Messages: []provider.Message{{
			Role: provider.RoleUser,
			Text: renderTranscript(msgs),
		}},
	}
	stream, err := a.Provider.Stream(ctx, req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", provider.Usage{}, false, cerr
		}
		return "", provider.Usage{}, false, err
	}
	text, _, usage, _, err := provider.ReadAll(ctx, stream)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", provider.Usage{}, false, cerr
		}
		return "", provider.Usage{}, false, err
	}
	summary := strings.TrimSpace(text)
	if summary == "" {
		return "", provider.Usage{}, false, errors.New("summary response was empty")
	}
	gotUsage := usage.InputTokens > 0 || usage.OutputTokens > 0
	if !gotUsage {
		usage = provider.Usage{
			InputTokens:  estimateRequestTokens(req),
			OutputTokens: estimateTokens(summary),
		}
	}
	return summary, usage, gotUsage, nil
}
