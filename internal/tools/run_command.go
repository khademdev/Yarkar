package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/khademdev/yarkar/internal/permission"
)

// DefaultCommandTimeout is used when no command timeout is configured.
const DefaultCommandTimeout = 60 * time.Second

// MaxCommandTimeout is the largest allowed command timeout.
const MaxCommandTimeout = 600 * time.Second

var runCommandSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "description": "Shell command to run in the project root."},
    "timeout_seconds": {"type": "integer", "description": "Optional timeout in seconds. Must be positive and no larger than the configured maximum."}
  },
  "required": ["command"]
}`)

type runCommandArgs struct {
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// RunCommand implements the run_command tool: it runs a shell command in the
// project root with a timeout, an output cap, and whole-process-group kill on
// timeout or cancellation.
type RunCommand struct{}

// NewRunCommand returns a run_command tool.
func NewRunCommand() RunCommand { return RunCommand{} }

// Name implements Tool.
func (RunCommand) Name() string { return "run_command" }

// Description implements Tool.
func (RunCommand) Description() string {
	return "Run a shell command in the project root. Returns the combined output and exit code. Commands time out after the configured limit; use timeout_seconds to shorten it. Dangerous commands need explicit approval every time."
}

// Schema implements Tool.
func (RunCommand) Schema() json.RawMessage { return runCommandSchema }

// Permission implements Tool.
func (RunCommand) Permission() PermissionClass { return PermExecute }

// Classify implements Classifier: dangerous commands from the rules file get
// the dangerous class with a reason.
func (RunCommand) Classify(args json.RawMessage, env ToolEnv) (PermissionClass, string) {
	var a runCommandArgs
	if err := decodeArgs(args, &a); err != nil {
		return PermExecute, ""
	}
	if class, reason := permission.ClassifyCommand(a.Command, env.ProjectRoot); class == permission.Dangerous {
		return PermDangerous, reason
	}
	return PermExecute, ""
}

// ApprovalKey implements ApprovalKeyer with the normalized command, so extra
// whitespace and line-ending differences share one session grant.
func (RunCommand) ApprovalKey(args json.RawMessage, env ToolEnv) string {
	var a runCommandArgs
	if err := decodeArgs(args, &a); err != nil {
		return ""
	}
	return permission.NormalizeCommand(a.Command)
}

// Preview implements Previewer: it returns the exact command text without
// running anything. Invalid arguments fail before approval is requested.
func (RunCommand) Preview(_ context.Context, args json.RawMessage, env ToolEnv) (kind, text string, err error) {
	a, _, err := parseRunCommandArgs(args, env)
	if err != nil {
		return "", "", err
	}
	return "command", a.Command, nil
}

// parseRunCommandArgs validates the arguments and returns the effective
// timeout, bounded by the configured maximum.
func parseRunCommandArgs(args json.RawMessage, env ToolEnv) (runCommandArgs, time.Duration, error) {
	var a runCommandArgs
	if err := decodeArgs(args, &a); err != nil {
		return a, 0, err
	}
	a.Command = strings.TrimSpace(a.Command)
	if a.Command == "" {
		return a, 0, errors.New("command is required")
	}
	maxTimeout := env.CommandTimeout
	if maxTimeout <= 0 {
		maxTimeout = DefaultCommandTimeout
	}
	if maxTimeout > MaxCommandTimeout {
		maxTimeout = MaxCommandTimeout
	}
	if a.TimeoutSeconds < 0 {
		return a, 0, fmt.Errorf("timeout_seconds must be a positive integer, got %d", a.TimeoutSeconds)
	}
	timeout := maxTimeout
	if a.TimeoutSeconds > 0 {
		requested := time.Duration(a.TimeoutSeconds) * time.Second
		if requested > maxTimeout {
			return a, 0, fmt.Errorf("timeout_seconds %d exceeds the maximum of %d seconds", a.TimeoutSeconds, int(maxTimeout/time.Second))
		}
		timeout = requested
	}
	return a, timeout, nil
}

// shellCommand builds the platform shell invocation.
func shellCommand(command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.Command("cmd.exe", "/C", command)
	}
	return exec.Command("/bin/sh", "-c", command)
}

// Execute implements Tool.
func (RunCommand) Execute(ctx context.Context, args json.RawMessage, env ToolEnv) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	a, timeout, err := parseRunCommandArgs(args, env)
	if err != nil {
		return Result{}, err
	}
	cmd := shellCommand(a.Command)
	if strings.TrimSpace(env.ProjectRoot) != "" {
		cmd.Dir = env.ProjectRoot
	}
	cmd.Stdin = nil
	out := &cappedBuffer{limit: MaxOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = out
	configureProcess(cmd)

	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("start command: %w", err)
	}
	kill, cleanup, err := attachProcess(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Result{}, fmt.Errorf("attach command process: %w", err)
	}
	defer cleanup()

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-cmdCtx.Done():
		kill()
		<-waitCh
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, fmt.Errorf("command timed out after %s%s", timeout, partialOutput(out))
	}

	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			return Result{}, fmt.Errorf("run command: %w", waitErr)
		}
		code = exitErr.ExitCode()
	}
	text := out.String()
	if text == "" {
		text = "(no output)"
	}
	return Result{
		Output:    fmt.Sprintf("exit code %d\n%s", code, text),
		Truncated: out.Truncated(),
	}, nil
}

// partialOutput formats captured output for a timeout error message.
func partialOutput(out *cappedBuffer) string {
	s := strings.TrimRight(out.String(), "\n")
	if s == "" {
		return ""
	}
	return "\noutput so far:\n" + s
}

// cappedBuffer keeps the first limit bytes written to it and records that
// more output arrived. It is safe for concurrent writes because stdout and
// stderr are copied by separate goroutines.
type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.truncated {
		remaining := c.limit - c.buf.Len()
		if len(p) <= remaining {
			c.buf.Write(p)
			return len(p), nil
		}
		if remaining > 0 {
			c.buf.Write(p[:remaining])
		}
		c.truncated = true
	}
	return len(p), nil
}

func (c *cappedBuffer) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.buf.String()
	if c.truncated {
		s = strings.TrimRight(s, "\n") + "\n[output truncated; only the first part is shown]\n"
	}
	return s
}
