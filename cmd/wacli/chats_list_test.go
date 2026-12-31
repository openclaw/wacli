package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
)

func TestChatsListWarnsOnlyWhenMatchingResultsAreTruncated(t *testing.T) {
	storeDir := t.TempDir()
	db, err := store.Open(filepath.Join(storeDir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 51 {
		if err := db.UpsertChat(fmt.Sprintf("%d@g.us", i), "group", "Matching chat", time.Unix(int64(i+1), 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertChat("archived@g.us", "group", "Archived chat", time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	if err := db.SetChatArchived("archived@g.us", true); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		args   []string
		rows   int
		warn   bool
		events bool
	}{
		{name: "default", rows: 50, warn: true},
		{name: "zero uses default", args: []string{"--limit", "0"}, rows: 50, warn: true},
		{name: "matching overflow", args: []string{"--query", "Matching", "--limit", "1"}, rows: 1, warn: true},
		{name: "exact limit ignores filtered chats", args: []string{"--no-archived", "--limit", "51"}, rows: 51},
		{name: "no matches", args: []string{"--query", "absent"}, rows: 0},
		{name: "maximum limit", args: []string{"--limit", strconv.Itoa(math.MaxInt)}, rows: 52},
		{name: "events", args: []string{"--limit", "1"}, rows: 1, warn: true, events: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newChatsListCmd(&rootFlags{storeDir: storeDir, readOnly: true, asJSON: true, events: tc.events})
			cmd.SetArgs(tc.args)
			var stdout string
			stderr := captureRootStderr(t, func() {
				stdout = captureRootStdout(t, func() {
					if err := cmd.Execute(); err != nil {
						t.Fatal(err)
					}
				})
			})
			var result struct{ Data []store.Chat }
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Data) != tc.rows {
				t.Fatalf("got %d rows, want %d", len(result.Data), tc.rows)
			}
			want := fmt.Sprintf("showing first %d matching chats; more are available; increase --limit", tc.rows)
			if strings.Contains(stderr, want) != tc.warn || (!tc.warn && stderr != "") {
				t.Fatalf("warning = %t, stderr = %q", tc.warn, stderr)
			}
			if tc.events {
				assertChatsTruncatedEvent(t, stderr, tc.rows)
			}
		})
	}
}

func assertChatsTruncatedEvent(t *testing.T, stderr string, limit int) {
	t.Helper()
	var event struct {
		Event string
		Data  struct {
			Code  string
			Limit int
		}
	}
	if err := json.Unmarshal([]byte(stderr), &event); err != nil {
		t.Fatalf("stderr is not one JSON event: %q: %v", stderr, err)
	}
	if event.Event != "warning" || event.Data.Code != "chats_list_truncated" || event.Data.Limit != limit {
		t.Fatalf("event = %+v", event)
	}
}

func TestChatsListCountsAMappedLinkedIDAsTheSameChat(t *testing.T) {
	storeDir := seedContactReadStore(t, true) // maps 900000001@lid to 15550001001
	db := openSystemImportStore(t, storeDir)
	t.Cleanup(func() { _ = db.Close() })
	add := func(jid string, ts int64) {
		t.Helper()
		if err := db.UpsertChat(jid, "dm", "Pair", time.Unix(ts, 0)); err != nil {
			t.Fatal(err)
		}
	}
	add("15550001001@s.whatsapp.net", 300)
	add("900000001@lid", 200)
	sessionPath := filepath.Join(storeDir, "session.db")
	session, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	run := func(limit string) (rows int, stderr string) {
		t.Helper()
		cmd := newChatsListCmd(&rootFlags{storeDir: storeDir, asJSON: true, events: true})
		cmd.SetArgs([]string{"--query", "Pair", "--limit", limit})
		var stdout string
		stderr = captureRootStderr(t, func() {
			stdout = captureRootStdout(t, func() {
				if err := cmd.Execute(); err != nil {
					t.Fatal(err)
				}
			})
		})
		var result struct{ Data []store.Chat }
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		return len(result.Data), stderr
	}

	if rows, stderr := run("1"); rows != 1 || stderr != "" {
		t.Fatalf("only the pair: rows = %d, stderr = %q", rows, stderr)
	}
	add("15550001009@s.whatsapp.net", 100) // hidden behind the pair
	rows, stderr := run("1")
	if rows != 1 {
		t.Fatalf("rows = %d", rows)
	}
	assertChatsTruncatedEvent(t, stderr, 1)

	rows, stderr = run("2") // the pair fills both rows but is one chat
	if rows != 1 || !strings.Contains(stderr, "showing first 1 matching chats") {
		t.Fatalf("rows = %d, stderr = %q", rows, stderr)
	}
	assertChatsTruncatedEvent(t, stderr, 2)

	// without --read-only, a listing still must not upgrade the session store
	if after, err := os.ReadFile(sessionPath); err != nil || !bytes.Equal(session, after) {
		t.Fatalf("session.db changed: %v", err)
	}
}
