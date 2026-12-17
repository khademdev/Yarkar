package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store, dir
}

func TestCreateAndGet(t *testing.T) {
	store, dir := newTestStore(t)
	project := t.TempDir()

	sess, err := store.Create(project, "Fix the login bug")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(sess.ID, "sess_") || len(sess.ID) != len("sess_")+26 {
		t.Errorf("ID = %q, want sess_ + 26 base32 chars", sess.ID)
	}
	if sess.Title != "Fix the login bug" {
		t.Errorf("Title = %q", sess.Title)
	}
	absProject, err := filepath.Abs(project)
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	if sess.ProjectRoot != absProject {
		t.Errorf("ProjectRoot = %q, want %q", sess.ProjectRoot, absProject)
	}
	if sess.SchemaVersion != SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", sess.SchemaVersion, SchemaVersion)
	}
	if sess.CreatedAt.IsZero() || !sess.CreatedAt.Equal(sess.UpdatedAt) {
		t.Errorf("timestamps: created=%v updated=%v", sess.CreatedAt, sess.UpdatedAt)
	}
	if sess.ActiveRunID != nil {
		t.Errorf("ActiveRunID = %v, want nil", *sess.ActiveRunID)
	}
	if sess.CreatedAt.Location() != time.UTC {
		t.Errorf("CreatedAt location = %v, want UTC", sess.CreatedAt.Location())
	}

	info, err := os.Stat(filepath.Join(dir, sess.ID+".jsonl"))
	if err != nil {
		t.Fatalf("stat session file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %o, want 600", info.Mode().Perm())
	}

	got, err := store.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != sess.ID || got.Title != sess.Title || got.ProjectRoot != sess.ProjectRoot {
		t.Errorf("Get = %+v, want %+v", got, sess)
	}
	if !got.CreatedAt.Equal(sess.CreatedAt) {
		t.Errorf("Get CreatedAt = %v, want %v", got.CreatedAt, sess.CreatedAt)
	}
}

func TestCreateDefaultTitleAndTruncation(t *testing.T) {
	store, _ := newTestStore(t)
	project := t.TempDir()

	sess, err := store.Create(project, "   ")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sess.Title != DefaultTitle {
		t.Errorf("Title = %q, want %q", sess.Title, DefaultTitle)
	}
	if _, err := store.Create(project, ""); err != nil {
		t.Fatalf("Create empty title: %v", err)
	}

	long := strings.Repeat("ب", maxTitleRunes+50)
	sess, err = store.Create(project, "  "+long+"  ")
	if err != nil {
		t.Fatalf("Create long title: %v", err)
	}
	if got := len([]rune(sess.Title)); got != maxTitleRunes {
		t.Errorf("long title runes = %d, want %d", got, maxTitleRunes)
	}

	if _, err := store.Create("  ", "t"); err == nil {
		t.Error("expected error for empty project root")
	}
}

