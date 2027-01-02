package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type migration struct {
	version int
	name    string
	up      func(*DB) error
}

const buttonSearchVersion = 50

var schemaMigrations = []migration{
	{version: 1, name: "core schema", up: migrateCoreSchema},
	{version: 2, name: "messages display_text column", up: migrateMessagesDisplayText},
	{version: 3, name: "messages fts", up: migrateMessagesFTS},
	{version: 4, name: "groups left_at column", up: migrateGroupsLeftAt},
	{version: 5, name: "messages forwarded columns", up: migrateMessagesForwardedColumns},
	{version: 6, name: "messages reaction columns", up: migrateMessagesReactionColumns},
	{version: 7, name: "starred messages", up: migrateStarredMessages},
	{version: 8, name: "messages revoked column", up: migrateMessagesRevokedColumn},
	{version: 9, name: "messages deleted_for_me column", up: migrateMessagesDeletedForMeColumn},
	{version: 10, name: "chat state columns", up: migrateChatStateColumns},
	{version: 11, name: "group hierarchy columns", up: migrateGroupHierarchyColumns},
	{version: 12, name: "contacts system_name column", up: migrateContactsSystemNameColumn},
	{version: 13, name: "messages buttons column", up: migrateMessagesButtonsColumn},
	{version: 14, name: "polls and poll_votes", up: migratePolls},
	{version: 15, name: "call events", up: migrateCallEvents},
	{version: 16, name: "messages edited columns", up: migrateMessagesEditedColumns},
	{version: 17, name: "status messages", up: migrateStatusMessages},
	{version: 18, name: "chat unread count column", up: migrateChatUnreadCountColumn},
	{version: 19, name: "messages quoted columns", up: migrateMessagesQuotedColumns},
	{version: 20, name: "messages media_unavailable_at column", up: migrateMessagesMediaUnavailableColumn},
	{version: 21, name: "message tombstone metadata", up: migrateMessageTombstoneMetadata},
	{version: 22, name: "message local media aliases", up: ensureMessageLocalMediaAliasesTable},
	{version: 23, name: "app state recovery markers", up: migrateAppStateRecoveryMarkers},
	{version: 24, name: "app state recovery intents", up: migrateAppStateRecoveryIntents},
	{version: 25, name: "message locations", up: migrateMessageLocations},
	{version: 26, name: "message identity indexes and selective fts updates", up: migrateMessageIdentityIndexes},
	{version: 27, name: "repair placeholder chat activity", up: migratePlaceholderChatActivity},
	{version: 28, name: "unavailable app state keys", up: migrateUnavailableAppStateKeys},
	{version: 29, name: "message receipts", up: ensureMessageReceiptsTable},
	{version: 30, name: "retrieval identity, revision and sync state", up: migrateRetrieval},
	{version: 31, name: "content-free message change journal", up: migrateChanges},
	{version: 32, name: "message receipt retrieval revisions", up: migrateReceiptRetrieval},
	{version: 33, name: "ordered chat auto-unarchive", up: migrateChatAutoUnarchive},
	{version: 40, name: "message content freshness timestamp", up: migrateMessageContentTimestamp},
	{version: 41, name: "observed WhatsApp Lists", up: migrateLabels},
	{version: 42, name: "group member labels", up: migrateMemberLabels},
	{version: 43, name: "bounded message diagnostics", up: migrateMessageDiagnostics},
	{version: 44, name: "ordered message mentions", up: migrateMentions},
	{version: 45, name: "bounded message edit history", up: migrateEditHistory},
	{version: 46, name: "message arrival journal and send provenance", up: migrateArrivals},
	{version: 47, name: "HD media parent links", up: migrateHDParents},
	{version: 48, name: "message delivery replay state", up: migrateDeliveryState},
	{version: 49, name: "separate archive snapshot boundaries", up: migrateChatAutoUnarchive},
	{version: buttonSearchVersion, name: "search message button labels and URLs", up: migrateButtonSearch},
	{version: 51, name: "incoming scheduled messages", up: migrateScheduledMessages},
	{version: 52, name: "group message author identity", up: migrateGroupAuthorLID},
	{version: 53, name: "messages written by a business AI", up: migrateSentByAI},
}

func migrateGroupAuthorLID(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	if err := d.addMissingColumns("messages", schemaColumn{"group_author_lid", `ALTER TABLE messages ADD COLUMN group_author_lid TEXT`}); err != nil {
		return err
	}
	// Preserve legacy participants before an upsert or LID repair can
	// normalize their address. Avoid scanning and rewriting old archives.
	_, err := d.sql.Exec(`CREATE TABLE IF NOT EXISTS private_group_replies (
		msg_id TEXT PRIMARY KEY, chat_jid TEXT NOT NULL, author_lid TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS private_group_replies_chat ON private_group_replies(chat_jid);
	CREATE INDEX IF NOT EXISTS private_group_replies_author ON private_group_replies(author_lid);
	CREATE TRIGGER IF NOT EXISTS preserve_group_author AFTER UPDATE OF sender_jid ON messages
		WHEN old.chat_jid LIKE '%@g.us' AND old.sender_jid LIKE '%@lid'
		AND new.group_author_lid IS NULL AND new.deleted_at IS NULL AND new.payload_purged_at IS NULL
		BEGIN UPDATE messages SET group_author_lid=old.sender_jid WHERE rowid=new.rowid; END;`)
	return err
}

