package permission

import (
	"strings"
	"testing"
)

func FuzzNormalizeCommand(f *testing.F) {
	for _, seed := range []string{
		"",
		"ls -la",
		"rm -rf build",
		"rm\t-rf\tbuild",
		"git push --force origin main",
		"echo hi > /etc/passwd",
		"cat ~/.ssh/id_rsa",
		"a\r\nb",
		"  multiple   spaces  ",
		"سلام دنیا",
	} {
		f.Add(seed)
	}
	r, err := Default()
	if err != nil {
		f.Fatalf("Default: %v", err)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		norm := NormalizeCommand(cmd)
		if norm != NormalizeCommand(norm) {
			t.Fatalf("NormalizeCommand not idempotent: %q -> %q -> %q", cmd, norm, NormalizeCommand(norm))
		}
		class, reason := r.ClassifyCommand(cmd, "/project")
		if class != Safe && class != Dangerous {
			t.Fatalf("unexpected class %q", class)
		}
		if class == Dangerous && strings.TrimSpace(reason) == "" {
			t.Fatalf("dangerous command %q has an empty reason", cmd)
		}
	})
}

func FuzzClassifyPath(f *testing.F) {
	for _, seed := range []string{
		"",
		"main.go",
		"../escape.txt",
		"~/.ssh/id_rsa",
		"C:\\Windows\\System32\\cmd.exe",
		`\\server\share\file`,
		"//server/share/file",
		"..\\escape.txt",
		"سلام/فایل.go",
	} {
		f.Add(seed)
	}
	r, err := Default()
	if err != nil {
		f.Fatalf("Default: %v", err)
	}
	f.Fuzz(func(t *testing.T, p string) {
		class, reason := r.ClassifyPath(p, "/project")
		if class != Safe && class != Dangerous {
			t.Fatalf("unexpected class %q", class)
		}
		if class == Dangerous && strings.TrimSpace(reason) == "" {
			t.Fatalf("dangerous path %q has an empty reason", p)
		}
	})
}