func TestAppendEventAssignsSeqAndFilters(t *testing.T) {
	store, _ := newTestStore(t)
	sess, err := store.Create(t.TempDir(), "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	ev1, err := store.AppendEvent(sess.ID, "user.message", json.RawMessage(`{"message_id":"msg_1","text":"سلام"}`))
	if err != nil {
		t.Fatalf("AppendEvent 1: %v", err)
	}
	ev2, err := store.AppendEvent(sess.ID, "run.started", json.RawMessage(`{"run_id":"run_1","assistant_message_id":"msg_2"}`))
	if err != nil {
		t.Fatalf("AppendEvent 2: %v", err)
	}
	ev3, err := store.AppendEvent(sess.ID, "run.completed", nil)
	if err != nil {
		t.Fatalf("AppendEvent 3: %v", err)
	}
	if ev1.Seq != 1 || ev2.Seq != 2 || ev3.Seq != 3 {
		t.Errorf("seqs = %d,%d,%d, want 1,2,3", ev1.Seq, ev2.Seq, ev3.Seq)
	}
	if ev1.SchemaVersion != SchemaVersion {
		t.Errorf("SchemaVersion = %d", ev1.SchemaVersion)
	}
	if string(ev3.Data) != `{}` {
		t.Errorf("nil data stored as %q, want {}", ev3.Data)
	}
	if !ev2.TS.After(ev1.TS) && !ev2.TS.Equal(ev1.TS) {
		t.Errorf("timestamps not monotonic: %v then %v", ev1.TS, ev2.TS)
	}

	all, err := store.Events(sess.ID, 0)
	if err != nil {
		t.Fatalf("Events 0: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("Events(0) = %d, want 3", len(all))
	}
	after1, err := store.Events(sess.ID, 1)
	if err != nil {
		t.Fatalf("Events 1: %v", err)
	}
	if len(after1) != 2 || after1[0].Seq != 2 || after1[1].Seq != 3 {
		t.Errorf("Events(1) = %+v", after1)
	}
	after3, err := store.Events(sess.ID, 3)
	if err != nil {
		t.Fatalf("Events 3: %v", err)
	}
	if len(after3) != 0 {
		t.Errorf("Events(3) = %d events, want 0", len(after3))
	}
}

func TestAppendEventValidation(t *testing.T) {
	store, _ := newTestStore(t)
	sess, err := store.Create(t.TempDir(), "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.AppendEvent(sess.ID, "", json.RawMessage(`{}`)); err == nil {
		t.Error("expected error for empty event type")
	}
	if _, err := store.AppendEvent(sess.ID, "user.message", json.RawMessage(`{bad`)); err == nil {
		t.Error("expected error for invalid JSON data")
	}
	if _, err := store.AppendEvent("sess_missing", "user.message", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing session err = %v, want ErrNotFound", err)
	}
}

func TestReplayAfterReopen(t *testing.T) {
	store, dir := newTestStore(t)
	project := t.TempDir()
	sess, err := store.Create(project, "Replay test")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.AppendEvent(sess.ID, "user.message", json.RawMessage(`{"text":"hi"}`)); err != nil {
		t.Fatalf("append: %v", err)
	}
	if _, err := store.AppendEvent(sess.ID, "run.started", json.RawMessage(`{"run_id":"run_a"}`)); err != nil {
		t.Fatalf("append: %v", err)
	}

	reopened, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore reopen: %v", err)
	}
	got, err := reopened.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	if got.ActiveRunID == nil || *got.ActiveRunID != "run_a" {
		t.Fatalf("ActiveRunID = %v, want run_a", got.ActiveRunID)
	}
	if !got.UpdatedAt.After(got.CreatedAt) {
		t.Errorf("UpdatedAt = %v, want after CreatedAt %v", got.UpdatedAt, got.CreatedAt)
	}

	if _, err := reopened.AppendEvent(sess.ID, "run.completed", json.RawMessage(`{"run_id":"run_a"}`)); err != nil {
		t.Fatalf("append complete: %v", err)
	}
	got, err = reopened.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ActiveRunID != nil {
		t.Errorf("ActiveRunID = %v, want nil after run.completed", *got.ActiveRunID)
	}
	events, err := reopened.Events(sess.ID, 0)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(events) != 3 || events[0].Seq != 1 || events[2].Type != "run.completed" {
		t.Errorf("events = %+v", events)
	}
}

func TestActiveRunReplayRules(t *testing.T) {
	store, _ := newTestStore(t)
	sess, err := store.Create(t.TempDir(), "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	appendEv := func(typ, data string) {
		t.Helper()
		if _, err := store.AppendEvent(sess.ID, typ, json.RawMessage(data)); err != nil {
			t.Fatalf("append %s: %v", typ, err)
		}
	}
	active := func() *string {
		t.Helper()
		got, err := store.Get(sess.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		return got.ActiveRunID
	}

	appendEv("run.started", `{"run_id":"run_1"}`)
	if id := active(); id == nil || *id != "run_1" {
		t.Fatalf("ActiveRunID = %v, want run_1", id)
	}
	// A terminal event for a different run must not clear the active run.
	appendEv("run.failed", `{"run_id":"run_other"}`)
	if id := active(); id == nil || *id != "run_1" {
		t.Fatalf("ActiveRunID = %v, want run_1", id)
	}
	appendEv("run.cancelled", `{"run_id":"run_1"}`)
	if id := active(); id != nil {
		t.Fatalf("ActiveRunID = %v, want nil", *id)
	}
	appendEv("run.started", `{"run_id":"run_2"}`)
	appendEv("run.completed", `{"run_id":"run_2"}`)
	if id := active(); id != nil {
		t.Fatalf("ActiveRunID = %v, want nil", *id)
	}
}

func TestListOrderAndFiltering(t *testing.T) {
	store, dir := newTestStore(t)
	project := t.TempDir()
	older, err := store.Create(project, "older")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	newer, err := store.Create(project, "newer")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Touch the older session so it becomes the newest by updated_at.
	time.Sleep(2 * time.Millisecond)
	if _, err := store.AppendEvent(older.ID, "user.message", json.RawMessage(`{"text":"x"}`)); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	list, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("List = %d sessions, want 2", len(list))
	}
	if list[0].ID != older.ID || list[1].ID != newer.ID {
		t.Errorf("order = %s, %s; want older then newer", list[0].ID, list[1].ID)
	}

	// Non-jsonl files and directories are ignored.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "ignored.jsonl"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	list, err = store.List()
	if err != nil || len(list) != 2 {
		t.Errorf("List after noise = %d, err=%v", len(list), err)
	}
}

func TestListEmpty(t *testing.T) {
	store, _ := newTestStore(t)
	list, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("List = %d sessions, want 0", len(list))
	}
}