func migrateDeliveryState(d *DB) error {
	messages, err := d.tableExists("messages")
	if err != nil {
		return err
	}
	if messages {
		if err := d.addMissingColumns("messages",
			schemaColumn{"poll_retries", `ALTER TABLE messages ADD COLUMN poll_retries INTEGER NOT NULL DEFAULT 0`},
			schemaColumn{"awaiting_original", `ALTER TABLE messages ADD COLUMN awaiting_original INTEGER NOT NULL DEFAULT 0`},
			schemaColumn{"original_rowid", `ALTER TABLE messages ADD COLUMN original_rowid INTEGER`},
			schemaColumn{"counted_live", `ALTER TABLE messages ADD COLUMN counted_live INTEGER NOT NULL DEFAULT 0`},
		); err != nil {
			return err
		}
	}
	if exists, err := d.tableExists("chats"); err != nil || !exists {
		return err
	}
	if err := d.addMissingColumns("chats",
		schemaColumn{"pending_read_ids", `ALTER TABLE chats ADD COLUMN pending_read_ids TEXT`},
		schemaColumn{"read_through_ts", `ALTER TABLE chats ADD COLUMN read_through_ts INTEGER`},
		schemaColumn{"read_through_rowid", `ALTER TABLE chats ADD COLUMN read_through_rowid INTEGER`},
		schemaColumn{"history_read_at", `ALTER TABLE chats ADD COLUMN history_read_at INTEGER`},
		schemaColumn{"history_cleared_at", `ALTER TABLE chats ADD COLUMN history_cleared_at INTEGER`},
		schemaColumn{"history_read_order", `ALTER TABLE chats ADD COLUMN history_read_order INTEGER`},
		schemaColumn{"history_marked_at", `ALTER TABLE chats ADD COLUMN history_marked_at INTEGER`},
		schemaColumn{"history_marked_order", `ALTER TABLE chats ADD COLUMN history_marked_order INTEGER`},
		schemaColumn{"history_covered_ts", `ALTER TABLE chats ADD COLUMN history_covered_ts INTEGER`},
		schemaColumn{"history_covered_ids", `ALTER TABLE chats ADD COLUMN history_covered_ids TEXT`},
		schemaColumn{"history_seen_before", `ALTER TABLE chats ADD COLUMN history_seen_before INTEGER`},
		schemaColumn{"history_count_ts", `ALTER TABLE chats ADD COLUMN history_count_ts INTEGER`},
		schemaColumn{"history_reported_count", `ALTER TABLE chats ADD COLUMN history_reported_count INTEGER`},
		schemaColumn{"history_count_order", `ALTER TABLE chats ADD COLUMN history_count_order INTEGER`},
		schemaColumn{"history_unread_order", `ALTER TABLE chats ADD COLUMN history_unread_order INTEGER`},
		schemaColumn{"history_unread_ts", `ALTER TABLE chats ADD COLUMN history_unread_ts INTEGER`},
		schemaColumn{"history_unread_ids", `ALTER TABLE chats ADD COLUMN history_unread_ids TEXT`},
	); err != nil || !messages {
		return err
	}
	// Legacy stores identify unread messages by the same eligible suffix
	// used for read receipts. Preserve it across the first deferred sync.
	_, err = d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS history_delivery_order (
			notification_id TEXT PRIMARY KEY, first_seen INTEGER NOT NULL
		);
		WITH ranked AS (
			SELECT m.rowid AS id, c.unread_count AS n,
				ROW_NUMBER() OVER (PARTITION BY chat_jid ORDER BY ts DESC, m.rowid DESC) AS pos
			FROM chats c JOIN messages m ON m.chat_jid=c.jid
			WHERE c.unread_count>0 AND ` + receiptContent + `
		)
		UPDATE messages SET counted_live=1 WHERE rowid IN (SELECT id FROM ranked WHERE pos<=n)`)
	return err
}

// Zero leaves legacy rows' existing timestamp as their freshness watermark.
func migrateMessageContentTimestamp(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	return d.addMissingColumns("messages",
		schemaColumn{"content_ts", `ALTER TABLE messages ADD COLUMN content_ts INTEGER NOT NULL DEFAULT 0`},
	)
}

func migratePlaceholderChatActivity(d *DB) error {
	for _, table := range []string{"chats", "messages"} {
		exists, err := d.tableExists(table)
		if err != nil || !exists {
			return err
		}
	}
	// Rebuild the derived activity index from local content when its newest row
	// matches. Preserve snapshot activity strictly newer than local history.
	_, err := d.sql.Exec(`
		WITH activity AS (
			SELECT chat_jid, MAX(ts) AS latest,
				MAX(CASE WHEN COALESCE(display_text, '') != '(message)'
					OR TRIM(COALESCE(text, '')) != ''
					OR COALESCE(media_type, '') != ''
					OR revoked != 0 OR deleted_for_me != 0
					THEN ts END) AS content_ts
			FROM messages GROUP BY chat_jid
		)
		UPDATE chats SET last_message_ts = activity.content_ts
		FROM activity WHERE chats.jid = activity.chat_jid
			AND chats.last_message_ts = activity.latest
			AND chats.last_message_ts > COALESCE(activity.content_ts, 0)
	`)
	if err != nil {
		return fmt.Errorf("repair placeholder chat activity: %w", err)
	}
	return nil
}

func migrateMessageIdentityIndexes(d *DB) error {
	hasMessages, err := d.tableExists("messages")
	if err != nil || !hasMessages {
		return err
	}
	if _, err := d.sql.Exec(`
		CREATE INDEX IF NOT EXISTS idx_messages_sender_jid ON messages(sender_jid);
		CREATE INDEX IF NOT EXISTS idx_messages_quoted_sender_jid ON messages(quoted_sender_jid);
	`); err != nil {
		return fmt.Errorf("create message identity indexes: %w", err)
	}
	return migrateMessagesFTS(d)
}

func migrateMessageLocations(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS message_locations (
			chat_jid TEXT NOT NULL,
			msg_id TEXT NOT NULL,
			latitude REAL NOT NULL,
			longitude REAL NOT NULL,
			name TEXT,
			address TEXT,
			is_live INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (chat_jid, msg_id)
		);
	`); err != nil {
		return fmt.Errorf("create message_locations table: %w", err)
	}
	return nil
}

