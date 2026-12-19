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

func TestListDirAndSearchSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeTestFile(t, outside, "secret.txt", "SECRET_TOKEN_XYZ\n")
	linkDir := filepath.Join(root, "out")
	if err := os.Symlink(outside, linkDir); err != nil {
		t.Skipf("symlinks are not available on this system: %v", err)
	}
	env := ToolEnv{ProjectRoot: root}

	if _, err := NewListDir().Execute(context.Background(), mustArgs(t, map[string]any{"path": "out"}), env); err == nil || !strings.Contains(err.Error(), "outside the project root") {
		t.Errorf("list_dir symlink dir err = %v, want outside-root error", err)
	}
	if _, err := NewSearch().Execute(context.Background(), mustArgs(t, map[string]any{"query": "SECRET_TOKEN_XYZ", "path": "out"}), env); err == nil || !strings.Contains(err.Error(), "outside the project root") {
		t.Errorf("search symlink dir err = %v, want outside-root error", err)
	}

	// A symlinked file inside the root that points outside is not searched.
	linkFile := filepath.Join(root, "secret-link.txt")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), linkFile); err != nil {
		t.Skipf("file symlinks are not available on this system: %v", err)
	}
	res, err := NewSearch().Execute(context.Background(), mustArgs(t, map[string]any{"query": "SECRET_TOKEN_XYZ"}), env)
	if err != nil {
		t.Fatalf("search root: %v", err)
	}
	if strings.Contains(res.Output, "secret-link.txt") || strings.Contains(res.Output, "secret.txt:") {
		t.Errorf("search followed a symlink outside the project root: %q", res.Output)
	}
}

func TestWriteFileBrokenSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	missing := filepath.Join(outside, "created.txt")
	if err := os.Symlink(missing, filepath.Join(root, "broken")); err != nil {
		t.Skipf("symlinks are not available on this system: %v", err)
	}
	env := ToolEnv{ProjectRoot: root}
	wf := NewWriteFile()

	if _, err := wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "broken", "content": "x"}), env); err == nil {
		t.Error("write_file at a broken symlink succeeded, want error")
	}
	if _, err := wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "broken/child.txt", "content": "x"}), env); err == nil {
		t.Error("write_file under a broken symlink succeeded, want error")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("broken symlink target was created: %v", err)
	}
}

func TestReadFileRejectsInvalidPaths(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "keep.txt", "ok")
	env := ToolEnv{ProjectRoot: root}
	rf := NewReadFile()

	for _, p := range []string{"", "   ", "a\x00b", ".", "..", "../", "sub/../../keep.txt", "keep.txt/child"} {
		if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": p}), env); err == nil {
			t.Errorf("read_file(%q) succeeded, want error", p)
		}
	}
}

func TestWindowsBackslashTraversal(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path semantics")
	}
	root := t.TempDir()
	env := ToolEnv{ProjectRoot: root}
	wf := NewWriteFile()
	for _, p := range []string{`..\escape.txt`, `sub\..\..\escape.txt`} {
		if _, err := wf.Execute(context.Background(), mustArgs(t, map[string]any{"path": p, "content": "x"}), env); err == nil || !strings.Contains(err.Error(), "outside the project root") {
			t.Errorf("write_file(%q) err = %v, want outside-root error", p, err)
		}
	}
}