func TestInvalidIDsCannotEscape(t *testing.T) {
	store, dir := newTestStore(t)
	outside := filepath.Join(filepath.Dir(dir), "sess_outside.jsonl")
	if err := os.WriteFile(outside, []byte(`{"schema_version":1,"seq":0,"ts":"2026-01-01T00:00:00Z","type":"session.created","data":{"title":"x","project_root":"/tmp"}}`+"\n"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })

	bad := []string{
		"",
		"sess_",
		"../sess_outside",
		"sess_../sess_outside",
		"sess_..\\outside",
		"sess_a/b",
		"sess_" + strings.Repeat("A", 60),
		"sess_bad.dot",
		"other_ABCDEFGHIJKLMNOPQRSTUVWXYZ",
	}
	for _, id := range bad {
		if _, err := store.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) err = %v, want ErrNotFound", id, err)
		}
		if _, err := store.Events(id, 0); !errors.Is(err, ErrNotFound) {
			t.Errorf("Events(%q) err = %v, want ErrNotFound", id, err)
		}
		if _, err := store.AppendEvent(id, "user.message", nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("AppendEvent(%q) err = %v, want ErrNotFound", id, err)
		}
	}
}

func TestMissingSession(t *testing.T) {
	store, _ := newTestStore(t)
	if _, err := store.Get("sess_AAAAAAAAAAAAAAAAAAAAAAAAAA"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get missing err = %v, want ErrNotFound", err)
	}
}

func TestCorruptedFiles(t *testing.T) {
	validHeader := `{"schema_version":1,"seq":0,"ts":"2026-01-01T00:00:00Z","type":"session.created","data":{"title":"t","project_root":"/tmp/p"}}`

	cases := map[string]struct {
		content string
		want    string
	}{
		"empty file":      {"", "empty"},
		"malformed json":  {validHeader + "\n{not json}\n", "malformed JSON"},
		"blank line":      {validHeader + "\n\n", "empty line"},
		"bad schema":      {`{"schema_version":2,"seq":0,"ts":"2026-01-01T00:00:00Z","type":"session.created","data":{"title":"t","project_root":"/tmp/p"}}` + "\n", "unsupported schema_version"},
		"bad header type": {`{"schema_version":1,"seq":0,"ts":"2026-01-01T00:00:00Z","type":"other","data":{"title":"t","project_root":"/tmp/p"}}` + "\n", "first record must be"},
		"missing root":    {`{"schema_version":1,"seq":0,"ts":"2026-01-01T00:00:00Z","type":"session.created","data":{"title":"t"}}` + "\n", "project_root"},
		"seq not increasing": {validHeader + "\n" +
			`{"schema_version":1,"seq":2,"ts":"2026-01-01T00:00:01Z","type":"user.message","data":{}}` + "\n" +
			`{"schema_version":1,"seq":2,"ts":"2026-01-01T00:00:02Z","type":"user.message","data":{}}` + "\n", "not greater"},
		"zero seq event": {validHeader + "\n" +
			`{"schema_version":1,"seq":0,"ts":"2026-01-01T00:00:01Z","type":"user.message","data":{}}` + "\n", "not greater"},
		"missing type": {validHeader + "\n" +
			`{"schema_version":1,"seq":1,"ts":"2026-01-01T00:00:01Z","data":{}}` + "\n", "missing type"},
		"missing ts": {`{"schema_version":1,"seq":0,"type":"session.created","data":{"title":"t","project_root":"/tmp/p"}}` + "\n", "missing ts"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			store, dir := newTestStore(t)
			id := "sess_AAAAAAAAAAAAAAAAAAAAAAAAAA"
			if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(tc.content), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			_, err := store.Get(id)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestConcurrentAppends(t *testing.T) {
	store, _ := newTestStore(t)
	sess, err := store.Create(t.TempDir(), "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			data := json.RawMessage(fmt.Sprintf(`{"n":%d}`, i))
			if _, err := store.AppendEvent(sess.ID, "user.message", data); err != nil {
				errs <- err
			}
			if _, err := store.Get(sess.ID); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent operation failed: %v", err)
	}

	events, err := store.Events(sess.ID, 0)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(events) != n {
		t.Fatalf("events = %d, want %d", len(events), n)
	}
	seen := make(map[int64]bool, n)
	for i, ev := range events {
		if ev.Seq != int64(i+1) {
			t.Errorf("events[%d].Seq = %d, want %d", i, ev.Seq, i+1)
		}
		if seen[ev.Seq] {
			t.Errorf("duplicate seq %d", ev.Seq)
		}
		seen[ev.Seq] = true
	}
}

func TestDeriveTitle(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"trim and collapse spaces", "  سلام   دنیا  ", "سلام دنیا"},
		{"newlines and tabs", "خط اول\nخط دوم\tبا تب", "خط اول خط دوم با تب"},
		{"windows newlines", "خط اول\r\nخط دوم", "خط اول خط دوم"},
		{"empty", "", DefaultTitle},
		{"only whitespace", " \n\t \r\n", DefaultTitle},
		{"preserves zwnj", "برنامه\u200cنویسی", "برنامه\u200cنویسی"},
		{"long input capped", strings.Repeat("ب", maxTitleRunes+25), strings.Repeat("ب", maxTitleRunes)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DeriveTitle(tc.text)
			if got != tc.want {
				t.Errorf("DeriveTitle(%q) = %q, want %q", tc.text, got, tc.want)
			}
			if len([]rune(got)) > maxTitleRunes {
				t.Errorf("DeriveTitle(%q) has %d runes, want <= %d", tc.text, len([]rune(got)), maxTitleRunes)
			}
		})
	}
}

