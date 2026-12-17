package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func slowCommand() string {
	if runtime.GOOS == "windows" {
		return "ping -n 30 127.0.0.1"
	}
	return "sleep 30"
}

func bigOutputCommand() string {
	if runtime.GOOS == "windows" {
		return "for /L %i in (1,1,2000) do @echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	}
	return "i=0; while [ $i -lt 2000 ]; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; i=$((i+1)); done"
}

func TestRunCommandPreviewAndValidation(t *testing.T) {
	rc := NewRunCommand()
	root := t.TempDir()
	env := ToolEnv{ProjectRoot: root}

	kind, text, err := rc.Preview(context.Background(), mustArgs(t, map[string]any{"command": "  go test ./...  "}), env)
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if kind != "command" || text != "go test ./..." {
		t.Errorf("Preview = %q, %q", kind, text)
	}

	// Empty or missing command fails before approval.
	for _, args := range []json.RawMessage{
		mustArgs(t, map[string]any{"command": ""}),
		mustArgs(t, map[string]any{"command": "   "}),
		mustArgs(t, map[string]any{}),
		mustArgs(t, map[string]any{"command": "echo hi", "timeout_seconds": -1}),
		mustArgs(t, map[string]any{"command": "echo hi", "timeout_seconds": 61}),
	} {
		if _, _, err := rc.Preview(context.Background(), args, env); err == nil {
			t.Errorf("Preview(%s) succeeded, want error", args)
		}
		if _, err := rc.Execute(context.Background(), args, env); err == nil {
			t.Errorf("Execute(%s) succeeded, want error", args)
		}
	}

	// Configured maximum applies to per-call timeout.
	shortEnv := ToolEnv{ProjectRoot: root, CommandTimeout: 5 * time.Second}
	if _, _, err := rc.Preview(context.Background(), mustArgs(t, map[string]any{"command": "echo hi", "timeout_seconds": 6}), shortEnv); err == nil ||
		!strings.Contains(err.Error(), "exceeds the maximum of 5 seconds") {
		t.Errorf("timeout above configured max err = %v", err)
	}
	if _, _, err := rc.Preview(context.Background(), mustArgs(t, map[string]any{"command": "echo hi", "timeout_seconds": 5}), shortEnv); err != nil {
		t.Errorf("timeout at configured max err = %v", err)
	}
	// Invalid JSON.
	if _, _, err := rc.Preview(context.Background(), mustArgs(t, map[string]any{"command": 7}), env); err == nil {
		t.Error("Preview accepted non-string command")
	}
}

func TestRunCommandClassifyAndApprovalKey(t *testing.T) {
	rc := NewRunCommand()
	env := ToolEnv{ProjectRoot: t.TempDir()}

	if class, reason := rc.Classify(mustArgs(t, map[string]any{"command": "go test ./..."}), env); class != PermExecute || reason != "" {
		t.Errorf("safe command class = %q, %q", class, reason)
	}
	if class, reason := rc.Classify(mustArgs(t, map[string]any{"command": "rm -rf /"}), env); class != PermDangerous || reason == "" {
		t.Errorf("rm command class = %q, %q, want dangerous with reason", class, reason)
	}
	if class, reason := rc.Classify(mustArgs(t, map[string]any{"command": "echo x > ../outside.txt"}), env); class != PermDangerous || reason == "" {
		t.Errorf("outside redirect class = %q, %q, want dangerous with reason", class, reason)
	}

	key := rc.ApprovalKey(mustArgs(t, map[string]any{"command": "  go   test\t./...  "}), env)
	if key != "go test ./..." {
		t.Errorf("ApprovalKey = %q, want normalized command", key)
	}
	if rc.ApprovalKey([]byte("{bad"), env) != "" {
		t.Error("ApprovalKey accepted invalid JSON")
	}
}

func TestRunCommandEchoAndExitCode(t *testing.T) {
	root := t.TempDir()
	env := ToolEnv{ProjectRoot: root}
	rc := NewRunCommand()

	res, err := rc.Execute(context.Background(), mustArgs(t, map[string]any{"command": "echo hello-yarkar"}), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "hello-yarkar") || !strings.Contains(res.Output, "exit code 0") {
		t.Errorf("Output = %q", res.Output)
	}
	if res.Truncated {
		t.Error("Truncated = true, want false")
	}

	// Non-zero exit is reported with the exit code, not as a tool failure.
	res, err = rc.Execute(context.Background(), mustArgs(t, map[string]any{"command": "exit 7"}), env)
	if err != nil {
		t.Fatalf("Execute nonzero: %v", err)
	}
	if !strings.Contains(res.Output, "exit code 7") {
		t.Errorf("nonzero Output = %q", res.Output)
	}

	// Combined stdout and stderr.
	stderrCmd := "echo out-line; echo err-line >&2"
	if runtime.GOOS == "windows" {
		stderrCmd = "echo out-line & echo err-line 1>&2"
	}
	res, err = rc.Execute(context.Background(), mustArgs(t, map[string]any{"command": stderrCmd}), env)
	if err != nil {
		t.Fatalf("Execute stderr: %v", err)
	}
	if !strings.Contains(res.Output, "out-line") || !strings.Contains(res.Output, "err-line") {
		t.Errorf("combined Output = %q", res.Output)
	}
}

func TestRunCommandWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	res, err := NewRunCommand().Execute(context.Background(),
		mustArgs(t, map[string]any{"command": "echo marker > created-by-command.txt"}),
		ToolEnv{ProjectRoot: root})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "exit code 0") {
		t.Errorf("Output = %q", res.Output)
	}
	got, err := os.ReadFile(filepath.Join(root, "created-by-command.txt"))
	if err != nil {
		t.Fatalf("command did not run in the project root: %v", err)
	}
	if !strings.Contains(string(got), "marker") {
		t.Errorf("file content = %q", got)
	}
}

