package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteFileCreatesNestedFile(t *testing.T) {
	root := t.TempDir()
	env := ToolEnv{ProjectRoot: root}
	content := "سلام\r\nworld\r\n"
	res, err := NewWriteFile().Execute(context.Background(), mustArgs(t, map[string]any{
		"path":    "sub/dir/hello.txt",
		"content": content,
	}), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	path := filepath.Join(root, "sub", "dir", "hello.txt")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != content {
		t.Errorf("content = %q, want %q", got, content)
	}
	if !strings.Contains(res.Output, "wrote sub/dir/hello.txt") || !strings.Contains(res.Output, "bytes") {
		t.Errorf("Output = %q", res.Output)
	}
	for _, want := range []string{"--- a/sub/dir/hello.txt", "+++ b/sub/dir/hello.txt", "+سلام", "+world"} {
		if !strings.Contains(res.Diff, want) {
			t.Errorf("diff missing %q:\n%s", want, res.Diff)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".yarkar-write-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Errorf("mode = %o, want 644", info.Mode().Perm())
		}
	}
}

func TestWriteFileEmptyContent(t *testing.T) {
	root := t.TempDir()
	res, err := NewWriteFile().Execute(context.Background(), mustArgs(t, map[string]any{
		"path":    "empty.txt",
		"content": "",
	}), ToolEnv{ProjectRoot: root})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "empty.txt"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("content = %q, want empty", got)
	}
	if !strings.Contains(res.Output, "wrote empty.txt (0 bytes)") {
		t.Errorf("Output = %q", res.Output)
	}
}

func TestWriteFileRefusesExisting(t *testing.T) {
	root := t.TempDir()
	existing := writeTestFile(t, root, "existing.txt", "keep me")
	writeTestFile(t, root, "dir/file.txt", "x")
	env := ToolEnv{ProjectRoot: root}
	wf := NewWriteFile()

	_, err := wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "existing.txt", "content": "new"}), env)
	if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "edit_file") {
		t.Errorf("existing file err = %v", err)
	}
	if got, _ := os.ReadFile(existing); string(got) != "keep me" {
		t.Errorf("existing file changed to %q", got)
	}

	_, err = wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "dir", "content": "new"}), env)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("existing dir err = %v", err)
	}

	outside := t.TempDir()
	target := writeTestFile(t, outside, "target.txt", "outside")
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err == nil {
		_, err = wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "link.txt", "content": "new"}), env)
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("existing symlink err = %v", err)
		}
		if got, _ := os.ReadFile(target); string(got) != "outside" {
			t.Errorf("symlink target changed to %q", got)
		}
	}
}

func TestWriteFilePathSafety(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeTestFile(t, root, "file.txt", "x")
	env := ToolEnv{ProjectRoot: root}
	wf := NewWriteFile()

	cases := []struct {
		name string
		path string
		want string
	}{
		{"parent traversal", "../escape.txt", "outside the project root"},
		{"nested traversal", "sub/../../escape.txt", "outside the project root"},
		{"absolute outside", filepath.Join(outside, "escape.txt"), "outside the project root"},
		{"empty path", "   ", "path is required"},
		{"null byte", "a\x00b.txt", "null byte"},
		{"parent is file", "file.txt/child.txt", "not a directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": tc.path, "content": "x"}), env)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want containing %q", err, tc.want)
			}
		})
	}

	// A symlinked parent directory that points outside the root is refused.
	linkDir := filepath.Join(root, "linkdir")
	if err := os.Symlink(outside, linkDir); err == nil {
		_, err = wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "linkdir/new.txt", "content": "x"}), env)
		if err == nil || !strings.Contains(err.Error(), "outside the project root") {
			t.Errorf("symlink parent err = %v, want outside-root error", err)
		}
		if _, statErr := os.Stat(filepath.Join(outside, "new.txt")); statErr == nil {
			t.Error("file was created outside the project root")
		}
	}

	// An absolute path inside the root is allowed.
	abs := filepath.Join(root, "abs.txt")
	if _, err := wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": abs, "content": "ok"}), env); err != nil {
		t.Errorf("absolute inside root: %v", err)
	}
	if got, _ := os.ReadFile(abs); string(got) != "ok" {
		t.Errorf("abs file content = %q", got)
	}
}

func TestWriteFileContentLimits(t *testing.T) {
	root := t.TempDir()
	env := ToolEnv{ProjectRoot: root}
	wf := NewWriteFile()

	if _, err := wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "bin.txt", "content": "a\x00b"}), env); err == nil || !strings.Contains(err.Error(), "null byte") {
		t.Errorf("NUL content err = %v", err)
	}
	big := strings.Repeat("x", maxWriteBytes+1)
	if _, err := wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "big.txt", "content": big}), env); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("large content err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "big.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("big file was created: %v", err)
	}
}

func TestWriteFilePreviewDoesNotWrite(t *testing.T) {
	root := t.TempDir()
	env := ToolEnv{ProjectRoot: root}
	wf := NewWriteFile()
	args := mustArgs(t, map[string]any{"path": "new/dir/note.txt", "content": "line one\nline two\n"})

	kind, text, err := wf.Preview(context.Background(), args, env)
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if kind != "diff" {
		t.Errorf("kind = %q, want diff", kind)
	}
	for _, want := range []string{"--- a/new/dir/note.txt", "+++ b/new/dir/note.txt", "+line one", "+line two"} {
		if !strings.Contains(text, want) {
			t.Errorf("preview missing %q:\n%s", want, text)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("preview created directory: %v", err)
	}

	writeTestFile(t, root, "exists.txt", "x")
	if _, _, err := wf.Preview(context.Background(), mustArgs(t, map[string]any{"path": "exists.txt", "content": "y"}), env); err == nil {
		t.Error("preview of existing file returned nil error")
	}
}

func TestWriteFileContextCancelled(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewWriteFile().Execute(ctx, mustArgs(t, map[string]any{"path": "a.txt", "content": "x"}), ToolEnv{ProjectRoot: root})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