func ensureMessageLocalMediaAliasesTable(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS message_local_media_aliases (
			chat_jid TEXT NOT NULL,
			msg_id TEXT NOT NULL,
			local_path TEXT NOT NULL,
			downloaded_at INTEGER,
			PRIMARY KEY (chat_jid, msg_id, local_path),
			FOREIGN KEY (chat_jid, msg_id) REFERENCES messages(chat_jid, msg_id) ON DELETE CASCADE
		)
	`); err != nil {
		return fmt.Errorf("ensure message local media aliases: %w", err)
	}
	return nil
}

const messageReceiptsSchema = `
 CREATE TABLE IF NOT EXISTS message_receipts (
  chat_jid TEXT NOT NULL,
  msg_id TEXT NOT NULL,
  recipient_jid TEXT NOT NULL,
  status TEXT NOT NULL,
  ts INTEGER NOT NULL,
  PRIMARY KEY (chat_jid, msg_id, recipient_jid),
  FOREIGN KEY (chat_jid) REFERENCES chats(jid) ON DELETE CASCADE
 );
 CREATE INDEX IF NOT EXISTS idx_message_receipts_msg ON message_receipts(chat_jid, msg_id);
`

// ensureMessageReceiptsTable adds the receipt table to stores created before it
// existed. The core schema only runs once, so a new table needs its own step.
func ensureMessageReceiptsTable(d *DB) error {
	if _, err := d.sql.Exec(messageReceiptsSchema); err != nil {
		return fmt.Errorf("ensure message receipts: %w", err)
	}
	return nil
}

// Prerelease retrieval builds occupied 29 and 30 before upstream assigned 29
// to receipts. Move only those exact markers; do not rerun or reseed their
// migrations, which already own durable identities, revisions and checkpoints.
func reconcilePreReleaseRetrievalMigrations(d *DB) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return fmt.Errorf("begin retrieval migration reconciliation: %w", err)
	}
	defer tx.Rollback()
	var legacy int
	if err = tx.QueryRow(`SELECT count(*) FROM schema_migrations
 WHERE (version=29 AND name='retrieval identity, revision and sync state')
 OR (version=30 AND name='content-free message change journal')`).Scan(&legacy); err != nil {
		return fmt.Errorf("inspect prerelease retrieval migrations: %w", err)
	}
	if legacy == 0 {
		return tx.Commit()
	}
	// An interrupted earlier open can already have recorded the new journal
	// marker. Accept matching markers, but never overwrite an unknown migration.
	var conflicts int
	if err = tx.QueryRow(`SELECT count(*) FROM schema_migrations WHERE
 (version=29 AND name NOT IN ('message receipts','retrieval identity, revision and sync state')) OR
 (version=30 AND name NOT IN ('retrieval identity, revision and sync state','content-free message change journal')) OR
 (version=31 AND name!='content-free message change journal')`).Scan(&conflicts); err != nil {
		return fmt.Errorf("inspect retrieval migration conflicts: %w", err)
	}
	if conflicts != 0 {
		return fmt.Errorf("cannot reconcile unknown retrieval migration ownership")
	}
	if _, err = tx.Exec(messageReceiptsSchema); err != nil {
		return fmt.Errorf("reconcile prerelease message receipts: %w", err)
	}
	if _, err = tx.Exec(`
 INSERT OR IGNORE INTO schema_migrations(version,name,applied_at)
 SELECT 31,name,applied_at FROM schema_migrations
 WHERE version=30 AND name='content-free message change journal';
 DELETE FROM schema_migrations WHERE version=30 AND name='content-free message change journal';
 INSERT OR IGNORE INTO schema_migrations(version,name,applied_at)
 SELECT 30,name,applied_at FROM schema_migrations
 WHERE version=29 AND name='retrieval identity, revision and sync state';
 DELETE FROM schema_migrations WHERE version=29 AND name='retrieval identity, revision and sync state';
 INSERT OR IGNORE INTO schema_migrations(version,name,applied_at) VALUES(29,'message receipts',?);
 `, nowUTC().Unix()); err != nil {
		return fmt.Errorf("reconcile prerelease retrieval markers: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit retrieval migration reconciliation: %w", err)
	}
	return nil
}

func migrateAppStateRecoveryMarkers(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS app_state_recovery_required (
			collection TEXT PRIMARY KEY,
			marked_at INTEGER NOT NULL
		)
	`); err != nil {
		return fmt.Errorf("create app state recovery marker table: %w", err)
	}
	return nil
}

