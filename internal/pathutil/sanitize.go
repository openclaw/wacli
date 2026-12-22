package pathutil

import (
	"strings"
	"unicode"
)

var replacer = strings.NewReplacer(
	"/", "_",
	"\\", "_",
	":", "_",
	"@", "_",
	"?", "_",
	"#", "_",
	"*", "_",
	"<", "_",
	">", "_",
	"|", "_",
)

func SanitizeSegment(seg string) string { return sanitize(seg, "unknown") }

func SanitizeFilename(name string) string { return sanitize(name, "file") }

func sanitize(s, fallback string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if s == "" || s == "." {
		return fallback
	}
	return strings.ReplaceAll(replacer.Replace(s), "..", "_")
}