func TestRunCommandOutputTruncation(t *testing.T) {
	res, err := NewRunCommand().Execute(context.Background(),
		mustArgs(t, map[string]any{"command": bigOutputCommand()}),
		ToolEnv{ProjectRoot: t.TempDir(), CommandTimeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.Truncated {
		t.Fatalf("Truncated = false, want true (output %d bytes)", len(res.Output))
	}
	if len(res.Output) > MaxOutputBytes+200 {
		t.Errorf("output too large: %d bytes", len(res.Output))
	}
	if !strings.Contains(res.Output, "[output truncated") {
		t.Errorf("missing truncation marker: %q", res.Output[len(res.Output)-100:])
	}
	if !strings.Contains(res.Output, "exit code 0") {
		t.Errorf("missing exit code in %q", res.Output[:80])
	}
}

func TestRunCommandTimeout(t *testing.T) {
	start := time.Now()
	_, err := NewRunCommand().Execute(context.Background(),
		mustArgs(t, map[string]any{"command": slowCommand(), "timeout_seconds": 1}),
		ToolEnv{ProjectRoot: t.TempDir()})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %q, want timeout message", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("timeout took %s, want prompt kill", elapsed)
	}
}

func TestRunCommandCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := NewRunCommand().Execute(ctx,
		mustArgs(t, map[string]any{"command": slowCommand()}),
		ToolEnv{ProjectRoot: t.TempDir()})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("cancel took %s, want prompt kill", elapsed)
	}
}

func TestCappedBuffer(t *testing.T) {
	b := &cappedBuffer{limit: 10}
	if _, err := b.Write([]byte("hello ")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := b.Write([]byte("world and more")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !b.Truncated() {
		t.Error("Truncated = false, want true")
	}
	s := b.String()
	if !strings.HasPrefix(s, "hello worl") {
		t.Errorf("head = %q", s)
	}
	if !strings.Contains(s, "[output truncated") {
		t.Errorf("missing marker in %q", s)
	}
	if b.Truncated() != true {
		t.Error("Truncated() changed")
	}
}
