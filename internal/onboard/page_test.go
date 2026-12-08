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

func TestPageOffersEveryHistoryChoice(t *testing.T) {
	html, _ := page(true, "")
	for _, h := range []string{HistoryRecent, History1Year, History3Years, HistoryAll} {
		if !strings.Contains(html, `name="history" value="`+h+`"`) {
			t.Errorf("page has no %q history option", h)
		}
		if !ValidHistory(h) {
			t.Errorf("%q is offered but not accepted", h)
		}
	}
	if strings.Count(html, "bad_history:") != 4 || strings.Count(html, "syncingFull:") != 4 {
		t.Error("history strings are missing in some language")
	}
}