func migrateAppStateRecoveryIntents(d *DB) error {
	if err := reconcilePreReleaseAppStateMigrations(d); err != nil {
		return err
	}
	if err := migrateAppStateRecoveryMarkers(d); err != nil {
		return err
	}
	if err := ensureAppStateRecoveryIntents(d); err != nil {
		return err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return fmt.Errorf("begin app state recovery marker handoff: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		INSERT INTO app_state_recovery_intents(collection)
		SELECT legacy.collection
		FROM app_state_recovery_required AS legacy
		WHERE NOT EXISTS (
			SELECT 1 FROM app_state_recovery_intents AS intent
			WHERE intent.collection = legacy.collection
		)
	`); err != nil {
		return fmt.Errorf("copy app state recovery markers to intents: %w", err)
	}
	if _, err := tx.Exec(`DROP TABLE app_state_recovery_required`); err != nil {
		return fmt.Errorf("drop migrated app state recovery markers: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit app state recovery marker handoff: %w", err)
	}
	return nil
}

func reconcilePreReleaseAppStateMigrations(d *DB) error {
	// Pre-release app-state builds used versions 21-23 before main assigned
	// versions 21 and 22 to message tombstones and local media aliases.
	var migrationName string
	err := d.sql.QueryRow(`SELECT name FROM schema_migrations WHERE version = 21`).Scan(&migrationName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("inspect pre-release app state migration: %w", err)
	}
	if err == nil && migrationName == "app state recovery markers" {
		if err := migrateMessageTombstoneMetadata(d); err != nil {
			return fmt.Errorf("reconcile pre-release message tombstone migration: %w", err)
		}
	}

	migrationName = ""
	err = d.sql.QueryRow(`SELECT name FROM schema_migrations WHERE version = 22`).Scan(&migrationName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("inspect pre-release app state migration: %w", err)
	}
	if err == nil && (migrationName == "app state recovery markers" || migrationName == "app state recovery intents") {
		if err := ensureMessageLocalMediaAliasesTable(d); err != nil {
			return fmt.Errorf("reconcile pre-release message local media aliases migration: %w", err)
		}
	}
	return nil
}

// ensureAppStateFullSyncBroken creates the per-collection "latest full sync
// did not verify" flag table. It lives in ensureCurrentSchema like the other
// idempotent guards instead of a numbered migration: older binaries simply
// ignore the extra table, so stores stay forward- and backward-compatible.
func ensureAppStateFullSyncBroken(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS app_state_full_sync_broken (
			collection TEXT PRIMARY KEY,
			marked_at INTEGER NOT NULL
		)
	`); err != nil {
		return fmt.Errorf("create app state full sync verification table: %w", err)
	}
	return nil
}

func ensureAppStateRecoveryIntents(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS app_state_recovery_intents (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			collection TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_app_state_recovery_intents_collection
		ON app_state_recovery_intents(collection)
	`); err != nil {
		return fmt.Errorf("create app state recovery intent table: %w", err)
	}
	return nil
}

func migrateMessageTombstoneMetadata(d *DB) error {
	hasTable, err := d.tableExists("messages")
	if err != nil || !hasTable {
		return err
	}
	if err := ensureMessageTombstoneColumns(d); err != nil {
		return err
	}
	if err := ensureMessagePayloadPurgesTable(d); err != nil {
		return err
	}
	if _, err := d.sql.Exec(`
		UPDATE messages
		SET deleted_at = COALESCE(deleted_at, ts),
			deletion_reason = COALESCE(deletion_reason, CASE
				WHEN deleted_for_me != 0 THEN 'legacy-whatsapp-delete-for-me'
				WHEN revoked != 0 THEN 'legacy-whatsapp-revoke'
			END)
		WHERE revoked != 0 OR deleted_for_me != 0
	`); err != nil {
		return fmt.Errorf("backfill message tombstone metadata: %w", err)
	}
	if _, err := d.sql.Exec(`
		INSERT INTO message_payload_purges(chat_jid, msg_id, purged_at, deleted_at, deletion_reason)
		SELECT chat_jid, msg_id, payload_purged_at, deleted_at, COALESCE(deletion_reason, 'explicit-payload-purge')
		FROM messages
		WHERE payload_purged_at IS NOT NULL
		ON CONFLICT(chat_jid, msg_id) DO UPDATE SET
			purged_at = min(message_payload_purges.purged_at, excluded.purged_at),
			deleted_at = min(message_payload_purges.deleted_at, excluded.deleted_at),
			deletion_reason = COALESCE(NULLIF(message_payload_purges.deletion_reason, ''), excluded.deletion_reason)
	`); err != nil {
		return fmt.Errorf("backfill message payload purge ledger: %w", err)
	}
	return migrateMessagesFTS(d)
}

func ensureMessageTombstoneColumns(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	return d.addMissingColumns("messages",
		schemaColumn{"deleted_at", `ALTER TABLE messages ADD COLUMN deleted_at INTEGER`},
		schemaColumn{"deletion_reason", `ALTER TABLE messages ADD COLUMN deletion_reason TEXT`},
		schemaColumn{"payload_purged_at", `ALTER TABLE messages ADD COLUMN payload_purged_at INTEGER`},
	)
}

func ensureMessagePayloadPurgesTable(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS message_payload_purges (
			chat_jid TEXT NOT NULL,
			msg_id TEXT NOT NULL,
			purged_at INTEGER NOT NULL,
			deleted_at INTEGER NOT NULL,
			deletion_reason TEXT NOT NULL,
			PRIMARY KEY (chat_jid, msg_id)
		)
	`); err != nil {
		return fmt.Errorf("ensure message payload purge ledger: %w", err)
	}
	return nil
}

type schemaColumn struct {
	name string
	ddl  string
}

func (d *DB) addMissingColumns(table string, columns ...schemaColumn) error {
	for _, col := range columns {
		has, err := d.tableHasColumn(table, col.name)
		if err != nil {
			return err
		}
		if !has {
			if _, err := d.sql.Exec(col.ddl); err != nil {
				return fmt.Errorf("add %s.%s column: %w", table, col.name, err)
			}
		}
	}
	return nil
}

func migrateMessagesMediaUnavailableColumn(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	return d.addMissingColumns("messages",
		schemaColumn{"media_unavailable_at", `ALTER TABLE messages ADD COLUMN media_unavailable_at INTEGER`},
	)
}

func (d *DB) ensureSchema() error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		)
	`); err != nil {
		return fmt.Errorf("create schema_migrations table: %w", err)
	}

	if err := reconcilePreReleaseRetrievalMigrations(d); err != nil {
		return err
	}

	applied := map[int]bool{}
	rows, err := d.sql.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("load applied migrations: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			return fmt.Errorf("scan applied migration: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate applied migrations: %w", err)
	}

	for _, m := range schemaMigrations {
		if applied[m.version] {
			continue
		}
		// A build without FTS5 cannot upgrade an existing virtual table.
		// Leave the migration pending for the next FTS-enabled writer.
		if m.version == buttonSearchVersion && !d.detectMessagesFTS() {
			continue
		}
		if err := m.up(d); err != nil {
			return fmt.Errorf("apply migration %03d %s: %w", m.version, m.name, err)
		}
		if _, err := d.sql.Exec(
			`INSERT INTO schema_migrations(version, name, applied_at) VALUES(?, ?, ?)`,
			m.version,
			m.name,
			nowUTC().Unix(),
		); err != nil {
			return fmt.Errorf("record migration %03d: %w", m.version, err)
		}
	}

	return d.ensureCurrentSchema()
}

func (d *DB) ensureCurrentSchema() error {
	if err := migrateMessageContentTimestamp(d); err != nil {
		return err
	}
	// An interrupted or prerelease migration can leave a version marker without its schema.
	for _, check := range []struct {
		name  string
		apply func(*DB) error
	}{
		{"current polls schema", migratePolls},
		{"current call events schema", migrateCallEvents},
		{"current messages edited columns", migrateMessagesEditedColumns},
		{"current status messages schema", migrateStatusMessages},
		{"current chat unread count column", migrateChatUnreadCountColumn},
		{"current messages quoted columns", migrateMessagesQuotedColumns},
		{"current messages media unavailable column", migrateMessagesMediaUnavailableColumn},
		{"current message tombstone columns", ensureMessageTombstoneColumns},
		{"current message payload purge ledger", ensureMessagePayloadPurgesTable},
		{"current message local media aliases", ensureMessageLocalMediaAliasesTable},
		{"current app state recovery intents", ensureAppStateRecoveryIntents},
		{"current app state full sync verification flags", ensureAppStateFullSyncBroken},
		{"current message locations schema", migrateMessageLocations},
		{"unavailable app state keys", migrateUnavailableAppStateKeys},
		{"chat auto-unarchive state", migrateChatAutoUnarchive},
	} {
		if err := check.apply(d); err != nil {
			return fmt.Errorf("ensure %s: %w", check.name, err)
		}
	}
	return nil
}

func migrateGroupsLeftAt(d *DB) error {
	return d.addMissingColumns("groups",
		schemaColumn{"left_at", `ALTER TABLE groups ADD COLUMN left_at INTEGER`},
	)
}

func migrateMessagesDisplayText(d *DB) error {
	hasDisplayText, err := d.tableHasColumn("messages", "display_text")
	if err != nil {
		return err
	}
	if hasDisplayText {
		return nil
	}
	if _, err := d.sql.Exec(`ALTER TABLE messages ADD COLUMN display_text TEXT`); err != nil {
		return fmt.Errorf("add display_text column: %w", err)
	}
	return nil
}

func migrateMessagesForwardedColumns(d *DB) error {
	return d.addMissingColumns("messages",
		schemaColumn{"is_forwarded", `ALTER TABLE messages ADD COLUMN is_forwarded INTEGER NOT NULL DEFAULT 0`},
		schemaColumn{"forwarding_score", `ALTER TABLE messages ADD COLUMN forwarding_score INTEGER NOT NULL DEFAULT 0`},
	)
}

func migrateMessagesReactionColumns(d *DB) error {
	return d.addMissingColumns("messages",
		schemaColumn{"reaction_to_id", `ALTER TABLE messages ADD COLUMN reaction_to_id TEXT`},
		schemaColumn{"reaction_emoji", `ALTER TABLE messages ADD COLUMN reaction_emoji TEXT`},
	)
}

func migrateMessagesQuotedColumns(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	return d.addMissingColumns("messages",
		schemaColumn{"quoted_msg_id", `ALTER TABLE messages ADD COLUMN quoted_msg_id TEXT`},
		schemaColumn{"quoted_sender_jid", `ALTER TABLE messages ADD COLUMN quoted_sender_jid TEXT`},
	)
}

func migrateStarredMessages(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS starred (
			chat_jid TEXT NOT NULL,
			msg_id TEXT NOT NULL,
			sender_jid TEXT,
			from_me INTEGER NOT NULL DEFAULT 0,
			starred_at INTEGER NOT NULL,
			PRIMARY KEY (chat_jid, msg_id)
		);
		CREATE INDEX IF NOT EXISTS idx_starred_starred_at ON starred(starred_at);
	`); err != nil {
		return fmt.Errorf("create starred table: %w", err)
	}
	return nil
}

