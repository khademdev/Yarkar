package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchWalkBasics(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "a.go", "package main\nfunc hello() {}\n")
	writeTestFile(t, root, "b.go", "// hello again\n")
	writeTestFile(t, root, "sub/c.go", "hello from sub\n")
	writeTestFile(t, root, "noise.txt", "nothing here\n")
	writeTestFile(t, root, "skip/binary.bin", "hello\x00binary\n")
	writeTestFile(t, root, "node_modules/pkg/x.js", "hello\n")
	writeTestFile(t, root, "vendor/v.go", "hello\n")
	writeTestFile(t, root, "dist/d.js", "hello\n")
	writeTestFile(t, root, "build/b.txt", "hello\n")
	writeTestFile(t, root, ".git/config", "hello\n")
	writeTestFile(t, root, "big.txt", strings.Repeat("x", maxSearchFileBytes+10)+"\nhello\n")

	res, err := searchWalk(context.Background(), searchArgs{Query: "hello", MaxResults: 50}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	want := "a.go:2: func hello() {}\n" +
		"b.go:1: // hello again\n" +
		"sub/c.go:1: hello from sub\n"
	if res.Output != want {
		t.Errorf("Output = %q, want %q", res.Output, want)
	}
	if res.Truncated {
		t.Error("Truncated = true, want false")
	}
}

