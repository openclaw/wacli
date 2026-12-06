package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/lock"
	"github.com/openclaw/wacli/internal/store"
)

const (
	repairGroup  = "120363001234567890@g.us"
	repairOwnPN  = "15550100001@s.whatsapp.net"
	repairOwnLID = "200000000000001@lid"
	repairMember = "15550100002@s.whatsapp.net"
)

func seedRepairDirectionStore(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	db := openSystemImportStore(t, dir)
	t0 := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	if err := db.UpsertChat(repairGroup, "group", "Group", t0); err != nil {
		t.Fatal(err)
	}
	for _, r := range []store.UpsertMessageParams{
		{ChatJID: repairGroup, MsgID: "member-revoked", SenderJID: repairMember, FromMe: true, Revoked: true, Text: "photo", Timestamp: t0},
		{ChatJID: repairGroup, MsgID: "own-lid-revoked", SenderJID: repairOwnLID, FromMe: true, Revoked: true, Text: "mine", Timestamp: t0},
	} {
		if err := db.UpsertMessage(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// An expired change-journal entry: a writable open would prune it.
	raw, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE message_changes SET recorded_at = 1 WHERE sequence = (SELECT min(sequence) FROM message_changes)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	session, err := sql.Open("sqlite3", filepath.Join(dir, "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Exec(`CREATE TABLE whatsmeow_device (jid TEXT, lid TEXT);
		INSERT INTO whatsmeow_device VALUES ('15550100001:7@s.whatsapp.net', '200000000000001:7@lid');`); err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runRepairDirection(t *testing.T, dir string, args ...string) map[string]any {
	t.Helper()
	cmd := newStoreRepairDirectionCmd(&rootFlags{storeDir: dir, asJSON: true})
	cmd.SetArgs(args)
	raw := captureRootStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("store repair-direction %v: %v", args, err)
		}
	})
	var result struct{ Data map[string]any }
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return result.Data
}

func TestStoreRepairDirectionPreviewWritesNothing(t *testing.T) {
	dir := seedRepairDirectionStore(t)
	before, err := os.ReadFile(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	// The default preview takes no lock, so it must not need one.
	lk, err := lock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := runRepairDirection(t, dir)
	_ = lk.Release()
	if got["dry_run"] != true || got["found"] != float64(1) || got["repaired"] != float64(0) {
		t.Fatalf("preview = %v", got)
	}
	after, err := os.ReadFile(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("default preview changed wacli.db")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(filepath.Join(dir, "wacli.db"+suffix)); err == nil {
			t.Fatalf("default preview created wacli.db%s", suffix)
		}
	}

	got = runRepairDirection(t, dir, "--dry-run=false")
	if got["dry_run"] != false || got["repaired"] != float64(1) {
		t.Fatalf("apply = %v", got)
	}
	db, err := store.OpenReadOnly(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	member, err := db.GetMessage(repairGroup, "member-revoked")
	if err != nil {
		t.Fatal(err)
	}
	if member.FromMe || !member.Revoked || member.Text != "photo" || member.SenderJID != repairMember {
		t.Fatalf("member row after apply = %+v", member)
	}
	own, err := db.GetMessage(repairGroup, "own-lid-revoked")
	if err != nil {
		t.Fatal(err)
	}
	if !own.FromMe || !own.Revoked || own.Text != "mine" {
		t.Fatalf("owner row after apply = %+v", own)
	}
}