func migrateMessagesRevokedColumn(d *DB) error {
	if err := d.addMissingColumns("messages",
		schemaColumn{"revoked", `ALTER TABLE messages ADD COLUMN revoked INTEGER NOT NULL DEFAULT 0`},
	); err != nil {
		return err
	}
	return migrateMessagesFTS(d)
}

func migrateMessagesDeletedForMeColumn(d *DB) error {
	if err := d.addMissingColumns("messages",
		schemaColumn{"deleted_for_me", `ALTER TABLE messages ADD COLUMN deleted_for_me INTEGER NOT NULL DEFAULT 0`},
	); err != nil {
		return err
	}
	return migrateMessagesFTS(d)
}

func migrateChatStateColumns(d *DB) error {
	return d.addMissingColumns("chats",
		schemaColumn{"archived", `ALTER TABLE chats ADD COLUMN archived INTEGER NOT NULL DEFAULT 0`},
		schemaColumn{"pinned", `ALTER TABLE chats ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0`},
		schemaColumn{"muted_until", `ALTER TABLE chats ADD COLUMN muted_until INTEGER NOT NULL DEFAULT 0`},
		schemaColumn{"unread", `ALTER TABLE chats ADD COLUMN unread INTEGER NOT NULL DEFAULT 0`},
	)
}

