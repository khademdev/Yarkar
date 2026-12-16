package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// heavyDirs are directory names skipped by list_dir.
var heavyDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	"node_modules": true,
	"vendor":       true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	".next":        true,
	".nuxt":        true,
	".cache":       true,
	"target":       true,
}

var listDirSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Directory path relative to the project root. Defaults to the project root."}
  }
}`)

type listDirArgs struct {
	Path string `json:"path"`
}

// ListDir implements the list_dir tool: shallow listing, skipping heavy
// directories.
type ListDir struct{}

// NewListDir returns a list_dir tool.
func NewListDir() ListDir { return ListDir{} }

// Name implements Tool.
func (ListDir) Name() string { return "list_dir" }

// Description implements Tool.
func (ListDir) Description() string {
	return "List files and directories in one directory (shallow). Skips heavy directories like .git and node_modules."
}

// Schema implements Tool.
func (ListDir) Schema() json.RawMessage { return listDirSchema }

// Permission implements Tool.
func (ListDir) Permission() PermissionClass { return PermRead }

// Execute implements Tool.
func (ListDir) Execute(ctx context.Context, args json.RawMessage, env ToolEnv) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var a listDirArgs
	if err := decodeArgs(args, &a); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(a.Path) == "" {
		a.Path = "."
	}
	abs, rel, err := resolvePath(env.ProjectRoot, a.Path)
	if err != nil {
		return Result{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Result{}, fmt.Errorf("stat %s: %w", rel, err)
	}
	if !info.IsDir() {
		return Result{}, fmt.Errorf("%s is not a directory", rel)
	}

	entries, err := os.ReadDir(abs)
	if err != nil {
		return Result{}, fmt.Errorf("list %s: %w", rel, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && heavyDirs[e.Name()] {
			continue
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	sort.Strings(names)

	var out strings.Builder
	truncated := false
	for i, name := range names {
		if out.Len()+len(name)+1 > MaxOutputBytes {
			truncated = true
			fmt.Fprintf(&out, "[truncated at %d of %d entries; list a subdirectory or use search to narrow the result]\n", i, len(names))
			break
		}
		out.WriteString(name)
		out.WriteByte('\n')
	}
	return Result{Output: out.String(), Truncated: truncated}, nil
}
