// Package evals defines small, realistic bug-fix tasks and a runner that
// measures how often the Yarkar agent fixes them.
package evals

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

//go:embed testdata/tasks
var embeddedTasks embed.FS

// DefaultTimeoutSeconds is the per-task limit when neither the task nor the
// runner specifies one.
const DefaultTimeoutSeconds = 180

// Task is one bug-fix evaluation task loaded from a task directory.
type Task struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Language       string   `json:"language"`
	Prompt         string   `json:"prompt"`
	Verify         []string `json:"verify"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`

	// fsys is rooted at the task directory and holds repo/.
	fsys fs.FS
}

// DefaultTasks loads the tasks embedded in the binary.
func DefaultTasks() ([]Task, error) {
	return LoadTasks(embeddedTasks, "testdata/tasks")
}

// LoadTasks loads every task directory under dir in fsys, sorted by id.
// Hidden entries and plain files are skipped.
func LoadTasks(fsys fs.FS, dir string) ([]Task, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("evals: read tasks dir %q: %w", dir, err)
	}
	var tasks []Task
	seen := make(map[string]string)
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		sub := path.Join(dir, entry.Name())
		t, err := loadTask(fsys, sub)
		if err != nil {
			return nil, err
		}
		if prev, ok := seen[t.ID]; ok {
			return nil, fmt.Errorf("evals: duplicate task id %q in %q and %q", t.ID, prev, sub)
		}
		seen[t.ID] = sub
		tasks = append(tasks, t)
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("evals: no tasks found in %q", dir)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	return tasks, nil
}

func loadTask(fsys fs.FS, dir string) (Task, error) {
	raw, err := fs.ReadFile(fsys, path.Join(dir, "task.json"))
	if err != nil {
		return Task{}, fmt.Errorf("evals: read %s/task.json: %w", dir, err)
	}
	var t Task
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return Task{}, fmt.Errorf("evals: parse %s/task.json: %w", dir, err)
	}
	if err := validateTask(t); err != nil {
		return Task{}, fmt.Errorf("evals: %s: %w", dir, err)
	}
	repoInfo, err := fs.Stat(fsys, path.Join(dir, "repo"))
	if err != nil || !repoInfo.IsDir() {
		return Task{}, fmt.Errorf("evals: %s: missing repo/ fixture directory", dir)
	}
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		return Task{}, fmt.Errorf("evals: open %s: %w", dir, err)
	}
	t.fsys = sub
	return t, nil
}

func validateTask(t Task) error {
	if strings.TrimSpace(t.ID) == "" {
		return errors.New("id is required")
	}
	if strings.ContainsAny(t.ID, " \t\r\n/\\") {
		return fmt.Errorf("id %q must not contain spaces or path separators", t.ID)
	}
	if strings.TrimSpace(t.Title) == "" {
		return fmt.Errorf("task %q: title is required", t.ID)
	}
	if strings.TrimSpace(t.Language) == "" {
		return fmt.Errorf("task %q: language is required", t.ID)
	}
	if strings.TrimSpace(t.Prompt) == "" {
		return fmt.Errorf("task %q: prompt is required", t.ID)
	}
	if len(t.Verify) == 0 || strings.TrimSpace(t.Verify[0]) == "" {
		return fmt.Errorf("task %q: verify command is required", t.ID)
	}
	if t.TimeoutSeconds < 0 {
		return fmt.Errorf("task %q: timeout_seconds must not be negative", t.ID)
	}
	return nil
}