func migrateChatUnreadCountColumn(d *DB) error {
	hasChats, err := d.tableExists("chats")
	if err != nil || !hasChats {
		return err
	}
	hasUnreadCount, err := d.tableHasColumn("chats", "unread_count")
	if err != nil {
		return err
	}
	if hasUnreadCount {
		return nil
	}
	if _, err := d.sql.Exec(`ALTER TABLE chats ADD COLUMN unread_count INTEGER NOT NULL DEFAULT 0`); err != nil {
		return fmt.Errorf("add chats.unread_count column: %w", err)
	}
	hasUnread, err := d.tableHasColumn("chats", "unread")
	if err != nil || !hasUnread {
		return err
	}
	if _, err := d.sql.Exec(`
		UPDATE chats
		SET unread_count = CASE
			WHEN COALESCE(unread, 0) > 0 THEN COALESCE(unread, 0)
			ELSE 0
		END
	`); err != nil {
		return fmt.Errorf("migrate chats unread counts: %w", err)
	}
	if _, err := d.sql.Exec(`
		UPDATE chats
		SET unread = CASE WHEN COALESCE(unread, 0) != 0 THEN 1 ELSE 0 END
	`); err != nil {
		return fmt.Errorf("migrate chats unread markers: %w", err)
	}
	return nil
}

func migrateGroupHierarchyColumns(d *DB) error {
	if err := d.addMissingColumns("groups",
		schemaColumn{"is_parent", `ALTER TABLE groups ADD COLUMN is_parent INTEGER NOT NULL DEFAULT 0`},
		schemaColumn{"linked_parent_jid", `ALTER TABLE groups ADD COLUMN linked_parent_jid TEXT`},
	); err != nil {
		return err
	}
	if _, err := d.sql.Exec(`CREATE INDEX IF NOT EXISTS idx_groups_linked_parent_jid ON groups(linked_parent_jid)`); err != nil {
		return fmt.Errorf("create groups linked-parent index: %w", err)
	}
	return nil
}

func migrateMessagesButtonsColumn(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	return d.addMissingColumns("messages",
		schemaColumn{"buttons", `ALTER TABLE messages ADD COLUMN buttons TEXT`},
	)
}

