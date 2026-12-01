package onboard

import (
	"strings"
	"testing"
)

func TestPageSpeaksEveryLanguage(t *testing.T) {
	html, _ := page()
	for _, lang := range []string{"en", "ru", "fr", "es"} {
		if !strings.Contains(html, "\n "+lang+": {\n") {
			t.Errorf("page has no %q strings", lang)
		}
	}
}