func TestTitleFromFirstUserMessageOnReplay(t *testing.T) {
	store, dir := newTestStore(t)
	sess, err := store.Create(t.TempDir(), "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.AppendEvent(sess.ID, "user.message", json.RawMessage(`{"message_id":"msg_1","text":"  سلام\n  دنیا  "}`)); err != nil {
		t.Fatalf("append first message: %v", err)
	}
	got, err := store.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != "سلام دنیا" {
		t.Errorf("Title = %q, want %q", got.Title, "سلام دنیا")
	}
	if !got.UpdatedAt.After(got.CreatedAt) {
		t.Errorf("UpdatedAt = %v, want after CreatedAt %v", got.UpdatedAt, got.CreatedAt)
	}
	// No synthetic event is added: the event stream still starts at seq 1.
	events, err := store.Events(sess.ID, 0)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(events) != 1 || events[0].Seq != 1 || events[0].Type != "user.message" {
		t.Errorf("events = %+v, want only user.message at seq 1", events)
	}
	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].Title != "سلام دنیا" {
		t.Errorf("List = %+v, err = %v; want title %q", list, err, "سلام دنیا")
	}

	// The title survives reopening the store and does not change on later messages.
	if _, err := store.AppendEvent(sess.ID, "user.message", json.RawMessage(`{"message_id":"msg_2","text":"پیام دوم"}`)); err != nil {
		t.Fatalf("append second message: %v", err)
	}
	reopened, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore reopen: %v", err)
	}
	got, err = reopened.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	if got.Title != "سلام دنیا" {
		t.Errorf("Title after reopen and second message = %q, want %q", got.Title, "سلام دنیا")
	}
}

func TestTitleFirstMessageOnlyEvenIfEmpty(t *testing.T) {
	store, _ := newTestStore(t)
	sess, err := store.Create(t.TempDir(), "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.AppendEvent(sess.ID, "user.message", json.RawMessage(`{"message_id":"msg_1","text":"   "}`)); err != nil {
		t.Fatalf("append first message: %v", err)
	}
	if _, err := store.AppendEvent(sess.ID, "user.message", json.RawMessage(`{"message_id":"msg_2","text":"پیام دوم"}`)); err != nil {
		t.Fatalf("append second message: %v", err)
	}
	got, err := store.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != DefaultTitle {
		t.Errorf("Title = %q, want %q (only the first user message counts)", got.Title, DefaultTitle)
	}
}

func TestExplicitTitleIgnoredDerivation(t *testing.T) {
	store, dir := newTestStore(t)
	sess, err := store.Create(t.TempDir(), "Fix login")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.AppendEvent(sess.ID, "user.message", json.RawMessage(`{"message_id":"msg_1","text":"سلام"}`)); err != nil {
		t.Fatalf("append: %v", err)
	}
	got, err := store.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != "Fix login" {
		t.Errorf("Title = %q, want explicit title unchanged", got.Title)
	}
	reopened, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore reopen: %v", err)
	}
	got, err = reopened.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	if got.Title != "Fix login" {
		t.Errorf("Title after reopen = %q, want explicit title unchanged", got.Title)
	}
}
