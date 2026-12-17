//go:build unix

package tools

import (
	"context"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestRunCommandTimeoutKillsChildProcess verifies that a timed-out command
// does not leave child processes behind.
func TestRunCommandTimeoutKillsChildProcess(t *testing.T) {
	_, err := NewRunCommand().Execute(context.Background(),
		mustArgs(t, map[string]any{"command": "sleep 30 & echo $!; wait", "timeout_seconds": 1}),
		ToolEnv{ProjectRoot: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v, want timeout error", err)
	}
	idx := strings.Index(err.Error(), "output so far:")
	if idx < 0 {
		t.Fatalf("timeout error has no partial output: %q", err)
	}
	fields := strings.Fields(err.Error()[idx+len("output so far:"):])
	if len(fields) == 0 {
		t.Fatalf("no child pid in output: %q", err)
	}
	pid, perr := strconv.Atoi(fields[0])
	if perr != nil || pid <= 0 {
		t.Fatalf("child pid %q: %v", fields[0], perr)
	}

	deadline := time.Now().Add(3 * time.Second)
	for !processGone(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("child process %d is still alive after timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// processGone reports whether pid no longer runs. A zombie counts as gone
// because the process is dead and only waits to be reaped.
func processGone(pid int) bool {
	if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
		return true
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		// No /proc (for example macOS): rely on kill(0) alone.
		return false
	}
	s := string(data)
	closeIdx := strings.LastIndexByte(s, ')')
	return closeIdx >= 0 && closeIdx+2 < len(s) && s[closeIdx+2] == 'Z'
}
