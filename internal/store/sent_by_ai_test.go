package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSentByAIOnUpgradedStore(t *testing.T) {
	const lid, pn = "100000000000042@lid", "15550000042@s.whatsapp.net"
	path := filepath.Join(t.TempDir(), "wacli.db")
	at := time.Unix(1700000000, 0)
	put := func(db *DB, chat, id, mark string) {
		t.Helper()
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: id, SenderJID: chat, Timestamp: at, Text: "hello", SentByAI: mark}); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(db *DB, chat, id, want string) {
		t.Helper()
		if m, err := db.GetMessage(chat, id); err != nil || m.SentByAI != want {
			t.Fatalf("%s: sent_by_ai=%q err=%v, want %q", id, m.SentByAI, err, want)
		}
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, chat := range []string{lid, pn} {
		if err := db.UpsertChat(chat, "dm", "Shop", at); err != nil {
			t.Fatal(err)
		}
	}
	put(db, pn, "old", "")
	// Recreate a store whose journal trigger predates the column.
	if _, err := db.sql.Exec(`DROP TRIGGER retrieval_messages_update;
		ALTER TABLE messages DROP COLUMN sent_by_ai;
		DELETE FROM schema_migrations WHERE version=53`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	expect(ro, pn, "old", "")
	_ = ro.Close()

	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	journal := func() (n int) {
		t.Helper()
		if err := db.sql.QueryRow(`SELECT count(*) FROM message_changes WHERE msg_id='old'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := journal()
	put(db, pn, "old", "meta")
	expect(db, pn, "old", "meta")
	put(db, pn, "old", "")
	expect(db, pn, "old", "meta")
	if got := journal() - before; got != 1 {
		t.Fatalf("a mark that arrives later added %d journal entries, want 1", got)
	}

	put(db, lid, "lid-only", "meta")
	put(db, lid, "both", "third_party")
	put(db, pn, "both", "")
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	expect(db, pn, "lid-only", "meta")
	expect(db, pn, "both", "third_party")
	if err := db.MarkMessageRevoked(pn, "both"); err != nil {
		t.Fatal(err)
	}
	expect(db, pn, "both", "third_party")
	if err := db.PurgeMessage(pn, "both"); err != nil {
		t.Fatal(err)
	}
	expect(db, pn, "both", "")
}
