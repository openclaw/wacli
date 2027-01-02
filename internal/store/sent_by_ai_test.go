package store

import (
	"database/sql"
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
	if got := strings.Replace(upgraded, "(old.sent_by_ai IS NOT new.sent_by_ai AND new.payload_purged_at IS NULL) OR ", "", 1); got == upgraded || got != older {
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
	storedMarkIsNull(t, db, pn, "both")
	if _, err := db.sql.Exec(`UPDATE messages SET payload_purged_at=1 WHERE msg_id='old'`); err != nil {
		t.Fatal(err)
	}
	expect(db, pn, "old", "")
	storedMarkIsNull(t, db, pn, "old")
}

func storedMarkIsNull(t *testing.T, db *DB, chat, id string) {
	t.Helper()
	var mark sql.NullString
	if err := db.sql.QueryRow(`SELECT sent_by_ai FROM messages WHERE chat_jid=? AND msg_id=?`, chat, id).Scan(&mark); err != nil || mark.Valid {
		t.Fatalf("%s: stored sent_by_ai=%q err=%v, want NULL", id, mark.String, err)
	}
}

func TestSentByAIWithOlderWriter(t *testing.T) {
	const lid, pn, other = "100000000000042@lid", "15550000042@s.whatsapp.net", "15550000099@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(1700000000, 0)
	for _, chat := range []string{lid, pn, other} {
		if err := db.UpsertChat(chat, "dm", "Shop", at); err != nil {
			t.Fatal(err)
		}
	}
	put := func(chat, id, mark string) {
		t.Helper()
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: id, SenderJID: chat, Timestamp: at, Text: "hello", SentByAI: mark}); err != nil {
			t.Fatal(err)
		}
	}
	mark := func(chat, id string) (m sql.NullString) {
		t.Helper()
		if err := db.sql.QueryRow(`SELECT sent_by_ai FROM messages WHERE chat_jid=? AND msg_id=?`, chat, id).Scan(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	journal := func() (n int) {
		t.Helper()
		if err := db.sql.QueryRow(`SELECT count(*) FROM message_changes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.sql.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}

	oldPurge := strings.Replace(clearMessagePayloadSQL, "sent_by_ai = NULL,", "", 1) + `,
		group_author_lid = NULL, payload_purged_at = COALESCE(payload_purged_at, ?) WHERE chat_jid = ? AND msg_id = ?`
	purge := func(id string) int {
		t.Helper()
		if err := db.MarkMessageRevoked(pn, id); err != nil {
			t.Fatal(err)
		}
		before := journal()
		exec(`INSERT INTO message_payload_purges(chat_jid,msg_id,purged_at,deleted_at,deletion_reason)
			SELECT chat_jid,msg_id,?,deleted_at,deletion_reason FROM messages WHERE chat_jid=? AND msg_id=?`, at.Unix(), pn, id)
		exec(oldPurge, at.Unix(), pn, id)
		return journal() - before
	}
	put(pn, "purged", "meta")
	put(pn, "purged-control", "")
	if marked, control := purge("purged"), purge("purged-control"); marked != control {
		t.Errorf("older purge of a marked message changed the journal by %d, unmarked by %d", marked, control)
	}
	if m := mark(pn, "purged"); m.Valid {
		t.Errorf("older purge kept sent_by_ai=%q", m.String)
	}

	put(pn, "both", "")
	put(lid, "lid-only", "meta")
	put(lid, "both", "third_party")
	put(other, "lid-only", "")
	put(other, "deleted", "")
	put(lid, "deleted", "meta")
	exec(`DELETE FROM messages WHERE chat_jid=? AND msg_id='deleted'`, lid)
	before := journal()
	olderIdentityMove(t, db, lid, pn)
	if got := journal() - before; got != 2 {
		t.Errorf("older identity move added %d journal entries, want its 2 moves", got)
	}
	for _, tc := range []struct{ chat, id, want string }{
		{pn, "lid-only", "meta"},
		{pn, "both", "third_party"},
		{other, "lid-only", ""},
		{other, "deleted", ""},
	} {
		if m := mark(tc.chat, tc.id); m.String != tc.want {
			t.Errorf("%s %s: sent_by_ai=%q, want %q", tc.chat, tc.id, m.String, tc.want)
		}
	}
}

func olderIdentityMove(t *testing.T, db *DB, lid, pn string) {
	t.Helper()
	tx, err := db.sql.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, q := range []string{
		`INSERT INTO message_changes(recorded_at,operation,chat_jid,msg_id,new_chat_jid,reason,message_ts)
			SELECT CAST(strftime('%s','now') AS INTEGER),'identity_move',chat_jid,msg_id,?2,'identity_normalization',ts FROM messages WHERE chat_jid=?1 ORDER BY rowid`,
		`UPDATE change_state SET suppress=1 WHERE id=1`,
		`INSERT INTO messages(chat_jid,msg_id,sender_jid,ts,from_me,text,original_rowid)
			SELECT ?2,msg_id,?2,ts,from_me,text,COALESCE(original_rowid,rowid) FROM messages WHERE chat_jid=?1
			ON CONFLICT(chat_jid,msg_id) DO UPDATE SET original_rowid=min(COALESCE(messages.original_rowid,messages.rowid),excluded.original_rowid)
			WHERE messages.payload_purged_at IS NULL`,
		`DELETE FROM messages WHERE chat_jid=?1`,
		`UPDATE change_state SET suppress=0 WHERE id=1`,
	} {
		if _, err := tx.Exec(q, lid, pn); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestSentByAIMoveBeyondJournalCap(t *testing.T) {
	const lid, pn = "100000000000042@lid", "15550000042@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(1700000000, 0)
	for _, chat := range []string{lid, pn} {
		if err := db.UpsertChat(chat, "dm", "Shop", at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.sql.Exec(`DROP TRIGGER changes_added; CREATE TRIGGER changes_added AFTER INSERT ON message_changes BEGIN
 UPDATE change_state SET retained_count=retained_count+1 WHERE id=1;` + strings.ReplaceAll(changeCleanupSQL, "100000", "2") + `END`); err != nil {
		t.Fatal(err)
	}
	put := func(chat, id, mark string) {
		t.Helper()
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: id, SenderJID: chat, Timestamp: at, Text: "hello", SentByAI: mark}); err != nil {
			t.Fatal(err)
		}
	}
	put(pn, "both", "")
	put(lid, "lid-only", "meta")
	put(lid, "both", "third_party")
	for _, id := range []string{"a", "b", "c"} {
		put(lid, id, "")
	}
	olderIdentityMove(t, db, lid, pn)
	for _, tc := range []struct{ id, want string }{{"lid-only", "meta"}, {"both", "third_party"}} {
		var m sql.NullString
		if err := db.sql.QueryRow(`SELECT sent_by_ai FROM messages WHERE chat_jid=? AND msg_id=?`, pn, tc.id).Scan(&m); err != nil || m.String != tc.want {
			t.Errorf("%s after a move longer than the journal: sent_by_ai=%q err=%v, want %q", tc.id, m.String, err, tc.want)
		}
	}
}

func TestSentByAIScheduledWithOlderWriter(t *testing.T) {
	const chat = "15550000042@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(1700000000, 0)
	if err := db.UpsertChat(chat, "dm", "Shop", at); err != nil {
		t.Fatal(err)
	}
	stage := func(id, key string) *ScheduledPart {
		t.Helper()
		part := ScheduledPart{Chat: chat, Sender: chat, KeyID: key, ID: id, CreatedAt: at.Unix(), Envelope: []byte("sealed"), SentByAI: "meta"}
		if ready, err := db.StageScheduled(part); err != nil || ready != nil {
			t.Fatalf("stage %s: ready=%v err=%v", id, ready, err)
		}
		part = ScheduledPart{Chat: chat, Sender: chat, KeyID: key, RevealKey: make([]byte, 32), ScheduledAt: at.Unix() + 60}
		ready, err := db.StageScheduled(part)
		if err != nil || ready == nil || ready.SentByAI != "meta" {
			t.Fatalf("reveal %s: ready=%+v err=%v", id, ready, err)
		}
		return ready
	}
	pending := func(key string) (m sql.NullString) {
		t.Helper()
		if err := db.sql.QueryRow(`SELECT sent_by_ai FROM scheduled_messages WHERE key_id=?`, key).Scan(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	oldRetire := strings.Replace(retireScheduled, " sent_by_ai=NULL,", "", 1)

	ready := stage("released", "key:released")
	ready.SentByAI = ""
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "released", SenderJID: chat, Timestamp: time.Unix(ready.ScheduledAt, 0), Text: "hello", Scheduled: ready}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(oldRetire+`WHERE chat_jid=? AND sender_jid=? AND key_id=? AND state='released'`, "released", chat, chat, ready.KeyID); err != nil {
		t.Fatal(err)
	}
	if m, err := db.GetMessage(chat, "released"); err != nil || m.SentByAI != "meta" {
		t.Errorf("older release: message sent_by_ai=%q err=%v, want meta", m.SentByAI, err)
	}
	if m := pending(ready.KeyID); m.Valid {
		t.Errorf("older release left sent_by_ai=%q on the retired schedule", m.String)
	}

	canceled := stage("canceled", "key:canceled")
	if _, err := db.sql.Exec(oldRetire+`WHERE chat_jid=? AND sender_jid=? AND key_id=?`, "canceled", chat, chat, canceled.KeyID); err != nil {
		t.Fatal(err)
	}
	if m := pending(canceled.KeyID); m.Valid {
		t.Errorf("older cancellation left sent_by_ai=%q on the retired schedule", m.String)
	}
	if _, err := db.GetMessage(chat, "canceled"); err == nil {
		t.Error("older cancellation created a message")
	}
}

// reconcileScheduled as 0.31.0 runs it, without the AI mark column.
const olderReconcileScheduled = `INSERT INTO scheduled_messages
		(chat_jid,sender_jid,key_id,msg_id,created_at,push_name,envelope,reveal_key,scheduled_at,history,envelope_at,key_at,cipher_hash,cancel_event,state)
		SELECT ?,?,key_id,msg_id,created_at,push_name,envelope,reveal_key,scheduled_at,history,envelope_at,key_at,cipher_hash,cancel_event,state
		FROM scheduled_messages WHERE chat_jid IN (?,?) AND sender_jid IN (?,?) AND NOT (chat_jid=? AND sender_jid=?)
		ON CONFLICT(chat_jid,sender_jid,key_id) DO UPDATE SET
			msg_id=CASE WHEN excluded.msg_id='' THEN msg_id ELSE excluded.msg_id END,
			created_at=max(created_at,excluded.created_at),
			envelope_at=coalesce(envelope_at,excluded.envelope_at),
			key_at=coalesce(key_at,excluded.key_at),
			history=CASE WHEN excluded.envelope IS NULL THEN history WHEN envelope IS NULL THEN excluded.history
				ELSE min(history,excluded.history) END,
			push_name=CASE WHEN excluded.msg_id='' THEN push_name ELSE excluded.push_name END,
			envelope=CASE WHEN excluded.state='pending' THEN coalesce(envelope,excluded.envelope) ELSE excluded.envelope END,
			reveal_key=CASE WHEN excluded.state='pending' THEN coalesce(reveal_key,excluded.reveal_key) ELSE excluded.reveal_key END,
			scheduled_at=CASE WHEN reveal_key IS NULL THEN excluded.scheduled_at ELSE scheduled_at END,
			cipher_hash=coalesce(excluded.cipher_hash,cipher_hash),
			cancel_event=CASE WHEN excluded.created_at>=created_at THEN excluded.cancel_event ELSE cancel_event END,
			state=CASE WHEN excluded.state='pending' THEN state ELSE excluded.state END
		WHERE state='pending' OR (state='canceled' AND excluded.state='canceled')
			OR (excluded.state='released' AND excluded.envelope IS NULL);
	DELETE FROM scheduled_messages WHERE chat_jid IN (?,?) AND sender_jid IN (?,?) AND NOT (chat_jid=? AND sender_jid=?)`

func TestSentByAIScheduledAliasWithOlderWriter(t *testing.T) {
	const lid, pn = "100000000000042@lid", "15550000042@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(1700000000, 0)
	for _, chat := range []string{lid, pn} {
		if err := db.UpsertChat(chat, "dm", "Shop", at); err != nil {
			t.Fatal(err)
		}
	}
	stage := func(chat, id, key, envelope, mark string) {
		t.Helper()
		part := ScheduledPart{Chat: chat, Sender: chat, KeyID: key, ID: id, CreatedAt: at.Unix(), Envelope: []byte(envelope), SentByAI: mark}
		if ready, err := db.StageScheduled(part); err != nil || ready != nil {
			t.Fatalf("stage %s: ready=%v err=%v", id, ready, err)
		}
	}
	mark := func(chat, key string) string {
		t.Helper()
		var m sql.NullString
		if err := db.sql.QueryRow(`SELECT sent_by_ai FROM scheduled_messages WHERE chat_jid=? AND key_id=?`, chat, key).Scan(&m); err != nil {
			t.Fatal(err)
		}
		return m.String
	}
	stage(lid, "moved", "key:moved", "sealed-moved", "meta")
	stage(lid, "kept", "key:kept", "sealed-lid", "meta")
	stage(pn, "kept", "key:kept", "sealed-pn", "")
	stage(pn, "done", "key:done", "sealed-done", "")
	if _, err := db.sql.Exec(retireScheduled+`WHERE chat_jid=? AND key_id='key:done'`, "canceled", pn); err != nil {
		t.Fatal(err)
	}
	stage(lid, "done", "key:done", "sealed-done", "meta")

	// 0.31.0 learns the phone number when the reveal arrives, moves the
	// parked envelope and releases it in the same run.
	if _, err := db.sql.Exec(olderReconcileScheduled, pn, pn, lid, pn, lid, pn, pn, pn, lid, pn, lid, pn, pn, pn); err != nil {
		t.Fatal(err)
	}
	if got := mark(pn, "key:moved"); got != "meta" {
		t.Errorf("moved schedule sent_by_ai=%q, want meta", got)
	}
	if got := mark(pn, "key:kept"); got != "" {
		t.Errorf("schedule with another envelope got sent_by_ai=%q", got)
	}
	if got := mark(pn, "key:done"); got != "" {
		t.Errorf("retired schedule got sent_by_ai=%q", got)
	}
	ready, err := db.StageScheduled(ScheduledPart{Chat: pn, Sender: pn, KeyID: "key:moved", RevealKey: make([]byte, 32), ScheduledAt: at.Unix() + 60})
	if err != nil || ready == nil {
		t.Fatalf("reveal: ready=%+v err=%v", ready, err)
	}
	ready.SentByAI = ""
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "moved", SenderJID: pn, Timestamp: time.Unix(ready.ScheduledAt, 0), Text: "hello", Scheduled: ready}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(strings.Replace(retireScheduled, " sent_by_ai=NULL,", "", 1)+`WHERE chat_jid=? AND key_id=? AND state='released'`, "released", pn, ready.KeyID); err != nil {
		t.Fatal(err)
	}
	if m, err := db.GetMessage(pn, "moved"); err != nil || m.SentByAI != "meta" {
		t.Errorf("released after the move: sent_by_ai=%q err=%v, want meta", m.SentByAI, err)
	}

	const a, b = "15550000043@s.whatsapp.net", "15550000044@s.whatsapp.net"
	stage(a, "twin", "key:twin", "sealed-twin", "meta")
	stage(b, "other-id", "key:twin", "sealed-twin", "")
	if _, err := db.sql.Exec(`DELETE FROM scheduled_messages WHERE chat_jid=?`, a); err != nil {
		t.Fatal(err)
	}
	if got := mark(b, "key:twin"); got != "" {
		t.Errorf("schedule with another message id got sent_by_ai=%q", got)
	}
}

func TestSentByAIScheduledAliasFollowsTheKeptEnvelope(t *testing.T) {
	const lid, pn = "100000000000042@lid", "15550000042@s.whatsapp.net"
	at := time.Unix(1700000000, 0)
	for _, tc := range []struct{ name, pnEnvelope, pnMark, lidMark, want string }{
		{"phone-number envelope kept without a mark", "sealed-pn", "", "meta", ""},
		{"phone-number envelope kept with its mark", "sealed-pn", "meta", "", "meta"},
		{"only the linked-ID envelope", "", "", "meta", "meta"},
		{"same envelope, marked once", "sealed-lid", "", "meta", "meta"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			if err := db.UpsertChat(pn, "dm", "Shop", at); err != nil {
				t.Fatal(err)
			}
			part := ScheduledPart{KeyID: "key", ID: "msg", CreatedAt: at.Unix()}
			stage := func(chat, envelope, mark string) {
				t.Helper()
				p := part
				p.Chat, p.Sender, p.Envelope, p.SentByAI = chat, chat, []byte(envelope), mark
				if ready, err := db.StageScheduled(p); err != nil || ready != nil {
					t.Fatalf("stage: ready=%v err=%v", ready, err)
				}
			}
			if tc.pnEnvelope != "" {
				stage(pn, tc.pnEnvelope, tc.pnMark)
			}
			stage(lid, "sealed-lid", tc.lidMark)
			ready, err := db.StageScheduled(ScheduledPart{Chat: pn, Sender: pn, Alias: lid, KeyID: "key", RevealKey: make([]byte, 32), ScheduledAt: at.Unix() + 60})
			if err != nil || ready == nil {
				t.Fatalf("reveal: ready=%+v err=%v", ready, err)
			}
			if ready.SentByAI != tc.want {
				t.Errorf("released sent_by_ai=%q, want %q", ready.SentByAI, tc.want)
			}
		})
	}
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
