package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/resolve"
)

func TestTextOutputCleansControlCharacters(t *testing.T) {
	dir := seedArgumentArchive(t)
	raw, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	value := "one\a\x1b[1m\ntwo\u2028three 👋🏽"
	for _, query := range []string{
		`INSERT INTO labels(id,name,color,type,order_index,active,deleted,updated_at) VALUES('1',?,0,'custom',0,1,0,1)`,
		`INSERT INTO message_edit_history(chat_jid,msg_id,version_at,replaced_at,text,media_caption,truncated) VALUES('10001@s.whatsapp.net','-1001234567',1,2,?,'',0)`,
		`UPDATE chats SET name=? WHERE jid='10001@s.whatsapp.net'`,
	} {
		if _, err := raw.Exec(query, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"labels", "list"},
		{"messages", "edits", "--chat", "10001@s.whatsapp.net", "--id", "-1001234567"},
		{"chats", "cleanup", "--jid", "10001@s.whatsapp.net", "--dry-run"},
		{"store", "cleanup", "--days", "1", "--dry-run"},
	} {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			var stdout string
			stderr := captureRootStderr(t, func() {
				stdout = captureRootStdout(t, func() {
					if err := execute(append([]string{"--store", dir}, args...)); err != nil {
						t.Error(err)
					}
				})
			})
			got := stdout + stderr
			if !strings.Contains(got, "one two three 👋🏽") || strings.ContainsAny(got, "\a\x1b\u2028") {
				t.Fatalf("output = %q", got)
			}
		})
	}
	if got := formatCandidate(resolve.Candidate{Name: value, Detail: value}); strings.Count(got, "one two three 👋🏽") != 2 {
		t.Fatalf("recipient choice = %q", got)
	}
}
