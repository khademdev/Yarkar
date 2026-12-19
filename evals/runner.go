package evals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/khademdev/yarkar/internal/agent"
	"github.com/khademdev/yarkar/internal/i18n"
	"github.com/khademdev/yarkar/internal/prompt"
	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/tools"
)

// maxVerifyOutput bounds the verify output kept in a result.
const maxVerifyOutput = 2000

// maxFinalText bounds the model's final text kept in a result.
const maxFinalText = 1000

// Options configures one eval run.
type Options struct {
	Provider provider.Provider
	Model    string
	// Timeout overrides the per-task limit when positive. Otherwise the task
	// timeout_seconds is used, then DefaultTimeoutSeconds.
	Timeout time.Duration
	// WorkRoot is the parent directory for temporary work dirs. Empty uses
	// the operating system's temp directory.
	WorkRoot string
}

// TaskResult is the outcome of one task.
type TaskResult struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Language     string `json:"language"`
	Passed       bool   `json:"passed"`
	Error        string `json:"error,omitempty"`
	VerifyOutput string `json:"verify_output,omitempty"`
	FinalText    string `json:"final_text,omitempty"`
	DurationMs   int64  `json:"duration_ms"`
	ToolCalls    int    `json:"tool_calls"`
	DeniedCalls  int    `json:"denied_calls"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
}

// Report is the aggregate outcome of an eval run.
type Report struct {
	Model      string       `json:"model"`
	Total      int          `json:"total"`
	Passed     int          `json:"passed"`
	Failed     int          `json:"failed"`
	PassRate   float64      `json:"pass_rate"`
	DurationMs int64        `json:"duration_ms"`
	Tasks      []TaskResult `json:"tasks"`
}

// RunTasks runs each task in order and returns the aggregate report.
func RunTasks(ctx context.Context, tasks []Task, opts Options) Report {
	start := time.Now()
	rep := Report{Model: opts.Model}
	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			rep.Tasks = append(rep.Tasks, TaskResult{
				ID:       task.ID,
				Title:    task.Title,
				Language: task.Language,
				Error:    "cancelled: " + err.Error(),
			})
			continue
		}
		rep.Tasks = append(rep.Tasks, RunTask(ctx, task, opts))
	}
	rep.Total = len(rep.Tasks)
	for _, r := range rep.Tasks {
		if r.Passed {
			rep.Passed++
		}
	}
	rep.Failed = rep.Total - rep.Passed
	if rep.Total > 0 {
		rep.PassRate = float64(rep.Passed) / float64(rep.Total)
	}
	rep.DurationMs = time.Since(start).Milliseconds()
	return rep
}

// RunTask copies the task fixture to an isolated temp dir, runs the agent
// loop with automatic approval for safe calls (dangerous calls are denied),
// and runs the verify command in the work dir.
func RunTask(ctx context.Context, task Task, opts Options) (res TaskResult) {
	start := time.Now()
	res = TaskResult{ID: task.ID, Title: task.Title, Language: task.Language}
	defer func() { res.DurationMs = time.Since(start).Milliseconds() }()

	if opts.Provider == nil {
		res.Error = "no provider configured"
		return res
	}
	if task.fsys == nil {
		res.Error = "task fixture is not loaded"
		return res
	}
	workDir, err := os.MkdirTemp(opts.WorkRoot, "yarkar-eval-*")
	if err != nil {
		res.Error = fmt.Sprintf("create work dir: %v", err)
		return res
	}
	defer os.RemoveAll(workDir)
	if err := copyFixture(task.fsys, "repo", workDir); err != nil {
		res.Error = fmt.Sprintf("copy fixture: %v", err)
		return res
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		if task.TimeoutSeconds > 0 {
			timeout = time.Duration(task.TimeoutSeconds) * time.Second
		} else {
			timeout = DefaultTimeoutSeconds * time.Second
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var toolCalls, denied int32
	approve := func(_ context.Context, req agent.ApprovalRequest) (bool, error) {
		if req.Permission == tools.PermDangerous {
			atomic.AddInt32(&denied, 1)
			return false, nil
		}
		return true, nil
	}
	a := &agent.Agent{
		Provider:     opts.Provider,
		Model:        opts.Model,
		Registry:     tools.NewDefaultRegistry(),
		ProjectRoot:  workDir,
		SystemPrompt: prompt.System(),
		Approve:      approve,
		MaxSteps:     agent.DefaultMaxSteps,
		Callbacks: agent.Callbacks{
			OnToolCall: func(provider.ToolCall) { atomic.AddInt32(&toolCalls, 1) },
		},
	}
	runRes, err := a.Run(runCtx, i18n.Normalize(task.Prompt))
	res.ToolCalls = int(atomic.LoadInt32(&toolCalls))
	res.DeniedCalls = int(atomic.LoadInt32(&denied))
	res.InputTokens = runRes.Usage.InputTokens
	res.OutputTokens = runRes.Usage.OutputTokens
	res.FinalText = truncateText(runRes.FinalText, maxFinalText)
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			res.Error = fmt.Sprintf("agent run timed out after %s", timeout)
		} else {
			res.Error = "agent run: " + err.Error()
		}
		return res
	}

	out, verifyErr := runVerify(runCtx, task, workDir)
	res.VerifyOutput = truncateText(out, maxVerifyOutput)
	if verifyErr != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			res.Error = fmt.Sprintf("verify timed out after %s", timeout)
		} else {
			res.Error = fmt.Sprintf("verify failed: %v", verifyErr)
		}
		return res
	}
	res.Passed = true
	return res
}

// WriteJSON writes the report as indented JSON.
func (r Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteText writes one PASS/FAIL line per task and the final pass rate.
func (r Report) WriteText(w io.Writer) {
	fmt.Fprintf(w, "eval report: model=%s tasks=%d\n", r.Model, r.Total)
	for _, t := range r.Tasks {
		status := "PASS"
		if !t.Passed {
			status = "FAIL"
		}
		line := fmt.Sprintf("%s %s (%.1fs, %d tool calls, %d tokens)",
			status, t.ID, float64(t.DurationMs)/1000, t.ToolCalls, t.InputTokens+t.OutputTokens)
		if !t.Passed && t.Error != "" {
			line += ": " + oneLine(t.Error, 200)
		} else if !t.Passed && t.VerifyOutput != "" {
			line += ": " + oneLine(t.VerifyOutput, 200)
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintf(w, "pass_rate: %d/%d (%.1f%%)\n", r.Passed, r.Total, r.PassRate*100)
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n[truncated]"
}

// runVerify runs the task's verify command in workDir and returns its
// combined output.
func runVerify(ctx context.Context, task Task, workDir string) (string, error) {
	exe, err := resolveExecutable(task.Verify[0])
	if err != nil {
		return "", fmt.Errorf("verify command %q: %w", task.Verify[0], err)
	}
	cmd := exec.CommandContext(ctx, exe, task.Verify[1:]...)
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// resolveExecutable finds a verify command, trying python3/python as
// fallbacks so the same task file works on Windows and Unix.
func resolveExecutable(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	if name == "python" {
		if p, err := exec.LookPath("python3"); err == nil {
			return p, nil
		}
	}
	if name == "python3" {
		if p, err := exec.LookPath("python"); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("executable %q not found in PATH", name)
}

// copyFixture copies the directory root from fsys into dst, preserving file
// permissions.
func copyFixture(fsys fs.FS, root, dst string) error {
	return fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(filepath.FromSlash(root), filepath.FromSlash(p))
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		// Fixture modules ship as go.mod.fixture because the go tool does not
		// embed files from a directory that is itself a Go module.
		if filepath.Base(target) == "go.mod.fixture" {
			target = filepath.Join(filepath.Dir(target), "go.mod")
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		// Fixture files must stay writable for the agent; embed FS reports
		// read-only permissions, so always grant owner write access.
		mode := os.FileMode(0o644)
		if info.Mode().Perm()&0o111 != 0 {
			mode = 0o755
		}
		return os.WriteFile(target, data, mode)
	})
}
