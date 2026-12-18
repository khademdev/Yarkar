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
)

func writeTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func mustArgs(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return b
}

// --- Registry ---

type stubTool struct {
	name string
	perm PermissionClass
}

func (s stubTool) Name() string                { return s.name }
func (s stubTool) Description() string         { return "stub" }
func (s stubTool) Schema() json.RawMessage     { return json.RawMessage(`{"type":"object"}`) }
func (s stubTool) Permission() PermissionClass { return s.perm }
func (s stubTool) Execute(context.Context, json.RawMessage, ToolEnv) (Result, error) {
	return Result{}, nil
}

func TestRegistry(t *testing.T) {
	r := NewDefaultRegistry()
	names := r.Names()
	want := []string{"edit_file", "list_dir", "read_file", "run_command", "search", "write_file"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("Names() = %v, want %v", names, want)
	}
	if len(r.List()) != 6 {
		t.Errorf("List() = %d tools, want 6", len(r.List()))
	}
	sr, ok := r.Get("search")
	if !ok || sr.Permission() != PermRead {
		t.Errorf("Get(search) = %v, %v", sr, ok)
	}
	rc, ok := r.Get("run_command")
	if !ok || rc.Permission() != PermExecute {
		t.Errorf("Get(run_command) = %v, %v", rc, ok)
	}
	rf, ok := r.Get("read_file")
	if !ok || rf.Permission() != PermRead {
		t.Errorf("Get(read_file) = %v, %v", rf, ok)
	}
	ef, ok := r.Get("edit_file")
	if !ok || ef.Permission() != PermWrite {
		t.Errorf("Get(edit_file) = %v, %v", ef, ok)
	}
	wf, ok := r.Get("write_file")
	if !ok || wf.Permission() != PermWrite {
		t.Errorf("Get(write_file) = %v, %v", wf, ok)
	}
	if _, ok := r.Get("missing"); ok {
		t.Error("Get(missing) returned true")
	}

	r.Register(stubTool{name: "custom", perm: PermExecute})
	r.Register(nil)
	r.Register(stubTool{name: ""})
	if len(r.Names()) != 7 {
		t.Errorf("Names() after register = %v, want 7 tools", r.Names())
	}
	// Registering the same name replaces it in place.
	r.Register(stubTool{name: "custom", perm: PermDangerous})
	if got := len(r.Names()); got != 7 {
		t.Errorf("Names() after replace = %d tools, want 7", got)
	}
	if tl, _ := r.Get("custom"); tl.Permission() != PermDangerous {
		t.Errorf("custom permission = %q, want dangerous", tl.Permission())
	}
}

// --- read_file ---

func TestReadFileFullAndRanges(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "hello.txt", "one\ntwo\nthree\nfour\n")
	env := ToolEnv{ProjectRoot: root}
	rf := NewReadFile()

	res, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "hello.txt"}), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Output != "one\ntwo\nthree\nfour\n" {
		t.Errorf("Output = %q", res.Output)
	}
	if res.Truncated {
		t.Error("Truncated = true, want false")
	}

	res, err = rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "hello.txt", "start_line": 2, "end_line": 3}), env)
	if err != nil {
		t.Fatalf("Execute range: %v", err)
	}
	if res.Output != "two\nthree\n" {
		t.Errorf("range Output = %q", res.Output)
	}

	res, err = rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "hello.txt", "start_line": 3}), env)
	if err != nil {
		t.Fatalf("Execute start only: %v", err)
	}
	if res.Output != "three\nfour\n" {
		t.Errorf("start-only Output = %q", res.Output)
	}

	if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "hello.txt", "start_line": 9}), env); err == nil {
		t.Error("expected error for start_line beyond end of file")
	}
	if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "hello.txt", "start_line": 3, "end_line": 2}), env); err == nil {
		t.Error("expected error for end_line < start_line")
	}
	if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "hello.txt", "start_line": -1}), env); err == nil {
		t.Error("expected error for negative start_line")
	}
}

