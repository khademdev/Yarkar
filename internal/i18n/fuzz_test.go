package i18n

import "testing"

func FuzzNormalize(f *testing.F) {
	for _, seed := range []string{
		"",
		"سلام دنیا",
		"كتاب ۱۲۳",
		"`کد ۱۲`",
		"```go\nfmt.Println(\"ي\")\n```",
		"a\r\nb",
		"\xff\xfe",
		"می\u200cروم",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := Normalize(in)
		if again := Normalize(out); again != out {
			t.Fatalf("Normalize not idempotent: %q -> %q -> %q", in, out, again)
		}
	})
}
