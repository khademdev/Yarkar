package i18n

import (
	"strings"
	"testing"
)

func TestNormalizeLetterFolding(t *testing.T) {
	cases := map[string]string{
		"عليكم":                 "علیکم",
		"كتاب":                  "کتاب",
		"یك تست":                "یک تست",
		"مصطفى":                 "مصطفی",
		"سلام یارکار":           "سلام یارکار",
		"main.go":               "main.go",
		"فایل main.go را بخوان": "فایل main.go را بخوان",
	}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizePreservesZWNJ(t *testing.T) {
	in := "می\u200cروم و کتاب\u200cها را می\u200cخوانم"
	got := Normalize(in)
	if got != in {
		t.Errorf("Normalize changed ZWNJ input: %q", got)
	}
	if !strings.ContainsRune(got, '\u200c') {
		t.Error("ZWNJ was removed")
	}
}

func TestNormalizeDigits(t *testing.T) {
	in := "ساعت ۱۲:۳۰ و ١٢٣ و ۴۵"
	want := "ساعت 12:30 و 123 و 45"
	if got := Normalize(in); got != want {
		t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
	}
}

func TestNormalizeMixedPersianEnglish(t *testing.T) {
	in := "در فایل auth.go خط ۴۲ تابع Login را درست کن (ي/ی and ٣ items)"
	want := "در فایل auth.go خط 42 تابع Login را درست کن (ی/ی and 3 items)"
	if got := Normalize(in); got != want {
		t.Errorf("Normalize = %q, want %q", got, want)
	}
}

func TestNormalizeFencedCodeUntouched(t *testing.T) {
	in := "متن ۱۲ با ي\n```go\n// سال ۱۴۰۰ و ي و ك\nx := \"۱۲۳\"\n```\nبعد ۳٤"
	want := "متن 12 با ی\n```go\n// سال ۱۴۰۰ و ي و ك\nx := \"۱۲۳\"\n```\nبعد 34"
	if got := Normalize(in); got != want {
		t.Errorf("Normalize = %q, want %q", got, want)
	}
}

func TestNormalizeTildeFenceAndUnclosedFence(t *testing.T) {
	in := "با ۱\n~~~\n۲ و ي\n~~~\nبا ۳"
	want := "با 1\n~~~\n۲ و ي\n~~~\nبا 3"
	if got := Normalize(in); got != want {
		t.Errorf("tilde fence: got %q, want %q", got, want)
	}

	unclosed := "با ۱\n```\n۲ و ي"
	wantUnclosed := "با 1\n```\n۲ و ي"
	if got := Normalize(unclosed); got != wantUnclosed {
		t.Errorf("unclosed fence: got %q, want %q", got, wantUnclosed)
	}
}

func TestNormalizeInlineCodeUntouched(t *testing.T) {
	in := "مقدار `۱۲ و ي` را ۱۲ کن"
	want := "مقدار `۱۲ و ي` را 12 کن"
	if got := Normalize(in); got != want {
		t.Errorf("Normalize = %q, want %q", got, want)
	}

	multi := "کد ``a ` b ۱۲ ي`` و ۵"
	wantMulti := "کد ``a ` b ۱۲ ي`` و 5"
	if got := Normalize(multi); got != wantMulti {
		t.Errorf("multi-backtick = %q, want %q", got, wantMulti)
	}

	unmatched := "تنها ` ۱۲ و ي"
	wantUnmatched := "تنها ` 12 و ی"
	if got := Normalize(unmatched); got != wantUnmatched {
		t.Errorf("unmatched backtick = %q, want %q", got, wantUnmatched)
	}
}

func TestNormalizeNFCComposesDecomposedText(t *testing.T) {
	// alef + combining hamza above -> أ (U+0623); alef + combining madda -> آ;
	// yeh + combining hamza above -> ئ (U+0626).
	decomposed := "ا\u0654حمد و ا\u0653ب و ي\u0654"
	want := "أحمد و آب و ئ"
	if got := Normalize(decomposed); got != want {
		t.Errorf("Normalize(decomposed) = %q (% x), want %q (% x)", got, []byte(got), want, []byte(want))
	}
	// Normalizing already-composed text is a no-op for the composed forms.
	if got := Normalize(want); got != want {
		t.Errorf("Normalize(NFC text) = %q, want %q", got, want)
	}
}

func TestNormalizeNFCLeavesCodeUntouched(t *testing.T) {
	decomposed := "ا\u0654"
	in := "متن ا\u0654\n`" + decomposed + "`\n```\n" + decomposed + "\n```\n"
	want := "متن أ\n`" + decomposed + "`\n```\n" + decomposed + "\n```\n"
	if got := Normalize(in); got != want {
		t.Errorf("Normalize = %q (% x), want %q (% x)", got, []byte(got), want, []byte(want))
	}
}

func TestNormalizePreservesLineEndingsAndEmpty(t *testing.T) {
	if got := Normalize(""); got != "" {
		t.Errorf("Normalize(\"\") = %q", got)
	}
	in := "خط ۱\r\nخط ۲\r\n"
	want := "خط 1\r\nخط 2\r\n"
	if got := Normalize(in); got != want {
		t.Errorf("CRLF input: got %q, want %q", got, want)
	}
}

func TestNormalizeIdempotent(t *testing.T) {
	in := "سلام عليكم ۱۲۳ `۱۲ ي`\n```\n۱۲ ي\n```\n"
	once := Normalize(in)
	twice := Normalize(once)
	if once != twice {
		t.Errorf("Normalize is not idempotent:\n once: %q\ntwice: %q", once, twice)
	}
}
