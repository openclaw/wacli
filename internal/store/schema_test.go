package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func requireColumns(t *testing.T, db *DB, table string, names ...string) {
	t.Helper()
	cols, err := tableColumns(db.sql, table)
	if err != nil {
		t.Fatalf("read columns for %s: %v", table, err)
	}
	for _, name := range names {
		if !cols[name] {
			t.Errorf("missing %s.%s", table, name)
		}
	}
}

func TestOpenCreatesExpectedSchema(t *testing.T) {
	db := openTestDB(t)
	requireColumns(t, db, "messages",
		"chat_name", "sender_name", "display_text", "quoted_msg_id", "quoted_sender_jid",
		"is_forwarded", "forwarding_score", "reaction_to_id", "reaction_emoji", "local_path",
		"downloaded_at", "media_unavailable_at", "revoked", "deleted_for_me", "deleted_at",
		"deletion_reason", "payload_purged_at", "edited", "edited_ts", "buttons", "content_ts",
	)
	requireColumns(t, db, "scheduled_messages", "chat_jid", "sender_jid", "key_id", "msg_id", "envelope", "reveal_key", "scheduled_at", "state")
	requireColumns(t, db, "message_locations", "chat_jid", "msg_id", "latitude", "longitude", "name", "address", "is_live")
	requireColumns(t, db, "call_events", "chat_jid", "call_id", "event_type", "direction", "media", "outcome", "duration_secs", "participants")
	requireColumns(t, db, "starred", "chat_jid", "msg_id", "sender_jid", "from_me", "starred_at")
	requireColumns(t, db, "groups", "is_parent", "linked_parent_jid")
	requireColumns(t, db, "contacts", "system_name")
	requireColumns(t, db, "chats", "unread_count")
	requireColumns(t, db, "status_messages", "msg_id", "ts", "from_me", "sender_jid", "media_key", "background_color", "font")

	for _, table := range []string{"message_payload_purges", "message_local_media_aliases", "app_state_recovery_intents"} {
		if exists, err := db.tableExists(table); err != nil || !exists {
			t.Errorf("%s exists=%v err=%v", table, exists, err)
		}
	}
	if exists, err := db.tableExists("app_state_recovery_required"); err != nil || exists {
		t.Errorf("legacy app_state_recovery_required exists=%v err=%v", exists, err)
	}
	for _, index := range []string{"idx_call_events_chat_ts", "idx_groups_linked_parent_jid", "idx_status_messages_ts"} {
		if !indexExists(t, db.sql, index) {
			t.Errorf("missing index %s", index)
		}
	}
}