func migrateMessagesEditedColumns(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	return d.addMissingColumns("messages",
		schemaColumn{"edited", `ALTER TABLE messages ADD COLUMN edited INTEGER NOT NULL DEFAULT 0`},
		schemaColumn{"edited_ts", `ALTER TABLE messages ADD COLUMN edited_ts INTEGER NOT NULL DEFAULT 0`},
	)
}

func migratePolls(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS polls (
			chat_jid          TEXT NOT NULL,
			msg_id            TEXT NOT NULL,
			sender_jid        TEXT,
			question          TEXT NOT NULL,
			options_json      TEXT NOT NULL,
			selectable_count  INTEGER NOT NULL DEFAULT 1,
			created_ts        INTEGER NOT NULL,
			PRIMARY KEY (chat_jid, msg_id)
		);
		CREATE INDEX IF NOT EXISTS idx_polls_chat_ts ON polls(chat_jid, created_ts);

		CREATE TABLE IF NOT EXISTS poll_votes (
			chat_jid              TEXT NOT NULL,
			poll_msg_id           TEXT NOT NULL,
			voter_jid             TEXT NOT NULL,
			vote_msg_id           TEXT NOT NULL,
			selected_options_json TEXT NOT NULL,
			ts                    INTEGER NOT NULL,
			PRIMARY KEY (chat_jid, poll_msg_id, voter_jid)
		);
		CREATE INDEX IF NOT EXISTS idx_poll_votes_poll ON poll_votes(chat_jid, poll_msg_id);
	`); err != nil {
		return fmt.Errorf("create polls tables: %w", err)
	}
	return nil
}

func migrateCallEvents(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS call_events (
			rowid INTEGER PRIMARY KEY AUTOINCREMENT,
			chat_jid TEXT NOT NULL,
			chat_name TEXT,
			sender_jid TEXT,
			sender_name TEXT,
			call_id TEXT NOT NULL,
			msg_id TEXT,
			event_type TEXT NOT NULL,
			direction TEXT,
			media TEXT,
			outcome TEXT,
			reason TEXT,
			call_type TEXT,
			duration_secs INTEGER NOT NULL DEFAULT 0,
			ts INTEGER NOT NULL,
			participants TEXT,
			UNIQUE(chat_jid, call_id, event_type, ts),
			FOREIGN KEY (chat_jid) REFERENCES chats(jid) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS idx_call_events_chat_ts ON call_events(chat_jid, ts);
		CREATE INDEX IF NOT EXISTS idx_call_events_ts ON call_events(ts);
	`); err != nil {
		return fmt.Errorf("create call_events table: %w", err)
	}
	return nil
}

func migrateStatusMessages(d *DB) error {
	if _, err := d.sql.Exec(`
		CREATE TABLE IF NOT EXISTS status_messages (
			rowid INTEGER PRIMARY KEY AUTOINCREMENT,
			msg_id TEXT NOT NULL UNIQUE,
			ts INTEGER NOT NULL,
			from_me INTEGER NOT NULL,
			sender_jid TEXT,
			sender_name TEXT,
			text TEXT,
			media_type TEXT,
			media_caption TEXT,
			filename TEXT,
			mime_type TEXT,
			direct_path TEXT,
			media_key BLOB,
			file_sha256 BLOB,
			file_enc_sha256 BLOB,
			file_length INTEGER,
			background_color TEXT,
			font INTEGER
		);
		CREATE INDEX IF NOT EXISTS idx_status_messages_ts ON status_messages(ts);
	`); err != nil {
		return fmt.Errorf("create status_messages table: %w", err)
	}
	return migrateStatusMessageMediaColumns(d)
}

func migrateContactsSystemNameColumn(d *DB) error {
	if exists, err := d.tableExists("contacts"); err != nil || !exists {
		return err
	}
	return d.addMissingColumns("contacts",
		schemaColumn{"system_name", `ALTER TABLE contacts ADD COLUMN system_name TEXT`},
	)
}

func migrateMessagesFTS(d *DB) error {
	// Rebuilding/changing the index invalidates any outstanding ranked cursor.
	if exists, err := d.tableExists("retrieval_state"); err != nil {
		return err
	} else if exists {
		if _, err := d.sql.Exec(`UPDATE retrieval_state SET revision=revision+1 WHERE id=1`); err != nil {
			return err
		}
	}

	ftsExists, err := d.tableExists("messages_fts")
	if err != nil {
		return err
	}
	if ftsExists {
		hasDisplay, err := d.tableHasColumn("messages_fts", "display_text")
		if err != nil {
			return err
		}
		if !hasDisplay {
			if _, err := d.sql.Exec(`DROP TABLE IF EXISTS messages_fts`); err != nil {
				return fmt.Errorf("drop messages_fts: %w", err)
			}
			ftsExists = false
		}
	}

	if !ftsExists {
		if _, err := d.sql.Exec(`
			CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
				text,
				media_caption,
				filename,
				chat_name,
				sender_name,
				display_text
			)
		`); err != nil {
			// Continue without FTS (fallback to LIKE).
			d.ftsEnabled = false
			return nil
		}
	}

	if _, err := d.sql.Exec(messageFTSTriggers(false)); err != nil {
		d.ftsEnabled = false
		return nil
	}

	if !ftsExists {
		if _, err := d.sql.Exec(`
			INSERT INTO messages_fts(rowid, text, media_caption, filename, chat_name, sender_name, display_text)
			SELECT rowid,
			       COALESCE(text,''),
			       COALESCE(media_caption,''),
			       COALESCE(filename,''),
			       COALESCE(chat_name,''),
			       COALESCE(sender_name,''),
			       COALESCE(display_text,'')
			FROM messages
			WHERE deleted_at IS NULL
		`); err != nil {
			d.ftsEnabled = false
			return nil
		}
	}

	d.ftsEnabled = true
	return nil
}

