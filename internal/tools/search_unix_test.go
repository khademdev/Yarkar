//go:build unix

package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakeRG(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake-rg")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatalf("write fake rg: %v", err)
	}
	return p
}

func TestSearchRipgrepInjectedRunner(t *testing.T) {
	root := t.TempDir()
	okBin := writeFakeRG(t, "echo './a.go:1: hello from fake'\necho 'sub/b.go:3: second hit'\nexit 0\n")
	res, used, err := searchRipgrep(context.Background(), okBin, searchArgs{Query: "hello", MaxResults: 10}, root, "")
	if err != nil || !used {
		t.Fatalf("used=%v err=%v, want used", used, err)
	}
	want := "a.go:1: hello from fake\nsub/b.go:3: second hit\n"
	if res.Output != want {
		t.Errorf("Output = %q, want %q", res.Output, want)
	}

	// Exit code 2 means ripgrep failed; the caller falls back.
	failBin := writeFakeRG(t, "echo 'boom' >&2\nexit 2\n")
	if _, used, err := searchRipgrep(context.Background(), failBin, searchArgs{Query: "x", MaxResults: 10}, root, ""); err != nil || used {
		t.Errorf("failing rg used=%v err=%v, want fallback", used, err)
	}

	// Result cap stops reading and marks truncation.
	manyBin := writeFakeRG(t, "i=0\nwhile [ $i -lt 10 ]; do echo \"./a.go:$((i+1)): hit $i\"; i=$((i+1)); done\n")
	res, used, err = searchRipgrep(context.Background(), manyBin, searchArgs{Query: "hit", MaxResults: 2}, root, "")
	if err != nil || !used {
		t.Fatalf("many used=%v err=%v", used, err)
	}
	if !res.Truncated || strings.Count(res.Output, "a.go:") != 2 || !strings.Contains(res.Output, "[truncated") {
		t.Errorf("capped result = %+v", res)
	}
}
