package permission

import (
	"fmt"
	"sync"
	"testing"
)

func TestAllowStore(t *testing.T) {
	s := NewAllowStore()
	if s.Allowed("sess_1", "edit_file", "main.go") {
		t.Fatal("empty store has a grant")
	}
	if !s.Allow("sess_1", "edit_file", "main.go", "write") {
		t.Fatal("Allow refused a write grant")
	}
	if !s.Allowed("sess_1", "edit_file", "main.go") {
		t.Fatal("grant not found")
	}
	// A different target, tool, or session asks again.
	if s.Allowed("sess_1", "edit_file", "other.go") {
		t.Error("grant leaked to another target")
	}
	if s.Allowed("sess_1", "write_file", "main.go") {
		t.Error("grant leaked to another tool")
	}
	if s.Allowed("sess_2", "edit_file", "main.go") {
		t.Error("grant leaked to another session")
	}
	// Execute grants use the same store.
	if !s.Allow("sess_1", "run_command", "go test ./...", "execute") {
		t.Fatal("Allow refused an execute grant")
	}
	if !s.Allowed("sess_1", "run_command", "go test ./...") {
		t.Error("execute grant not found")
	}

	// Dangerous, read, and unknown classes are never stored.
	for _, class := range []string{"dangerous", "read", "", "admin"} {
		if s.Allow("sess_1", "run_command", "rm -rf /", class) {
			t.Errorf("Allow accepted class %q", class)
		}
		if s.Allowed("sess_1", "run_command", "rm -rf /") {
			t.Errorf("class %q was stored", class)
		}
	}
	// Empty values are refused.
	if s.Allow("", "edit_file", "a.go", "write") || s.Allow("sess_1", "", "a.go", "write") ||
		s.Allow("sess_1", "edit_file", "", "write") {
		t.Error("Allow accepted empty session, tool, or target")
	}

	// Clear affects one session only.
	s.Clear("sess_1")
	if s.Allowed("sess_1", "edit_file", "main.go") {
		t.Error("grant survived Clear")
	}
	if err := s.Allow("sess_3", "edit_file", "a.go", "write"); !err {
		t.Fatal("Allow failed on new session")
	}
	s.ClearAll()
	if s.Allowed("sess_3", "edit_file", "a.go") {
		t.Error("grant survived ClearAll")
	}
}

func TestAllowStoreConcurrent(t *testing.T) {
	s := NewAllowStore()
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			sess := fmt.Sprintf("sess_%d", g%4)
			target := fmt.Sprintf("file_%d.go", g)
			for i := 0; i < 100; i++ {
				if !s.Allow(sess, "edit_file", target, "write") {
					t.Errorf("Allow failed")
					return
				}
				if !s.Allowed(sess, "edit_file", target) {
					t.Errorf("Allowed false right after Allow")
					return
				}
				_ = s.Allowed(fmt.Sprintf("sess_%d", (g+1)%4), "edit_file", target)
			}
		}(g)
	}
	wg.Wait()
	for g := 0; g < 16; g++ {
		sess := fmt.Sprintf("sess_%d", g%4)
		target := fmt.Sprintf("file_%d.go", g)
		if !s.Allowed(sess, "edit_file", target) {
			t.Errorf("grant (%s, %s) missing after concurrent work", sess, target)
		}
	}
}
