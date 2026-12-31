package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
)

func TestChatsCleanupRejectsNonPositiveDaysBeforeOpeningStore(t *testing.T) {
	for _, days := range []string{"0", "-1"} {
		t.Run(days, func(t *testing.T) {
			storeDir := t.TempDir()
			cmd := newChatsCleanupCmd(&rootFlags{storeDir: storeDir, timeout: time.Minute})
			cmd.SetArgs([]string{"--days", days, "--confirm"})

			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), "--days must be greater than 0") {
				t.Fatalf("error = %v, want days validation", err)
			}
			if _, statErr := os.Stat(filepath.Join(storeDir, "wacli.db")); !os.IsNotExist(statErr) {
				t.Fatalf("wacli.db stat err = %v, want not created", statErr)
			}
		})
	}
}

// Sync can journal participant events before it stores any row for the group.
// They must still be deletable.
func TestChatsCleanupDeletesEventsOfAGroupWithoutRows(t *testing.T) {
	storeDir := t.TempDir()
	db, err := store.Open(filepath.Join(storeDir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	group, other := "120363000000000002@g.us", "120363000000000003@g.us"
	for _, g := range []string{group, other} {
		if _, err := db.RecordGroupParticipantEvents([]store.GroupParticipantEvent{{
			GroupJID: g, ParticipantJID: "15550000002@s.whatsapp.net", Action: store.GroupParticipantJoin, EventAt: time.Now(),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(g string) int {
		t.Helper()
		evs, err := db.ListGroupParticipantEvents(store.GroupParticipantEventFilter{GroupJID: g})
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	run := func(args ...string) (err error) {
		cmd := newChatsCleanupCmd(&rootFlags{storeDir: storeDir, timeout: time.Minute, asJSON: true})
		cmd.SetArgs(args)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		captureRootStdout(t, func() { err = cmd.Execute() })
		return err
	}
	if err := run("--jid", group, "--dry-run"); err != nil || count(group) != 1 {
		t.Fatalf("dry run: err=%v events=%d", err, count(group))
	}
	if err := run("--jid", group, "--confirm"); err != nil || count(group) != 0 || count(other) != 1 {
		t.Fatalf("cleanup: err=%v events=%d other=%d", err, count(group), count(other))
	}
	if err := run("--jid", group, "--confirm"); err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("empty group error = %v", err)
	}
}
