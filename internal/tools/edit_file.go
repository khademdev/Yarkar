package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/khademdev/yarkar/internal/permission"
)

const maxEditBytes = 4 << 20

var editFileSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path relative to the project root."},
    "old": {"type": "string", "description": "Exact text to replace. Must match exactly once."},
    "new": {"type": "string", "description": "Replacement text."}
  },
  "required": ["path", "old", "new"]
}`)

type editFileArgs struct {
	Path string `json:"path"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

// EditFile implements the edit_file tool: exact string replacement that must
// match exactly once.
type EditFile struct{}

// NewEditFile returns an edit_file tool.
func NewEditFile() EditFile { return EditFile{} }

// Name implements Tool.
func (EditFile) Name() string { return "edit_file" }

// Description implements Tool.
func (EditFile) Description() string {
	return "Replace an exact, unique text fragment in an existing text file. Read the file first. Fails if old matches zero or multiple times. Returns a unified diff."
}

// Schema implements Tool.
func (EditFile) Schema() json.RawMessage { return editFileSchema }

// Permission implements Tool.
func (EditFile) Permission() PermissionClass { return PermWrite }

// Classify implements Classifier: edit_file is dangerous when the target path
// matches a dangerous path rule.
func (EditFile) Classify(args json.RawMessage, env ToolEnv) (PermissionClass, string) {
	var a editFileArgs
	if err := decodeArgs(args, &a); err != nil {
		return PermWrite, ""
	}
	if class, reason := permission.ClassifyPath(a.Path, env.ProjectRoot); class == permission.Dangerous {
		return PermDangerous, reason
	}
	return PermWrite, ""
}

// ApprovalKey implements ApprovalKeyer with the resolved path relative to the
// project root, so "main.go" and "./main.go" share one session grant.
func (EditFile) ApprovalKey(args json.RawMessage, env ToolEnv) string {
	var a editFileArgs
	if err := decodeArgs(args, &a); err != nil {
		return ""
	}
	_, rel, err := resolvePath(env.ProjectRoot, a.Path)
	if err != nil {
		return ""
	}
	return rel
}

// editPlan is a validated edit that has not been written yet.
type editPlan struct {
	abs    string
	rel    string
	before string
	after  string
	diff   string
	mode   os.FileMode
}

