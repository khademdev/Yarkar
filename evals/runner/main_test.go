package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/khademdev/yarkar/evals"
	"github.com/khademdev/yarkar/internal/provider"
)

func writeTaskDir(t *testing.T, id string, verify []string) string {
	t.Helper()
	dir := t.TempDir()
	taskDir := filepath.Join(dir, id)
	if err := os.MkdirAll(filepath.Join(taskDir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "repo", "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"id":       id,
		"title":    "Test task",
		"language": "go",
		"prompt":   "Do nothing.",
		"verify":   verify,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "task.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func finalMock() *provider.Mock {
	return provider.NewMock(provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventTextDelta, Text: "ok"},
		{Type: provider.EventFinish, FinishReason: provider.FinishStop},
	}})
}

func TestRunMissingEnv(t *testing.T) {
	dir := writeTaskDir(t, "t1", []string{"go", "version"})
	called := false
	factory := func(baseURL, apiKey string) (provider.Provider, error) {
		called = true
		return finalMock(), nil
	}
	var out, errBuf bytes.Buffer
	code := run(context.Background(), []string{"--tasks", dir}, &out, &errBuf, envMap(nil), factory)
	if code != 1 || !strings.Contains(errBuf.String(), "YARKAR_API_KEY") {
		t.Fatalf("code=%d stderr=%q, want missing API key", code, errBuf.String())
	}
	if called {
		t.Error("provider factory called before env validation")
	}

	errBuf.Reset()
	code = run(context.Background(), []string{"--tasks", dir}, &out, &errBuf, envMap(map[string]string{"YARKAR_API_KEY": "k"}), factory)
	if code != 1 || !strings.Contains(errBuf.String(), "YARKAR_MODEL") {
		t.Fatalf("code=%d stderr=%q, want missing model", code, errBuf.String())
	}
	if called {
		t.Error("provider factory called before model validation")
	}
}

func TestRunUnknownFilterAndBadFlags(t *testing.T) {
	dir := writeTaskDir(t, "t1", []string{"go", "version"})
	var out, errBuf bytes.Buffer
	env := envMap(map[string]string{"YARKAR_API_KEY": "k", "YARKAR_MODEL": "m"})
	code := run(context.Background(), []string{"--tasks", dir, "--filter", "nope"}, &out, &errBuf, env, func(string, string) (provider.Provider, error) {
		t.Error("provider factory should not be called for an unknown filter")
		return finalMock(), nil
	})
	if code != 1 || !strings.Contains(errBuf.String(), "unknown task id") {
		t.Fatalf("code=%d stderr=%q", code, errBuf.String())
	}

	errBuf.Reset()
	code = run(context.Background(), []string{"--timeout", "-1"}, &out, &errBuf, env, nil)
	if code != 2 || !strings.Contains(errBuf.String(), "--timeout") {
		t.Fatalf("code=%d stderr=%q", code, errBuf.String())
	}

	errBuf.Reset()
	code = run(context.Background(), []string{"--nope"}, &out, &errBuf, env, nil)
	if code != 2 {
		t.Fatalf("code=%d, want 2 for unknown flag", code)
	}
}

func TestRunJSONSuccess(t *testing.T) {
	dir := writeTaskDir(t, "t1", []string{"go", "version"})
	// Add a second task that the filter excludes.
	writeTaskDir(t, "t2", []string{"go", "version"})
	var gotBase, gotKey string
	factory := func(baseURL, apiKey string) (provider.Provider, error) {
		gotBase, gotKey = baseURL, apiKey
		return finalMock(), nil
	}
	var out, errBuf bytes.Buffer
	env := envMap(map[string]string{"YARKAR_API_KEY": "k-test", "YARKAR_MODEL": "mock-model"})
	code := run(context.Background(), []string{"--tasks", dir, "--filter", "t1", "--json"}, &out, &errBuf, env, factory)
	if code != 0 {
		t.Fatalf("code=%d stderr=%q stdout=%q", code, errBuf.String(), out.String())
	}
	if gotKey != "k-test" || !strings.HasPrefix(gotBase, "http") {
		t.Errorf("provider args base=%q key=%q", gotBase, gotKey)
	}
	var rep evals.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode report: %v\n%s", err, out.String())
	}
	if rep.Model != "mock-model" || rep.Total != 1 || rep.Passed != 1 || rep.PassRate != 1 || len(rep.Tasks) != 1 || rep.Tasks[0].ID != "t1" {
		t.Errorf("report = %+v", rep)
	}
}

func TestRunTextFailureExitCode(t *testing.T) {
	dir := writeTaskDir(t, "t1", []string{"go", "no-such-subcommand"})
	var out, errBuf bytes.Buffer
	env := envMap(map[string]string{"YARKAR_API_KEY": "k", "YARKAR_MODEL": "m", "YARKAR_BASE_URL": "http://127.0.0.1:1/v1"})
	code := run(context.Background(), []string{"--tasks", dir}, &out, &errBuf, env, func(string, string) (provider.Provider, error) {
		return finalMock(), nil
	})
	if code != 1 {
		t.Fatalf("code=%d stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "FAIL t1") || !strings.Contains(out.String(), "pass_rate: 0/1 (0.0%)") {
		t.Errorf("text report = %q", out.String())
	}
}
