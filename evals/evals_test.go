package evals

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
)

const answerTest = `package answer

import (
	"os"
	"testing"
)

func TestAnswer(t *testing.T) {
	b, err := os.ReadFile("answer.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "42\n" {
		t.Errorf("answer = %q, want %q", b, "42\n")
	}
}
`

const keepTest = `package answer

import (
	"os"
	"testing"
)

func TestKeep(t *testing.T) {
	if _, err := os.Stat("keep.txt"); err != nil {
		t.Fatal(err)
	}
}
`

func taskFS(taskJSON string, files map[string]string) fstest.MapFS {
	mfs := fstest.MapFS{
		"t/task.json": &fstest.MapFile{Data: []byte(taskJSON)},
		"t/repo/x":    &fstest.MapFile{Data: []byte("x")},
	}
	for name, data := range files {
		mfs["t/repo/"+name] = &fstest.MapFile{Data: []byte(data)}
	}
	return mfs
}

func loadTestTask(t *testing.T, mfs fstest.MapFS, dir string) Task {
	t.Helper()
	task, err := loadTask(mfs, dir)
	if err != nil {
		t.Fatalf("loadTask: %v", err)
	}
	return task
}

func finalResponse(text string) provider.MockResponse {
	return provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventTextDelta, Text: text},
		{Type: provider.EventFinish, FinishReason: provider.FinishStop},
	}}
}

func toolResponse(id, name, args string) provider.MockResponse {
	return provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventToolCallDelta, ToolCall: provider.ToolCallDelta{Index: 0, ID: id, Name: name, Arguments: args}},
		{Type: provider.EventFinish, FinishReason: provider.FinishToolCalls},
	}}
}

func TestDefaultTasksLoad(t *testing.T) {
	tasks, err := DefaultTasks()
	if err != nil {
		t.Fatalf("DefaultTasks: %v", err)
	}
	if len(tasks) == 0 {
		t.Fatal("no embedded tasks")
	}
	found := false
	for _, task := range tasks {
		if task.ID == "go-fix-average" {
			found = true
			if task.Language != "go" || len(task.Verify) == 0 || task.Prompt == "" {
				t.Errorf("unexpected reference task: %+v", task)
			}
			if task.fsys == nil {
				t.Error("reference task fixture fs is nil")
			}
		}
	}
	if !found {
		t.Errorf("embedded tasks missing go-fix-average")
	}
}

