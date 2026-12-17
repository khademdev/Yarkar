package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/khademdev/yarkar/internal/permission"
)

const maxWriteBytes = 4 << 20

var writeFileSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Path of the new file, relative to the project root."},
    "content": {"type": "string", "description": "Full text content of the new file."}
  },
  "required": ["path", "content"]
}`)

type writeFileArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// WriteFile implements the write_file tool: it creates a new text file and
// never overwrites an existing path.
type WriteFile struct{}

// NewWriteFile returns a write_file tool.
func NewWriteFile() WriteFile { return WriteFile{} }

// Name implements Tool.
func (WriteFile) Name() string { return "write_file" }

// Description implements Tool.
func (WriteFile) Description() string {
	return "Create a new text file inside the project root. Fails if the path already exists; use edit_file to change an existing file. Missing parent directories are created. Returns a unified diff."
}

// Schema implements Tool.
func (WriteFile) Schema() json.RawMessage { return writeFileSchema }

// Permission implements Tool.
func (WriteFile) Permission() PermissionClass { return PermWrite }

// Classify implements Classifier: write_file is dangerous when the target
// path matches a dangerous path rule.
func (WriteFile) Classify(args json.RawMessage, env ToolEnv) (PermissionClass, string) {
	var a writeFileArgs
	if err := decodeArgs(args, &a); err != nil {
		return PermWrite, ""
	}
	if class, reason := permission.ClassifyPath(a.Path, env.ProjectRoot); class == permission.Dangerous {
		return PermDangerous, reason
	}
	return PermWrite, ""
}

// ApprovalKey implements ApprovalKeyer with the resolved path relative to the
// project root, so "new.txt" and "./new.txt" share one session grant.
func (WriteFile) ApprovalKey(args json.RawMessage, env ToolEnv) string {
	var a writeFileArgs
	if err := decodeArgs(args, &a); err != nil {
		return ""
	}
	_, rel, err := resolveNewPath(env.ProjectRoot, a.Path)
	if err != nil {
		return ""
	}
	return rel
}

// writePlan is a validated new file that has not been written yet.
type writePlan struct {
	abs     string
	rel     string
	content []byte
	diff    string
}

// plan validates the arguments and resolves the target without creating
// directories or files.
func (WriteFile) plan(ctx context.Context, args json.RawMessage, env ToolEnv) (writePlan, error) {
	if err := ctx.Err(); err != nil {
		return writePlan{}, err
	}
	var a writeFileArgs
	if err := decodeArgs(args, &a); err != nil {
		return writePlan{}, err
	}
	if len(a.Content) > maxWriteBytes {
		return writePlan{}, fmt.Errorf("content is too large (%d bytes, limit %d)", len(a.Content), maxWriteBytes)
	}
	if bytes.IndexByte([]byte(a.Content), 0) >= 0 {
		return writePlan{}, errors.New("content contains a null byte; write_file only writes text files")
	}
	abs, rel, err := resolveNewPath(env.ProjectRoot, a.Path)
	if err != nil {
		return writePlan{}, err
	}
	return writePlan{
		abs:     abs,
		rel:     rel,
		content: []byte(a.Content),
		diff:    unifiedDiff(rel, "", a.Content),
	}, nil
}

// Preview implements Previewer: it returns the unified diff the new file would
// add, without creating anything.
func (WriteFile) Preview(ctx context.Context, args json.RawMessage, env ToolEnv) (kind, text string, err error) {
	plan, err := (WriteFile{}).plan(ctx, args, env)
	if err != nil {
		return "", "", err
	}
	return "diff", plan.diff, nil
}

// Execute implements Tool.
func (WriteFile) Execute(ctx context.Context, args json.RawMessage, env ToolEnv) (Result, error) {
	plan, err := (WriteFile{}).plan(ctx, args, env)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(plan.abs), 0o755); err != nil {
		return Result{}, fmt.Errorf("create parent directory for %s: %w", plan.rel, err)
	}
	if err := writeNewFileAtomic(plan.abs, plan.content); err != nil {
		return Result{}, fmt.Errorf("write %s: %w", plan.rel, err)
	}
	return Result{
		Output: fmt.Sprintf("wrote %s (%d bytes)", plan.rel, len(plan.content)),
		Diff:   plan.diff,
	}, nil
}

// writeNewFileAtomic writes data to a temp file in the target directory and
// renames it into place. It refuses to replace a path that appeared after the
// plan was validated.
func writeNewFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".yarkar-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("%s already exists; write_file creates new files only", filepath.Base(path))
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