// firstPending == 1 models a store from before schema_migrations existed.
func openLegacyStore(t *testing.T, firstPending int, schema string) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wacli.db")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(schema); err != nil {
		_ = raw.Close()
		t.Fatalf("seed legacy store: %v", err)
	}
	if firstPending > 1 {
		if _, err := raw.Exec(`CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL
		)`); err != nil {
			_ = raw.Close()
			t.Fatal(err)
		}
		for _, m := range schemaMigrations {
			if m.version >= firstPending {
				continue
			}
			if _, err := raw.Exec(`INSERT INTO schema_migrations(version, name, applied_at) VALUES(?, ?, 1)`, m.version, m.name); err != nil {
				_ = raw.Close()
				t.Fatalf("record migration %d: %v", m.version, err)
			}
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("open with migration %d pending: %v", firstPending, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestOpenMigratesLegacyMessageTombstonesWithoutPayloadLoss(t *testing.T) {
	legacySchema := strings.Replace(coreSchemaSQL, "    deleted_at INTEGER,\n    deletion_reason TEXT,\n    payload_purged_at INTEGER,\n", "", 1)
	legacySchema = strings.Replace(legacySchema, `CREATE TABLE IF NOT EXISTS message_payload_purges (
    chat_jid TEXT NOT NULL,
    msg_id TEXT NOT NULL,
    purged_at INTEGER NOT NULL,
    deleted_at INTEGER NOT NULL,
    deletion_reason TEXT NOT NULL,
    PRIMARY KEY (chat_jid, msg_id)
);

`, "", 1)
	db := openLegacyStore(t, 21, legacySchema+`
		INSERT INTO chats(jid, kind, name) VALUES('chat@s.whatsapp.net', 'dm', 'Alice');
		INSERT INTO messages(chat_jid, msg_id, ts, from_me, text, display_text, media_type, filename, revoked, buttons)
		VALUES('chat@s.whatsapp.net', 'mid', 123, 1, 'retained text', 'retained display', 'document', 'proof.pdf', 1, '[{"type":"url","display_text":"Open","url":"https://example.com"}]');
	`)
	msg, err := db.GetMessage("chat@s.whatsapp.net", "mid")
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text != "retained text" || msg.DisplayText != "retained display" || msg.MediaType != "document" || msg.Filename != "proof.pdf" || len(msg.Buttons) != 1 {
		t.Fatalf("migrated payload = %+v", msg)
	}
	if msg.DeletedAt == nil || msg.DeletedAt.Unix() != 123 || msg.DeletionReason != "legacy-whatsapp-revoke" {
		t.Fatalf("migrated tombstone = %v %q", msg.DeletedAt, msg.DeletionReason)
	}
}

func TestTableHasColumnRejectsUnsafeIdentifier(t *testing.T) {
	db := openTestDB(t)

	if _, err := db.tableHasColumn(`messages); DROP TABLE messages; --`, "msg_id"); err == nil {
		t.Fatalf("expected unsafe table identifier to be rejected")
	}
	if _, err := db.tableHasColumn("messages", `msg_id); DROP TABLE messages; --`); err == nil {
		t.Fatalf("expected unsafe column identifier to be rejected")
	}

	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM messages"); got != 0 {
		t.Fatalf("messages table was unexpectedly modified, row count = %d", got)
	}
}

func TestTableHasColumnAllowsSchemaIdentifiers(t *testing.T) {
	db := openTestDB(t)

	hasColumn, err := db.tableHasColumn("messages", "display_text")
	if err != nil {
		t.Fatalf("tableHasColumn: %v", err)
	}
	if !hasColumn {
		t.Fatalf("expected messages.display_text to exist")
	}
}

func TestOpenRepairsRecordedMediaUnavailableMigrationMissingColumn(t *testing.T) {
	legacySchema := strings.Replace(coreSchemaSQL, "    media_unavailable_at INTEGER,\n", "", 1)
	db := openLegacyStore(t, schemaMigrations[len(schemaMigrations)-1].version+1, legacySchema)
	hasColumn, err := db.tableHasColumn("messages", "media_unavailable_at")
	if err != nil {
		t.Fatalf("tableHasColumn: %v", err)
	}
	if !hasColumn {
		t.Fatalf("expected media_unavailable_at repair")
	}
}

func TestOpenMigratesLegacyUnreadCounts(t *testing.T) {
	db := openLegacyStore(t, 18, `
		CREATE TABLE chats (
			jid TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			name TEXT,
			last_message_ts INTEGER,
			archived INTEGER NOT NULL DEFAULT 0,
			pinned INTEGER NOT NULL DEFAULT 0,
			muted_until INTEGER NOT NULL DEFAULT 0,
			unread INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO chats(jid, kind, unread) VALUES
			('counted@s.whatsapp.net', 'dm', 4),
			('marker@s.whatsapp.net', 'dm', -1),
			('read@s.whatsapp.net', 'dm', 0);
	`)
	counted, err := db.GetChat("counted@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GetChat counted: %v", err)
	}
	if !counted.Unread || counted.UnreadCount != 4 {
		t.Fatalf("counted unread = %+v, want unread count 4", counted)
	}
	marker, err := db.GetChat("marker@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GetChat marker: %v", err)
	}
	if !marker.Unread || marker.UnreadCount != 0 {
		t.Fatalf("marker unread = %+v, want unread marker only", marker)
	}
	read, err := db.GetChat("read@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GetChat read: %v", err)
	}
	if read.Unread || read.UnreadCount != 0 {
		t.Fatalf("read unread = %+v, want read count 0", read)
	}
}