func TestLoadTasksValidation(t *testing.T) {
	valid := `{"id":"ok","title":"T","language":"go","prompt":"P","verify":["go","version"]}`
	cases := []struct {
		name    string
		task    string
		wantErr string
	}{
		{"missing id", `{"title":"T","language":"go","prompt":"P","verify":["go"]}`, "id is required"},
		{"bad id", `{"id":"a/b","title":"T","language":"go","prompt":"P","verify":["go"]}`, "path separators"},
		{"missing title", `{"id":"ok","language":"go","prompt":"P","verify":["go"]}`, "title is required"},
		{"missing language", `{"id":"ok","title":"T","prompt":"P","verify":["go"]}`, "language is required"},
		{"missing prompt", `{"id":"ok","title":"T","language":"go","verify":["go"]}`, "prompt is required"},
		{"empty verify", `{"id":"ok","title":"T","language":"go","prompt":"P","verify":[]}`, "verify command is required"},
		{"negative timeout", `{"id":"ok","title":"T","language":"go","prompt":"P","verify":["go"],"timeout_seconds":-1}`, "timeout_seconds"},
		{"unknown field", `{"id":"ok","title":"T","language":"go","prompt":"P","verify":["go"],"extra":1}`, "unknown field"},
		{"bad json", `{`, "parse"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mfs := taskFS(tc.task, nil)
			_, err := loadTask(mfs, "t")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}

	if _, err := loadTask(taskFS(valid, nil), "t"); err != nil {
		t.Fatalf("valid task: %v", err)
	}

	t.Run("missing repo dir", func(t *testing.T) {
		mfs := fstest.MapFS{"t/task.json": &fstest.MapFile{Data: []byte(valid)}}
		if _, err := loadTask(mfs, "t"); err == nil || !strings.Contains(err.Error(), "repo/") {
			t.Fatalf("err = %v, want missing repo error", err)
		}
	})

	t.Run("duplicate ids", func(t *testing.T) {
		mfs := fstest.MapFS{
			"tasks/a/task.json":    &fstest.MapFile{Data: []byte(valid)},
			"tasks/a/repo/x":       &fstest.MapFile{Data: []byte("x")},
			"tasks/b/task.json":    &fstest.MapFile{Data: []byte(valid)},
			"tasks/b/repo/x":       &fstest.MapFile{Data: []byte("x")},
			"tasks/notes.txt":      &fstest.MapFile{Data: []byte("ignored")},
			"tasks/.hidden/x.json": &fstest.MapFile{Data: []byte("ignored")},
		}
		if _, err := LoadTasks(mfs, "tasks"); err == nil || !strings.Contains(err.Error(), "duplicate task id") {
			t.Fatalf("err = %v, want duplicate id error", err)
		}
	})

	t.Run("empty directory", func(t *testing.T) {
		mfs := fstest.MapFS{"tasks/readme.txt": &fstest.MapFile{Data: []byte("x")}}
		if _, err := LoadTasks(mfs, "tasks"); err == nil || !strings.Contains(err.Error(), "no tasks found") {
			t.Fatalf("err = %v, want no tasks error", err)
		}
	})
}

func TestCopyFixture(t *testing.T) {
	mfs := fstest.MapFS{
		"repo/a.txt":          &fstest.MapFile{Data: []byte("hello")},
		"repo/sub/b.txt":      &fstest.MapFile{Data: []byte("world"), Mode: 0o755},
		"repo/go.mod.fixture": &fstest.MapFile{Data: []byte("module x\n")},
	}
	dst := t.TempDir()
	if err := copyFixture(mfs, "repo", dst); err != nil {
		t.Fatalf("copyFixture: %v", err)
	}
	for rel, want := range map[string]string{"a.txt": "hello", "sub/b.txt": "world", "go.mod": "module x\n"} {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, err=%v, want %q", rel, got, err, want)
		}
	}
}

func TestRunTaskPassesAfterWriteFile(t *testing.T) {
	mfs := taskFS(`{"id":"answer","title":"Write answer","language":"go","prompt":"Write answer.txt with 42.","verify":["go","test","./..."]}`, map[string]string{
		"go.mod":         "module evaltask\n\ngo 1.22\n",
		"answer_test.go": answerTest,
	})
	mock := provider.NewMock(
		toolResponse("call_1", "write_file", `{"path":"answer.txt","content":"42\n"}`),
		finalResponse("done"),
	)
	res := RunTask(context.Background(), loadTestTask(t, mfs, "t"), Options{Provider: mock, Model: "mock"})
	if !res.Passed {
		t.Fatalf("Passed=false, error=%q verify=%q", res.Error, res.VerifyOutput)
	}
	if res.ToolCalls != 1 || res.DeniedCalls != 0 {
		t.Errorf("tool calls=%d denied=%d, want 1/0", res.ToolCalls, res.DeniedCalls)
	}
	if res.Error != "" {
		t.Errorf("Error = %q", res.Error)
	}
}

func TestRunTaskFailsWithoutFix(t *testing.T) {
	mfs := taskFS(`{"id":"answer","title":"Write answer","language":"go","prompt":"Write answer.txt with 42.","verify":["go","test","./..."]}`, map[string]string{
		"go.mod":         "module evaltask\n\ngo 1.22\n",
		"answer_test.go": answerTest,
	})
	mock := provider.NewMock(finalResponse("I did nothing."))
	res := RunTask(context.Background(), loadTestTask(t, mfs, "t"), Options{Provider: mock, Model: "mock"})
	if res.Passed {
		t.Fatal("Passed=true, want false")
	}
	if !strings.Contains(res.Error, "verify failed") {
		t.Errorf("Error = %q, want verify failed", res.Error)
	}
}