// plan validates the arguments and reads the file without changing anything.
func (EditFile) plan(ctx context.Context, args json.RawMessage, env ToolEnv) (editPlan, error) {
	if err := ctx.Err(); err != nil {
		return editPlan{}, err
	}
	var a editFileArgs
	if err := decodeArgs(args, &a); err != nil {
		return editPlan{}, err
	}
	if a.Old == "" {
		return editPlan{}, errors.New("old text must not be empty; edit_file replaces an exact, non-empty match")
	}
	if a.Old == a.New {
		return editPlan{}, errors.New("new text is identical to old text; nothing to change")
	}

	abs, rel, err := resolvePath(env.ProjectRoot, a.Path)
	if err != nil {
		return editPlan{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return editPlan{}, fmt.Errorf("stat %s: %w", rel, err)
	}
	if info.IsDir() {
		return editPlan{}, fmt.Errorf("%s is a directory; edit_file only edits text files", rel)
	}
	if !info.Mode().IsRegular() {
		return editPlan{}, fmt.Errorf("%s is %v", rel, errNotRegular)
	}
	if info.Size() > maxEditBytes {
		return editPlan{}, fmt.Errorf("%s is too large to edit (%d bytes, limit %d)", rel, info.Size(), maxEditBytes)
	}

	content, err := os.ReadFile(abs)
	if err != nil {
		return editPlan{}, fmt.Errorf("read %s: %w", rel, err)
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return editPlan{}, fmt.Errorf("%s looks like a binary file; edit_file only edits text", rel)
	}

	eol := "\n"
	if strings.Contains(string(content), "\r\n") {
		eol = "\r\n"
	}
	oldText := toEOL(a.Old, eol)
	newText := toEOL(a.New, eol)

	before := string(content)
	count := strings.Count(before, oldText)
	switch {
	case count == 0:
		return editPlan{}, fmt.Errorf("old text not found in %s; read the file again and copy the exact text", rel)
	case count > 1:
		return editPlan{}, fmt.Errorf("old text matched %d times in %s; include more surrounding context so it matches exactly once", count, rel)
	}

	after := strings.Replace(before, oldText, newText, 1)
	return editPlan{
		abs:    abs,
		rel:    rel,
		before: before,
		after:  after,
		diff:   unifiedDiff(rel, before, after),
		mode:   info.Mode().Perm(),
	}, nil
}

// Preview implements Previewer: it returns the unified diff the edit would
// apply, without writing anything.
func (EditFile) Preview(ctx context.Context, args json.RawMessage, env ToolEnv) (kind, text string, err error) {
	plan, err := (EditFile{}).plan(ctx, args, env)
	if err != nil {
		return "", "", err
	}
	return "diff", plan.diff, nil
}

// Execute implements Tool.
func (EditFile) Execute(ctx context.Context, args json.RawMessage, env ToolEnv) (Result, error) {
	plan, err := (EditFile{}).plan(ctx, args, env)
	if err != nil {
		return Result{}, err
	}
	if err := writeFileAtomic(plan.abs, []byte(plan.after), plan.mode); err != nil {
		return Result{}, fmt.Errorf("write %s: %w", plan.rel, err)
	}
	return Result{
		Output: fmt.Sprintf("edited %s (1 replacement)", plan.rel),
		Diff:   plan.diff,
	}, nil
}

// toEOL normalizes line endings in s to the file's line ending style.
func toEOL(s, eol string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if eol != "\n" {
		s = strings.ReplaceAll(s, "\n", eol)
	}
	return s
}

// writeFileAtomic writes data to a temp file in the target directory, then
// renames it over path. The file mode is preserved.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".yarkar-edit-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		// Best-effort cleanup on failure; the caller gets the original error.
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(mode); err != nil {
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
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// unifiedDiff returns a unified diff of before and after for one changed
// region, with three lines of context. It is valid for the single contiguous
// replacement edit_file performs.
func unifiedDiff(rel, before, after string) string {
	oldLines := splitLinesForDiff(before)
	newLines := splitLinesForDiff(after)

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	const ctxLines = 3
	oldStart := prefix - ctxLines
	if oldStart < 0 {
		oldStart = 0
	}
	oldEnd := len(oldLines) - suffix + ctxLines
	if oldEnd > len(oldLines) {
		oldEnd = len(oldLines)
	}
	newStart := prefix - ctxLines
	if newStart < 0 {
		newStart = 0
	}
	newEnd := len(newLines) - suffix + ctxLines
	if newEnd > len(newLines) {
		newEnd = len(newLines)
	}

	oldCount := oldEnd - oldStart
	newCount := newEnd - newStart

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n", rel)
	fmt.Fprintf(&b, "+++ b/%s\n", rel)
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", hunkStart(oldStart, oldCount), oldCount, hunkStart(newStart, newCount), newCount)

	for _, line := range oldLines[oldStart:prefix] {
		b.WriteString(" " + line + "\n")
	}
	for _, line := range oldLines[prefix : len(oldLines)-suffix] {
		b.WriteString("-" + line + "\n")
	}
	for _, line := range newLines[prefix : len(newLines)-suffix] {
		b.WriteString("+" + line + "\n")
	}
	for _, line := range oldLines[len(oldLines)-suffix : oldEnd] {
		b.WriteString(" " + line + "\n")
	}
	return b.String()
}

// hunkStart converts a 0-based start index to the 1-based unified diff start;
// an empty range points at the line before it.
func hunkStart(start, count int) int {
	if count == 0 {
		return start
	}
	return start + 1
}

// splitLinesForDiff splits text into lines with LF endings and no trailing
// empty element.
func splitLinesForDiff(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