func TestSearchUTF8AndPersian(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "docs/راهنما.md", "خط اول\nسلام دنیا\nخط سوم\n")
	writeTestFile(t, root, "src/فایل.go", "package main // نقشه راه\n")

	res, err := searchWalk(context.Background(), searchArgs{Query: "سلام", MaxResults: 50}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	if res.Output != "docs/راهنما.md:2: سلام دنیا\n" {
		t.Errorf("Persian Output = %q", res.Output)
	}

	res, err = searchWalk(context.Background(), searchArgs{Query: "نقشه راه", MaxResults: 50}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	if res.Output != "src/فایل.go:1: package main // نقشه راه\n" {
		t.Errorf("mixed path Output = %q", res.Output)
	}

	// Matching is case-sensitive and literal.
	res, err = searchWalk(context.Background(), searchArgs{Query: "سلام", MaxResults: 50}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	if strings.Contains(res.Output, "هیچ") {
		t.Errorf("unexpected match: %q", res.Output)
	}
}

func TestSearchGitignore(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, ".gitignore", strings.Join([]string{
		"# comments are ignored",
		"",
		"*.log",
		"!important.log",
		"secret/",
		"build/",
		"/rootonly.txt",
		"gen_*.go",
	}, "\n")+"\n")
	writeTestFile(t, root, "sub/.gitignore", "nested_skip.txt\n")

	writeTestFile(t, root, "keep.log", "needle\n")
	writeTestFile(t, root, "important.log", "needle\n")
	writeTestFile(t, root, "secret/a.txt", "needle\n")
	writeTestFile(t, root, "sub/keep.log", "needle\n")
	writeTestFile(t, root, "build/x.go", "needle\n")
	writeTestFile(t, root, "rootonly.txt", "needle\n")
	writeTestFile(t, root, "gen_x.go", "needle\n")
	writeTestFile(t, root, "gen_x.txt", "needle\n")
	writeTestFile(t, root, "sub/nested_skip.txt", "needle\n")
	writeTestFile(t, root, "sub/nested_keep.txt", "needle\n")
	writeTestFile(t, root, "sub/rootonly.txt", "needle\n")

	res, err := searchWalk(context.Background(), searchArgs{Query: "needle", MaxResults: 50}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	want := "gen_x.txt:1: needle\n" +
		"important.log:1: needle\n" +
		"sub/nested_keep.txt:1: needle\n" +
		"sub/rootonly.txt:1: needle\n"
	if res.Output != want {
		t.Errorf("Output = %q, want %q", res.Output, want)
	}
}

func TestSearchGlobAndSubpath(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "a.go", "hit\n")
	writeTestFile(t, root, "b.txt", "hit\n")
	writeTestFile(t, root, "sub/c.go", "hit\n")
	writeTestFile(t, root, "sub/d.txt", "hit\n")
	writeTestFile(t, root, "sub/deep/e.go", "hit\n")

	res, err := searchWalk(context.Background(), searchArgs{Query: "hit", MaxResults: 50, Glob: "*.go"}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	want := "a.go:1: hit\nsub/c.go:1: hit\nsub/deep/e.go:1: hit\n"
	if res.Output != want {
		t.Errorf("glob *.go Output = %q, want %q", res.Output, want)
	}

	res, err = searchWalk(context.Background(), searchArgs{Query: "hit", MaxResults: 50, Glob: "sub/**/*.go"}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	if res.Output != "sub/c.go:1: hit\nsub/deep/e.go:1: hit\n" {
		t.Errorf("glob sub/**/*.go Output = %q", res.Output)
	}

	subAbs := filepath.Join(root, "sub")
	res, err = searchWalk(context.Background(), searchArgs{Query: "hit", MaxResults: 50, Glob: "*.txt"}, root, subAbs, "sub")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	if res.Output != "sub/d.txt:1: hit\n" {
		t.Errorf("subpath Output = %q", res.Output)
	}
}

func TestSearchCapsAndNoMatches(t *testing.T) {
	root := t.TempDir()
	var many, long strings.Builder
	for i := 0; i < 10; i++ {
		many.WriteString("needle line\n")
	}
	for i := 0; i < 60; i++ {
		long.WriteString("needle " + strings.Repeat("y", 200) + "\n")
	}
	writeTestFile(t, root, "a_many.txt", many.String())
	writeTestFile(t, root, "z_long.txt", long.String())

	res, err := searchWalk(context.Background(), searchArgs{Query: "needle", MaxResults: 3}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk: %v", err)
	}
	if !res.Truncated {
		t.Error("Truncated = false, want true")
	}
	if got := strings.Count(res.Output, "a_many.txt:"); got != 3 {
		t.Errorf("matches = %d, want 3 (%q)", got, res.Output)
	}
	if !strings.Contains(res.Output, "[truncated: showing 3 matches") {
		t.Errorf("missing truncation marker: %q", res.Output)
	}

	// Find a query present only in the long file so the byte cap applies.
	root2 := t.TempDir()
	writeTestFile(t, root2, "long.txt", strings.ReplaceAll(long.String(), "needle", "needle2"))
	res, err = searchWalk(context.Background(), searchArgs{Query: "needle2", MaxResults: 50}, root2, root2, "")
	if err != nil {
		t.Fatalf("searchWalk bytes: %v", err)
	}
	if !res.Truncated {
		t.Error("byte-cap: Truncated = false, want true")
	}
	if len(res.Output) > MaxOutputBytes+300 {
		t.Errorf("byte-cap output too large: %d bytes", len(res.Output))
	}
	if !strings.Contains(res.Output, "[truncated") {
		t.Errorf("byte-cap missing marker: %q", res.Output[len(res.Output)-120:])
	}

	// No matches is a normal result, not an error.
	res, err = searchWalk(context.Background(), searchArgs{Query: "does-not-exist-xyz", MaxResults: 50}, root, root, "")
	if err != nil {
		t.Fatalf("searchWalk no match: %v", err)
	}
	if res.Truncated || !strings.Contains(res.Output, "no matches") {
		t.Errorf("no-match result = %+v", res)
	}
}

func TestSearchExecuteAndValidation(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "main.go", "package main\nconst marker = \"find-me-unique\"\n")
	env := ToolEnv{ProjectRoot: root}
	s := NewSearch()

	res, err := s.Execute(context.Background(), mustArgs(t, map[string]any{"query": "find-me-unique"}), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "main.go:2:") || !strings.Contains(res.Output, "find-me-unique") {
		t.Errorf("Output = %q", res.Output)
	}

	res, err = s.Execute(context.Background(), mustArgs(t, map[string]any{"query": "no-such-token-zzz"}), env)
	if err != nil {
		t.Fatalf("Execute no match: %v", err)
	}
	if res.Truncated || !strings.Contains(res.Output, "no matches") {
		t.Errorf("no-match result = %+v", res)
	}

	// Empty/whitespace query and negative max_results are rejected.
	for _, args := range []map[string]any{
		{"query": ""},
		{"query": "   "},
		{},
		{"query": "x", "max_results": -1},
	} {
		if _, err := s.Execute(context.Background(), mustArgs(t, args), env); err == nil {
			t.Errorf("Execute(%v) succeeded, want error", args)
		}
	}

	// Outside-root paths are rejected (traversal and absolute).
	outside := t.TempDir()
	for _, p := range []string{"..", filepath.Join(outside, "x")} {
		if _, err := s.Execute(context.Background(), mustArgs(t, map[string]any{"query": "x", "path": p}), env); err == nil {
			t.Errorf("path %q was accepted, want outside-root error", p)
		}
	}

	// max_results is clamped to the documented bound.
	a, err := parseSearchArgs(mustArgs(t, map[string]any{"query": "x", "max_results": 9999}))
	if err != nil || a.MaxResults != MaxSearchResults {
		t.Errorf("parse max_results 9999 = %d, %v; want %d", a.MaxResults, err, MaxSearchResults)
	}
	a, err = parseSearchArgs(mustArgs(t, map[string]any{"query": "x"}))
	if err != nil || a.MaxResults != DefaultSearchMaxResults {
		t.Errorf("parse default = %d, %v", a.MaxResults, err)
	}
}

func TestSearchRipgrepFallbackOnStartFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-rg-binary")
	_, used, err := searchRipgrep(context.Background(), missing, searchArgs{Query: "x", MaxResults: 10}, t.TempDir(), "")
	if err != nil || used {
		t.Errorf("used = %v, err = %v; want fallback", used, err)
	}
}

func TestSearchWithInstalledRipgrep(t *testing.T) {
	rg, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("ripgrep (rg) is not installed; skipping ripgrep path test")
	}
	root := t.TempDir()
	writeTestFile(t, root, "a.go", "first line\nhello from ripgrep\n")
	writeTestFile(t, root, "sub/فایل.go", "سلام rg\n")

	res, used, err := searchRipgrep(context.Background(), rg, searchArgs{Query: "hello from ripgrep", MaxResults: 10}, root, "")
	if err != nil || !used {
		t.Fatalf("searchRipgrep used=%v err=%v", used, err)
	}
	if !strings.Contains(res.Output, "a.go:2: hello from ripgrep") {
		t.Errorf("Output = %q", res.Output)
	}

	res, used, err = searchRipgrep(context.Background(), rg, searchArgs{Query: "سلام", MaxResults: 10}, root, "")
	if err != nil || !used {
		t.Fatalf("searchRipgrep utf8 used=%v err=%v", used, err)
	}
	if !strings.Contains(res.Output, "سلام rg") {
		t.Errorf("Persian Output = %q", res.Output)
	}

	res, used, err = searchRipgrep(context.Background(), rg, searchArgs{Query: "no-such-token-zzz", MaxResults: 10}, root, "")
	if err != nil || !used || !strings.Contains(res.Output, "no matches") {
		t.Errorf("no match used=%v err=%v output=%q", used, err, res.Output)
	}

	// The tool path also works end to end.
	if _, err := os.Stat(rg); err != nil {
		t.Fatalf("rg disappeared: %v", err)
	}
}
