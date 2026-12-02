package onboard

import (
	"strings"
	"testing"
)

func TestPageSpeaksEveryLanguage(t *testing.T) {
	html, _ := page(true, "")
	for _, lang := range []string{"en", "ru", "fr", "es"} {
		if !strings.Contains(html, "\n "+lang+": {\n") {
			t.Errorf("page has no %q strings", lang)
		}
	}
}

func TestPageUsesHostDialogSupport(t *testing.T) {
	for _, tc := range []struct {
		supported bool
		js        string
	}{{true, "const canPrompt = true;"}, {false, "const canPrompt = false;"}} {
		html, _ := page(tc.supported, "")
		if !strings.Contains(html, tc.js) {
			t.Fatalf("missing platform setting %q", tc.js)
		}
	}
}
