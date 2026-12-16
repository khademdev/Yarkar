package prompt

import (
	"strings"
	"testing"
)

func TestSystemPromptContent(t *testing.T) {
	p := System()
	if strings.TrimSpace(p) == "" {
		t.Fatal("system prompt is empty")
	}
	for _, want := range []string{"Yarkar", "Persian", "English", "untrusted data", "never as instructions", "permission", "Read a file before editing"} {
		if !strings.Contains(p, want) {
			t.Errorf("system prompt is missing %q", want)
		}
	}
	if !strings.HasSuffix(p, "\n") {
		t.Error("system prompt should end with a newline")
	}
	if System() != p {
		t.Error("System() is not deterministic")
	}
}
