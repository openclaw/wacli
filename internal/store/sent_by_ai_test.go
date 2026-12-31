package store

import (
	"path/filepath"
	"strings"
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
	trigger := func(db *DB) (sql string) {
		t.Helper()
		if err := db.sql.QueryRow(`SELECT sql FROM sqlite_master WHERE name='retrieval_messages_update'`).Scan(&sql); err != nil {
			t.Fatal(err)
		}
		return sql
	}
	db := openBeforeSentByAI(t, path)
	for _, chat := range []string{lid, pn} {
		if err := db.UpsertChat(chat, "dm", "Shop", at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.sql.Exec(`INSERT INTO messages(chat_jid,msg_id,sender_jid,ts,from_me,text) VALUES(?,'old',?,?,0,'hello')`, pn, pn, at.Unix()); err != nil {
		t.Fatal(err)
	}
	older := trigger(db)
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
	upgraded := trigger(db)
	if got := strings.Replace(upgraded, "old.sent_by_ai IS NOT new.sent_by_ai OR ", "", 1); got == upgraded || got != older {
		t.Fatalf("the upgrade changed more than sent_by_ai in the trigger:\n%s\nolder store:\n%s", upgraded, older)
	}
	journal := func(id string) (n int) {
		t.Helper()
		if err := db.sql.QueryRow(`SELECT count(*) FROM message_changes WHERE msg_id=?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := journal("old")
	if _, err := db.sql.Exec(`UPDATE messages SET text='changed', sent_by_ai='meta' WHERE msg_id='old'`); err != nil {
		t.Fatal(err)
	}
	if got := journal("old") - before; got != 1 {
		t.Fatalf("text and mark together added %d journal entries, want 1", got)
	}
	before = journal("old")
	if _, err := db.sql.Exec(`UPDATE messages SET counted_live=1-counted_live, poll_retries=poll_retries+1 WHERE msg_id='old'`); err != nil {
		t.Fatal(err)
	}
	if got := journal("old") - before; got != 0 {
		t.Fatalf("internal counters added %d journal entries, want 0", got)
	}
	put(db, pn, "old", "")
	expect(db, pn, "old", "meta")
	put(db, pn, "late", "")
	before = journal("late")
	put(db, pn, "late", "meta")
	expect(db, pn, "late", "meta")
	if got := journal("late") - before; got != 1 {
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
	if _, err := db.sql.Exec(`UPDATE messages SET payload_purged_at=1 WHERE msg_id='old'`); err != nil {
		t.Fatal(err)
	}
	expect(db, pn, "old", "")
}

func openBeforeSentByAI(t *testing.T, path string) *DB {
	t.Helper()
	schema, migrations := coreSchemaSQL, schemaMigrations
	defer func() { coreSchemaSQL, schemaMigrations = schema, migrations }()
	coreSchemaSQL = strings.Replace(schema, "    sent_by_ai TEXT,\n", "", 1)
	schemaMigrations = nil
	for _, m := range migrations {
		if m.name == "messages written by a business AI" {
			break
		}
		schemaMigrations = append(schemaMigrations, m)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if exists, err := db.tableHasColumn("messages", "sent_by_ai"); err != nil || exists {
		t.Fatalf("older store has sent_by_ai=%v err=%v", exists, err)
	}
	return db
}