func TestReadFileCRLF(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "crlf.txt", "line1\r\nline2\r\n")
	res, err := NewReadFile().Execute(context.Background(), mustArgs(t, map[string]any{"path": "crlf.txt"}), ToolEnv{ProjectRoot: root})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Output != "line1\nline2\n" {
		t.Errorf("Output = %q, want LF-normalized lines", res.Output)
	}
}

func TestReadFileBinaryAndDirectory(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "bin.dat", "abc\x00def")
	writeTestFile(t, root, "sub/file.txt", "x")
	env := ToolEnv{ProjectRoot: root}
	rf := NewReadFile()

	if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "bin.dat"}), env); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Errorf("binary file err = %v, want binary error", err)
	}
	if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "sub"}), env); err == nil || !strings.Contains(err.Error(), "list_dir") {
		t.Errorf("directory err = %v, want list_dir hint", err)
	}
	if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "nope.txt"}), env); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("missing file err = %v, want not found", err)
	}
	if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{}), env); err == nil {
		t.Error("expected error for missing path argument")
	}
	if _, err := rf.Execute(context.Background(), json.RawMessage(`{bad`), env); err == nil {
		t.Error("expected error for invalid JSON arguments")
	}
}

func TestReadFileTruncationAndContinuation(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	for i := 0; i < 1500; i++ {
		b.WriteString("0123456789\n")
	}
	writeTestFile(t, root, "big.txt", b.String())
	env := ToolEnv{ProjectRoot: root}
	rf := NewReadFile()

	res, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "big.txt"}), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if len(res.Output) > MaxOutputBytes+200 {
		t.Errorf("output too large: %d bytes", len(res.Output))
	}
	if !strings.Contains(res.Output, "call read_file with start_line=") {
		t.Errorf("missing continuation marker in output: %q", res.Output[len(res.Output)-120:])
	}

	// Follow the marker to read the remaining lines.
	idx := strings.Index(res.Output, "start_line=")
	rest := res.Output[idx+len("start_line="):]
	end := strings.IndexAny(rest, " \n")
	lineStr := rest[:end]
	res2, err := rf.Execute(context.Background(), json.RawMessage(`{"path":"big.txt","start_line":`+lineStr+`}`), env)
	if err != nil {
		t.Fatalf("continuation Execute: %v", err)
	}
	if res2.Output == "" {
		t.Error("continuation output is empty")
	}
}

func TestReadFileLongSingleLine(t *testing.T) {
	root := t.TempDir()
	long := strings.Repeat("x", MaxOutputBytes+500)
	writeTestFile(t, root, "long.js", long+"\n")
	res, err := NewReadFile().Execute(context.Background(), mustArgs(t, map[string]any{"path": "long.js"}), ToolEnv{ProjectRoot: root})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.Truncated {
		t.Error("Truncated = false, want true")
	}
	if len(res.Output) > MaxOutputBytes+200 {
		t.Errorf("output too large: %d bytes", len(res.Output))
	}
	if !strings.Contains(res.Output, "too long and was truncated") {
		t.Errorf("missing long-line marker: %q", res.Output[len(res.Output)-80:])
	}
}

func TestPathTraversalAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeTestFile(t, root, "inside.txt", "ok")
	writeTestFile(t, outside, "secret.txt", "secret")
	env := ToolEnv{ProjectRoot: root}
	rf := NewReadFile()

	for _, p := range []string{"../secret.txt", filepath.Join(outside, "secret.txt"), "sub/../../secret.txt"} {
		if _, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": p}), env); err == nil {
			t.Errorf("path %q was allowed, want outside-root error", p)
		}
	}

	link := filepath.Join(root, "escape.txt")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), link); err != nil {
		t.Skipf("symlinks are not available on this system: %v", err)
	}
	_, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "escape.txt"}), env)
	if err == nil || !strings.Contains(err.Error(), "outside the project root") {
		t.Errorf("symlink escape err = %v, want outside-root error", err)
	}

	// A symlink that stays inside the root is allowed.
	insideLink := filepath.Join(root, "alias.txt")
	if err := os.Symlink(filepath.Join(root, "inside.txt"), insideLink); err != nil {
		t.Fatalf("symlink inside: %v", err)
	}
	res, err := rf.Execute(context.Background(), mustArgs(t, map[string]any{"path": "alias.txt"}), env)
	if err != nil || res.Output != "ok\n" {
		t.Errorf("inside symlink result = %+v, %v", res, err)
	}
}

// --- edit_file ---

func TestEditFileSuccessAndDiff(t *testing.T) {
	root := t.TempDir()
	path := writeTestFile(t, root, "hello.txt", "alpha\nbeta\ngamma\n")
	env := ToolEnv{ProjectRoot: root}
	ef := NewEditFile()

	res, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{
		"path": "hello.txt",
		"old":  "beta",
		"new":  "BETA",
	}), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "alpha\nBETA\ngamma\n" {
		t.Errorf("file content = %q", got)
	}
	if !strings.Contains(res.Output, "edited hello.txt (1 replacement)") {
		t.Errorf("Output = %q", res.Output)
	}
	for _, want := range []string{"--- a/hello.txt", "+++ b/hello.txt", "@@ -1,3 +1,3 @@", " alpha", "-beta", "+BETA", " gamma"} {
		if !strings.Contains(res.Diff, want) {
			t.Errorf("diff missing %q:\n%s", want, res.Diff)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".yarkar-edit-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

func TestEditFileAmbiguousAndMissing(t *testing.T) {
	root := t.TempDir()
	path := writeTestFile(t, root, "dup.txt", "old\nold\n")
	env := ToolEnv{ProjectRoot: root}
	ef := NewEditFile()

	_, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": "dup.txt", "old": "old", "new": "new"}), env)
	if err == nil || !strings.Contains(err.Error(), "matched 2 times") {
		t.Errorf("ambiguous err = %v, want matched 2 times", err)
	}

	_, err = ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": "dup.txt", "old": "missing", "new": "x"}), env)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("missing err = %v, want not found", err)
	}

	if _, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": "dup.txt", "old": "", "new": "x"}), env); err == nil {
		t.Error("expected error for empty old text")
	}
	if _, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": "dup.txt", "old": "old", "new": "old"}), env); err == nil {
		t.Error("expected error when old and new are identical")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "old\nold\n" {
		t.Errorf("file changed after failed edits: %q", got)
	}
}

func TestEditFilePreservesCRLF(t *testing.T) {
	root := t.TempDir()
	path := writeTestFile(t, root, "win.txt", "one\r\ntwo\r\nthree\r\n")
	env := ToolEnv{ProjectRoot: root}

	// The model supplies LF text, as it read from read_file.
	_, err := NewEditFile().Execute(context.Background(), mustArgs(t, map[string]any{
		"path": "win.txt",
		"old":  "one\ntwo",
		"new":  "one\nTWO",
	}), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "one\r\nTWO\r\nthree\r\n" {
		t.Errorf("content = %q, want CRLF preserved", got)
	}
}

func TestEditFilePreservesMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes are not meaningful on Windows")
	}
	root := t.TempDir()
	path := writeTestFile(t, root, "run.sh", "#!/bin/sh\necho old\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	_, err := NewEditFile().Execute(context.Background(), mustArgs(t, map[string]any{
		"path": "run.sh",
		"old":  "echo old",
		"new":  "echo new",
	}), ToolEnv{ProjectRoot: root})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %o, want 755", info.Mode().Perm())
	}
}

