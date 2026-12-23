package out

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func SanitizeHuman(s string) string {
	return strings.TrimSpace(sanitizeTerminal(s, false))
}

func SanitizeBody(s string) string {
	return sanitizeTerminal(s, true)
}

func sanitizeTerminal(s string, preserveLayout bool) string {
	var b strings.Builder
	b.Grow(len(s))
	inControlRun := false
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && size == 1 {
			s = s[1:]
			continue
		}
		if r == '\x1b' {
			size = escapeSequenceLen(s)
		}
		s = s[size:]
		if r == '\u2028' || r == '\u2029' {
			r = '\n'
		}
		if !unicode.IsControl(r) || (preserveLayout && (r == '\n' || r == '\t')) {
			b.WriteRune(r)
			inControlRun = false
		} else if !preserveLayout && !inControlRun {
			b.WriteByte(' ')
			inControlRun = true
		}
	}
	return b.String()
}

func escapeSequenceLen(s string) int {
	if len(s) < 2 || s[0] != '\x1b' {
		return 1
	}
	switch s[1] {
	case '[':
		for i := 2; i < len(s); i++ {
			if s[i] >= 0x40 && s[i] <= 0x7e {
				return i + 1
			}
		}
	case ']':
		for i := 2; i < len(s); i++ {
			if s[i] == 0x07 {
				return i + 1
			}
			if i+1 < len(s) && s[i] == '\x1b' && s[i+1] == '\\' {
				return i + 2
			}
		}
	default:
		return 2
	}
	return len(s)
}
