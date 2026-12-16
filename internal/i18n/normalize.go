package i18n

import "strings"

// Normalize prepares user input before it reaches the model or a tool. It
// folds Arabic letter variants to Persian forms (ي→ی, ك→ک, ى→ی) and maps
// Persian and Arabic-Indic digits to ASCII digits. ZWNJ (U+200C) and all other
// characters are kept as-is. Text inside fenced code blocks and inline code
// spans is copied untouched so code, paths, and identifiers are never changed.
//
// Line endings are preserved. Inline code spans are line-scoped, matching how
// the agent receives single-line instructions.
//
// Full Unicode NFC composition is not applied here yet; it is tracked in
// issue #14 because the standard library has no normalizer. Normal Persian
// keyboard input is already NFC.
func Normalize(input string) string {
	if input == "" {
		return input
	}
	lines := strings.SplitAfter(input, "\n")
	var b strings.Builder
	b.Grow(len(input))

	var fenceChar byte
	fenceLen := 0
	for _, line := range lines {
		if fenceLen > 0 {
			b.WriteString(line)
			if isClosingFence(line, fenceChar, fenceLen) {
				fenceLen = 0
			}
			continue
		}
		if ch, n, ok := openingFence(line); ok {
			fenceChar, fenceLen = ch, n
			b.WriteString(line)
			continue
		}
		b.WriteString(normalizeInline(line))
	}
	return b.String()
}

// openingFence reports whether line starts a fenced code block (``` or ~~~,
// at least three characters, optional leading whitespace).
func openingFence(line string) (byte, int, bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	return ch, n, true
}

// isClosingFence reports whether line closes a fence opened with ch repeated
// openLen times. A closing fence has only the fence characters and trailing
// whitespace.
func isClosingFence(line string, ch byte, openLen int) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < openLen {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return len(trimmed) >= openLen
}

// normalizeInline normalizes plain text and skips inline code spans.
func normalizeInline(s string) string {
	if !strings.ContainsRune(s, '`') {
		return normalizeText(s)
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] == '`' {
			n := 0
			for i+n < len(s) && s[i+n] == '`' {
				n++
			}
			if end := findClosingBackticks(s, i+n, n); end >= 0 {
				b.WriteString(s[i : end+n])
				i = end + n
				continue
			}
			// Unmatched run: literal text.
			b.WriteString(s[i : i+n])
			i += n
			continue
		}
		j := strings.IndexByte(s[i:], '`')
		if j < 0 {
			b.WriteString(normalizeText(s[i:]))
			break
		}
		b.WriteString(normalizeText(s[i : i+j]))
		i += j
	}
	return b.String()
}

// findClosingBackticks finds the start of the next run of exactly n
// backticks at or after start. It returns -1 when there is no such run.
func findClosingBackticks(s string, start, n int) int {
	for pos := start; pos < len(s); {
		idx := strings.IndexByte(s[pos:], '`')
		if idx < 0 {
			return -1
		}
		pos += idx
		run := 0
		for pos+run < len(s) && s[pos+run] == '`' {
			run++
		}
		if run == n {
			return pos
		}
		pos += run
	}
	return -1
}

// normalizeText folds Arabic letter variants and converts Persian/Arabic-Indic
// digits to ASCII.
func normalizeText(s string) string {
	if !needsNormalization(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= '۰' && r <= '۹': // Persian digits U+06F0..U+06F9
			b.WriteRune('0' + (r - '۰'))
		case r >= '٠' && r <= '٩': // Arabic-Indic digits U+0660..U+0669
			b.WriteRune('0' + (r - '٠'))
		default:
			if folded, ok := foldLetter(r); ok {
				b.WriteRune(folded)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func needsNormalization(s string) bool {
	for _, r := range s {
		if r >= '۰' && r <= '۹' || r >= '٠' && r <= '٩' {
			return true
		}
		if _, ok := foldLetter(r); ok {
			return true
		}
	}
	return false
}

// foldLetter maps Arabic letter variants to their Persian forms.
func foldLetter(r rune) (rune, bool) {
	switch r {
	case 'ي': // U+064A ARABIC LETTER YEH
		return 'ی', true // U+06CC
	case 'ك': // U+0643 ARABIC LETTER KAF
		return 'ک', true // U+06A9
	case 'ى': // U+0649 ARABIC LETTER ALEF MAKSURA
		return 'ی', true // U+06CC
	default:
		return 0, false
	}
}