// Early migrations install triggers before the buttons column exists.
func messageFTSTriggers(withButtons bool) string {
	var extra, changed string
	if withButtons {
		extra = " || " + buttonSearchText("new.buttons")
		changed = " OR old.buttons IS NOT new.buttons"
	}
	return `
		DROP TRIGGER IF EXISTS messages_ai;
		DROP TRIGGER IF EXISTS messages_ad;
		DROP TRIGGER IF EXISTS messages_au;

		CREATE TRIGGER messages_ai AFTER INSERT ON messages WHEN new.deleted_at IS NULL BEGIN
			INSERT INTO messages_fts(rowid, text, media_caption, filename, chat_name, sender_name, display_text)
			VALUES (new.rowid, COALESCE(new.text,''), COALESCE(new.media_caption,''), COALESCE(new.filename,''), COALESCE(new.chat_name,''), COALESCE(new.sender_name,''), COALESCE(new.display_text,'')` + extra + `);
		END;

		CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
			DELETE FROM messages_fts WHERE rowid = old.rowid;
		END;

		CREATE TRIGGER messages_au AFTER UPDATE ON messages
		WHEN old.rowid IS NOT new.rowid
			OR old.deleted_at IS NOT new.deleted_at
			OR old.text IS NOT new.text
			OR old.media_caption IS NOT new.media_caption
			OR old.filename IS NOT new.filename
			OR old.chat_name IS NOT new.chat_name
			OR old.sender_name IS NOT new.sender_name
			OR old.display_text IS NOT new.display_text` + changed + `
		BEGIN
			DELETE FROM messages_fts WHERE rowid = old.rowid;
			INSERT INTO messages_fts(rowid, text, media_caption, filename, chat_name, sender_name, display_text)
			SELECT new.rowid, COALESCE(new.text,''), COALESCE(new.media_caption,''), COALESCE(new.filename,''), COALESCE(new.chat_name,''), COALESCE(new.sender_name,''), COALESCE(new.display_text,'')` + extra + `
			WHERE new.deleted_at IS NULL;
		END;
	`
}

// Keep the existing FTS layout. Only rows with buttons need to be reindexed.
// Never update the message rows themselves: that would emit journal entries.
func migrateButtonSearch(d *DB) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(messageFTSTriggers(true)); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE messages_fts SET display_text=COALESCE(m.display_text,'') || ` + buttonSearchText("m.buttons") + `
		FROM messages m WHERE messages_fts.rowid=m.rowid AND m.buttons IS NOT NULL AND m.deleted_at IS NULL`); err != nil {
		return err
	}
	// An archive without buttons has unchanged rankings and valid cursors.
	if _, err := tx.Exec(`UPDATE retrieval_state SET revision=revision+1 WHERE id=1 AND changes()>0`); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) tableExists(table string) (bool, error) {
	row := d.sql.QueryRow(`SELECT 1 FROM sqlite_master WHERE name = ? AND type IN ('table','view')`, table)
	var one int
	if err := row.Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (d *DB) tableHasColumn(table, column string) (bool, error) {
	query, err := tableInfoPragma(table)
	if err != nil {
		return false, fmt.Errorf("tableHasColumn table: %w", err)
	}
	if !isSQLiteIdentifier(column) {
		return false, fmt.Errorf("tableHasColumn column: invalid SQLite identifier %q", column)
	}
	rows, err := d.sql.Query(query)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid     int
			name    string
			colType string
			notNull int
			pk      int
			dflt    sql.NullString
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func tableInfoPragma(table string) (string, error) {
	switch table {
	case "chats":
		return `PRAGMA table_info("chats")`, nil
	case "contacts":
		return `PRAGMA table_info("contacts")`, nil
	case "groups":
		return `PRAGMA table_info("groups")`, nil
	case "messages":
		return `PRAGMA table_info("messages")`, nil
	case "messages_fts":
		return `PRAGMA table_info("messages_fts")`, nil
	case "scheduled_messages":
		return `PRAGMA table_info("scheduled_messages")`, nil
	case "status_messages":
		return `PRAGMA table_info("status_messages")`, nil
	default:
		return "", fmt.Errorf("unsupported table %q", table)
	}
}

func isSQLiteIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') {
			continue
		}
		if i > 0 && '0' <= c && c <= '9' {
			continue
		}
		return false
	}
	return true
}

func migrateUnavailableAppStateKeys(d *DB) error {
	_, err := d.sql.Exec(`CREATE TABLE IF NOT EXISTS unavailable_app_state_keys (
  account_jid TEXT NOT NULL,
  key_id BLOB NOT NULL,
  PRIMARY KEY(account_jid,key_id)
 )`)
	return err
}