func TestEditFileRejections(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "bin.dat", "a\x00b")
	writeTestFile(t, root, "dir/file.txt", "x")
	outside := t.TempDir()
	writeTestFile(t, outside, "other.txt", "outside")
	env := ToolEnv{ProjectRoot: root}
	ef := NewEditFile()

	if _, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": "bin.dat", "old": "a", "new": "b"}), env); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Errorf("binary err = %v", err)
	}
	if _, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": "dir", "old": "x", "new": "y"}), env); err == nil {
		t.Error("expected error when path is a directory")
	}
	if _, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": filepath.Join(outside, "other.txt"), "old": "outside", "new": "x"}), env); err == nil || !strings.Contains(err.Error(), "outside the project root") {
		t.Errorf("outside err = %v", err)
	}
	if _, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": "missing.txt", "old": "a", "new": "b"}), env); err == nil {
		t.Error("expected error for missing file")
	}
	if _, err := ef.Execute(context.Background(), mustArgs(t, map[string]any{"path": "dir/file.txt", "new": "y"}), env); err == nil {
		t.Error("expected error for missing old argument")
	}
}

func TestEditFileSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := writeTestFile(t, outside, "other.txt", "outside")
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are not available on this system: %v", err)
	}
	_, err := NewEditFile().Execute(context.Background(), mustArgs(t, map[string]any{
		"path": "link.txt",
		"old":  "outside",
		"new":  "changed",
	}), ToolEnv{ProjectRoot: root})
	if err == nil || !strings.Contains(err.Error(), "outside the project root") {
		t.Errorf("symlink edit err = %v, want outside-root error", err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "outside" {
		t.Errorf("outside file changed to %q", got)
	}
}

func TestEditFileContextCancelled(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "a.txt", "hello")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewEditFile().Execute(ctx, mustArgs(t, map[string]any{"path": "a.txt", "old": "hello", "new": "bye"}), ToolEnv{ProjectRoot: root})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// --- list_dir ---

func TestListDir(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "b.txt", "b")
	writeTestFile(t, root, "a.txt", "a")
	writeTestFile(t, root, "sub/file.txt", "x")
	writeTestFile(t, root, ".git/HEAD", "ref")
	writeTestFile(t, root, "node_modules/pkg/index.js", "x")
	writeTestFile(t, root, "target/debug/x", "x")
	env := ToolEnv{ProjectRoot: root}

	res, err := NewListDir().Execute(context.Background(), mustArgs(t, map[string]any{}), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := "a.txt\nb.txt\nsub/\n"
	if res.Output != want {
		t.Errorf("Output = %q, want %q", res.Output, want)
	}

	res, err = NewListDir().Execute(context.Background(), mustArgs(t, map[string]any{"path": "sub"}), env)
	if err != nil {
		t.Fatalf("Execute sub: %v", err)
	}
	if res.Output != "file.txt\n" {
		t.Errorf("sub Output = %q", res.Output)
	}

	if _, err := NewListDir().Execute(context.Background(), mustArgs(t, map[string]any{"path": "a.txt"}), env); err == nil {
		t.Error("expected error when path is a file")
	}
	if _, err := NewListDir().Execute(context.Background(), mustArgs(t, map[string]any{"path": ".."}), env); err == nil {
		t.Error("expected error for parent traversal")
	}
}

func TestListDirTruncation(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 800; i++ {
		name := "file-" + strings.Repeat("x", 20) + "-" + string(rune('a'+i%26)) + "-" + itoa(i)
		writeTestFile(t, root, name, "")
	}
	res, err := NewListDir().Execute(context.Background(), mustArgs(t, map[string]any{}), ToolEnv{ProjectRoot: root})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.Truncated {
		t.Error("Truncated = false, want true")
	}
	if len(res.Output) > MaxOutputBytes+200 {
		t.Errorf("output too large: %d bytes", len(res.Output))
	}
	if !strings.Contains(res.Output, "[truncated at ") {
		t.Errorf("missing truncation marker")
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