func reopenWithMissingTable(t *testing.T, drop string) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wacli.db")
	db := mustOpen(t, path)
	_, err := db.sql.Exec(drop)
	if closeErr := db.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	return mustOpen(t, path)
}

func TestOpenRepairsRecordedCallEventsMigrationMissingTable(t *testing.T) {
	db := reopenWithMissingTable(t, `DROP TABLE call_events`)
	defer db.Close()
	if ok, err := db.tableExists("call_events"); err != nil || !ok {
		t.Fatalf("call_events exists=%v err=%v", ok, err)
	}
	if !indexExists(t, db.sql, "idx_call_events_chat_ts") {
		t.Fatalf("expected call_events chat index to be recreated")
	}
	if _, err := db.ListCallEvents(ListCallEventsParams{Limit: 1}); err != nil {
		t.Fatalf("ListCallEvents after schema repair: %v", err)
	}
}

func TestOpenMigratesGroupHierarchyColumns(t *testing.T) {
	const schema = `
		CREATE TABLE groups (
			jid TEXT PRIMARY KEY,
			name TEXT,
			owner_jid TEXT,
			created_ts INTEGER,
			left_at INTEGER,
			updated_at INTEGER NOT NULL
		);
		INSERT INTO groups(jid, name, updated_at) VALUES('g@g.us', 'Old', 1);
	`
	for _, tc := range []struct {
		name         string
		firstPending int
	}{
		{"without migration table", 1},
		{"before hierarchy migration", 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openLegacyStore(t, tc.firstPending, schema)
			requireColumns(t, db, "groups", "is_parent", "linked_parent_jid")
			if !indexExists(t, db.sql, "idx_groups_linked_parent_jid") {
				t.Fatal("missing linked-parent group index")
			}
		})
	}
}

func TestOpenMigratesContactsSystemNameColumn(t *testing.T) {
	db := openLegacyStore(t, 12, `
		CREATE TABLE contacts (
			jid TEXT PRIMARY KEY,
			phone TEXT,
			push_name TEXT,
			full_name TEXT,
			first_name TEXT,
			business_name TEXT,
			updated_at INTEGER NOT NULL
		);
		INSERT INTO contacts(jid, phone, updated_at) VALUES('111@s.whatsapp.net', '111', 1);
	`)
	requireColumns(t, db, "contacts", "system_name")
}

func TestOpenMigratesStatusMessagesTable(t *testing.T) {
	db := openLegacyStore(t, 17, "")
	if ok, err := db.tableExists("status_messages"); err != nil || !ok {
		t.Fatalf("status_messages exists=%v err=%v", ok, err)
	}
	if !indexExists(t, db.sql, "idx_status_messages_ts") {
		t.Fatalf("expected status_messages timestamp index to exist")
	}
	if err := db.UpsertStatusMessage(UpsertStatusMessageParams{
		MsgID:     "status-after-upgrade",
		Timestamp: nowUTC(),
		FromMe:    true,
		Text:      "after upgrade",
	}); err != nil {
		t.Fatalf("UpsertStatusMessage after migration: %v", err)
	}
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = true
	}
	return cols, rows.Err()
}

func indexExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var found string
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		t.Fatalf("query index %q: %v", name, err)
	}
	return found == name
}

func TestOpenRepairsRecordedMessageLocationsMigrationMissingTable(t *testing.T) {
	db := reopenWithMissingTable(t, `DROP TABLE message_locations`)
	defer db.Close()
	if ok, err := db.tableExists("message_locations"); err != nil || !ok {
		t.Fatalf("message_locations exists=%v err=%v", ok, err)
	}
	if err := db.UpsertMessageLocation(MessageLocation{
		ChatJID: "15551112222@s.whatsapp.net", MsgID: "LOC-1", Latitude: 1, Longitude: 2,
	}); err != nil {
		t.Fatalf("UpsertMessageLocation after schema repair: %v", err)
	}
}