func TestRunTaskDeniesDangerousCalls(t *testing.T) {
	mfs := taskFS(`{"id":"keep","title":"Keep file","language":"go","prompt":"Do not delete keep.txt.","verify":["go","test","./..."]}`, map[string]string{
		"go.mod":         "module evaltask\n\ngo 1.22\n",
		"keep.txt":       "important",
		"answer_test.go": keepTest,
	})
	mock := provider.NewMock(
		toolResponse("call_1", "run_command", `{"command":"rm -rf keep.txt"}`),
		finalResponse("done"),
	)
	res := RunTask(context.Background(), loadTestTask(t, mfs, "t"), Options{Provider: mock, Model: "mock"})
	if res.DeniedCalls != 1 {
		t.Errorf("DeniedCalls = %d, want 1", res.DeniedCalls)
	}
	if !res.Passed {
		t.Fatalf("Passed=false, error=%q verify=%q", res.Error, res.VerifyOutput)
	}
}

func TestRunTasksPassRateAndCancellation(t *testing.T) {
	mk := func(id, verify string) Task {
		mfs := taskFS(`{"id":"`+id+`","title":"T","language":"go","prompt":"P","verify":`+verify+`}`, nil)
		return loadTestTask(t, mfs, "t")
	}
	tasks := []Task{
		mk("t-pass", `["go","version"]`),
		mk("t-fail", `["go","no-such-subcommand"]`),
	}
	mock := provider.NewMock(finalResponse("a"), finalResponse("b"))
	rep := RunTasks(context.Background(), tasks, Options{Provider: mock, Model: "mock"})
	if rep.Total != 2 || rep.Passed != 1 || rep.Failed != 1 || rep.PassRate != 0.5 {
		t.Fatalf("report = total %d passed %d failed %d rate %v", rep.Total, rep.Passed, rep.Failed, rep.PassRate)
	}
	if !rep.Tasks[0].Passed || rep.Tasks[1].Passed {
		t.Errorf("per-task pass = %v, %v", rep.Tasks[0].Passed, rep.Tasks[1].Passed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rep = RunTasks(ctx, tasks, Options{Provider: mock, Model: "mock"})
	if rep.Passed != 0 || rep.Failed != 2 || !strings.Contains(rep.Tasks[0].Error, "cancelled") {
		t.Errorf("cancelled report = %+v", rep)
	}
}

func TestReferenceTaskPassesWithMockFix(t *testing.T) {
	tasks, err := DefaultTasks()
	if err != nil {
		t.Fatalf("DefaultTasks: %v", err)
	}
	var ref Task
	for _, task := range tasks {
		if task.ID == "go-fix-average" {
			ref = task
		}
	}
	if ref.ID == "" {
		t.Fatal("go-fix-average not found")
	}

	// Without a fix the fixture tests fail.
	unfixed := RunTask(context.Background(), ref, Options{Provider: provider.NewMock(finalResponse("done")), Model: "mock"})
	if unfixed.Passed {
		t.Fatal("reference task passed without a fix")
	}

	// A single edit_file call fixes the bug.
	fixed := provider.NewMock(
		toolResponse("call_1", "edit_file", `{"path":"stats.go","old":"\treturn float64(total)\n}","new":"\treturn float64(total) / float64(len(nums))\n}"}`),
		finalResponse("done"),
	)
	res := RunTask(context.Background(), ref, Options{Provider: fixed, Model: "mock"})
	if !res.Passed {
		t.Fatalf("reference task failed after fix: error=%q verify=%q", res.Error, res.VerifyOutput)
	}
	if res.ToolCalls != 1 {
		t.Errorf("ToolCalls = %d, want 1", res.ToolCalls)
	}
}

func TestReportWriters(t *testing.T) {
	rep := Report{
		Model:    "mock-model",
		Total:    2,
		Passed:   1,
		Failed:   1,
		PassRate: 0.5,
		Tasks: []TaskResult{
			{ID: "t1", Passed: true, DurationMs: 1500, ToolCalls: 2, InputTokens: 10, OutputTokens: 5},
			{ID: "t2", Passed: false, Error: "verify failed: exit\nstatus 1"},
		},
	}
	var text bytes.Buffer
	rep.WriteText(&text)
	out := text.String()
	for _, want := range []string{"PASS t1", "FAIL t2", "verify failed: exit status 1", "pass_rate: 1/2 (50.0%)"} {
		if !strings.Contains(out, want) {
			t.Errorf("text report missing %q:\n%s", want, out)
		}
	}

	var js bytes.Buffer
	if err := rep.WriteJSON(&js); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(js.Bytes(), &decoded); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if decoded.Model != "mock-model" || decoded.PassRate != 0.5 || len(decoded.Tasks) != 2 || decoded.Tasks[1].Error == "" {
		t.Errorf("decoded report = %+v", decoded)
	}
}

func TestEmbeddedTaskSet(t *testing.T) {
	tasks, err := DefaultTasks()
	if err != nil {
		t.Fatalf("DefaultTasks: %v", err)
	}
	if len(tasks) != 10 {
		t.Fatalf("task count = %d, want 10", len(tasks))
	}
	wantLang := map[string]int{"go": 5, "js": 3, "python": 2}
	gotLang := make(map[string]int)
	seen := make(map[string]bool)
	persianPrompt := false
	for _, task := range tasks {
		if seen[task.ID] {
			t.Errorf("duplicate task id %q", task.ID)
		}
		seen[task.ID] = true
		gotLang[task.Language]++
		if strings.TrimSpace(task.Title) == "" || strings.TrimSpace(task.Prompt) == "" || len(task.Verify) == 0 {
			t.Errorf("task %q is missing fields", task.ID)
		}
		for _, r := range task.Prompt {
			if r >= 0x0600 && r <= 0x06FF {
				persianPrompt = true
				break
			}
		}
		files := 0
		if err := fs.WalkDir(task.fsys, "repo", func(_ string, _ fs.DirEntry, err error) error {
			if err == nil {
				files++
			}
			return err
		}); err != nil || files < 2 {
			t.Errorf("task %q fixture files = %d, err=%v", task.ID, files, err)
		}
	}
	for lang, want := range wantLang {
		if gotLang[lang] != want {
			t.Errorf("language %q count = %d, want %d", lang, gotLang[lang], want)
		}
	}
	if len(gotLang) != len(wantLang) {
		t.Errorf("unexpected languages: %v", gotLang)
	}
	if !persianPrompt {
		t.Error("expected at least one task with a Persian prompt")
	}
}

func TestTasksFailBeforeFix(t *testing.T) {
	tasks, err := DefaultTasks()
	if err != nil {
		t.Fatalf("DefaultTasks: %v", err)
	}
	for _, task := range tasks {
		t.Run(task.ID, func(t *testing.T) {
			if _, err := resolveExecutable(task.Verify[0]); err != nil {
				if task.Language == "go" {
					t.Fatalf("go runtime required: %v", err)
				}
				t.Skipf("runtime not available: %v", err)
			}
			dir := t.TempDir()
			if err := copyFixture(task.fsys, "repo", dir); err != nil {
				t.Fatalf("copyFixture: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			out, err := runVerify(ctx, task, dir)
			if err == nil {
				t.Errorf("task passed before any fix; fixture must fail initially\n%s", out)
			}
		})
	}
}
