// Package tools defines the Tool interface, a dynamic registry, and the
// built-in tools: read_file, edit_file, write_file, list_dir, run_command,
// and search.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// PermissionClass tells the agent loop what approval a tool needs.
type PermissionClass string

// Permission classes.
const (
	PermRead      PermissionClass = "read"
	PermWrite     PermissionClass = "write"
	PermExecute   PermissionClass = "execute"
	PermDangerous PermissionClass = "dangerous"
)

// MaxOutputTokens is the approximate output cap for one tool result.
const MaxOutputTokens = 2000

// MaxOutputBytes approximates MaxOutputTokens in UTF-8 bytes. Persian text
// uses about two bytes per character, so this is deliberately conservative.
const MaxOutputBytes = 6000

// Result is the outcome of a successful tool execution.
type Result struct {
	Output    string
	Diff      string // unified diff, for edit_file
	Truncated bool
}

// ToolEnv gives a tool access to the project root and configured limits.
// Tools never see server, UI, or provider state.
type ToolEnv struct {
	ProjectRoot string
	// CommandTimeout is the maximum run time of one run_command call. Zero
	// means the default of 60 seconds.
	CommandTimeout time.Duration
}

// Tool is one callable tool. Adding a tool must not require changes to the
// agent loop.
type Tool interface {
	Name() string
	Description() string
	Schema() json.RawMessage // JSON Schema for the arguments object
	Permission() PermissionClass
	Execute(ctx context.Context, args json.RawMessage, env ToolEnv) (Result, error)
}

// Previewer is implemented by tools that can show a preview (for example a
// unified diff) before the user approves the call. Preview must not change
// files.
type Previewer interface {
	Preview(ctx context.Context, args json.RawMessage, env ToolEnv) (kind, text string, err error)
}

// Classifier is implemented by tools that can raise a call's permission class
// from the dangerous-pattern rules (for example a command or a protected
// path). It returns the effective class and, for dangerous calls, a reason.
type Classifier interface {
	Classify(args json.RawMessage, env ToolEnv) (class PermissionClass, reason string)
}

// ApprovalKeyer is implemented by tools that provide the normalized target
// used for session-scoped approvals, for example the resolved project-root
// relative path for file tools or the normalized command for run_command.
// An empty return falls back to the tool's raw arguments.
type ApprovalKeyer interface {
	ApprovalKey(args json.RawMessage, env ToolEnv) string
}

// Registry holds tools by name. It is safe for concurrent reads and is built
// at startup; Register exists so future plugin or MCP tools can be added
// without refactoring the agent loop.
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
	order []string
}

// NewRegistry returns a registry containing the given tools.
func NewRegistry(ts ...Tool) *Registry {
	r := &Registry{tools: make(map[string]Tool, len(ts))}
	for _, t := range ts {
		r.Register(t)
	}
	return r
}

// NewDefaultRegistry returns the built-in tool set.
func NewDefaultRegistry() *Registry {
	return NewRegistry(NewReadFile(), NewEditFile(), NewWriteFile(), NewListDir(), NewRunCommand(), NewSearch())
}

// Register adds or replaces a tool by name.
func (r *Registry) Register(t Tool) {
	if t == nil || t.Name() == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Name()]; !exists {
		r.order = append(r.order, t.Name())
	}
	r.tools[t.Name()] = t
}

// Get returns a tool by name.
func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// List returns the tools in registration order.
func (r *Registry) List() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name])
	}
	return out
}

// Names returns the sorted tool names.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// decodeArgs parses tool arguments. An empty args value is treated as {}.
func decodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// errNotRegular reports a path that is not a regular file.
var errNotRegular = errors.New("not a regular file")
