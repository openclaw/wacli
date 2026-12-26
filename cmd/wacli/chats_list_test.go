package main

import (
	"encoding/json"
	"fmt"
	"math"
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
			if tc.events && !strings.Contains(stderr, `"chats_list_truncated"`) {
				t.Fatalf("not a warning event: %q", stderr)
			}
		})
	}
}
