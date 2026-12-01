package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestJSONFailuresAreOneEnvelopeOnStdout(t *testing.T) {
	cases := []struct {
		argv []string
		code string
		exit int
	}{
		{[]string{"chats", "list", "--bogus"}, "usage", exitUsage},
		{[]string{"bogus"}, "usage", exitUsage},
		{[]string{"--read-only", "sync", "--once"}, "read_only", 4},
		{[]string{"messages", "show", "--chat", "1@s.whatsapp.net", "--id", "nope"}, "not_found", 1},
		{[]string{"groups", "requests", "list", "--jid", "1@g.us"}, "not_logged_in", exitNotLoggedIn},
		{[]string{"send", "text", "--to", "Mom", "--message", "x"}, "ambiguous_recipient", exitUsage},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.argv, " "), func(t *testing.T) {
			argv := append([]string{"--store", t.TempDir(), "--json", "--timeout", "2s"}, tc.argv...)
			var err error
			var stdout string
			stderr := captureRootStderr(t, func() {
				stdout = captureRootStdout(t, func() { err = execute(argv) })
			})
			if got := exitCode(err); got != tc.exit {
				t.Fatalf("exit %d (%v), want %d", got, err, tc.exit)
			}
			var env struct {
				Success   bool   `json:"success"`
				Error     string `json:"error"`
				ErrorCode string `json:"error_code"`
			}
			if jerr := json.Unmarshal([]byte(stdout), &env); jerr != nil || env.Success || env.ErrorCode != tc.code || env.Error == "" {
				t.Fatalf("stdout %q (%v), want error_code %q", stdout, jerr, tc.code)
			}
			if strings.Contains(stderr, `"success"`) {
				t.Fatalf("envelope duplicated on stderr: %q", stderr)
			}
			if strings.Contains(stdout, "sql: no rows") {
				t.Fatalf("raw SQL error leaked: %q", stdout)
			}
		})
	}
}
