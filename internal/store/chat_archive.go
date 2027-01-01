package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

func migrateChatAutoUnarchive(d *DB) error {
	hasChats, err := d.tableExists("chats")
	if err != nil || !hasChats {
		return err
	}
	for _, column := range []string{"archive_action_ms", "archive_incoming_ms", "archive_cleared_ms", "archive_setting_min_ms", "archive_snapshot_ms", "read_marker_cleared_ms", "read_reply_clear_order"} {
		exists, err := d.tableHasColumn("chats", column)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := d.sql.Exec("ALTER TABLE chats ADD COLUMN " + column + " INTEGER NOT NULL DEFAULT 0"); err != nil {
				return fmt.Errorf("add chat archive boundary: %w", err)
			}
		}
	}
	_, err = d.sql.Exec(`CREATE TABLE IF NOT EXISTS chat_archive_setting (
 id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL, timestamp_ms INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS chat_archive_snapshot_pending (
 id INTEGER PRIMARY KEY AUTOINCREMENT, fields BLOB NOT NULL
)`)
	return err
}

// Missing preferences and archive timestamps are unknown, never the default
// phone preference. A complete regular_low snapshot can settle both on upgrade.
func (d *DB) ChatArchiveRecoveryRequired() (bool, error) {
	var required bool
	err := d.sql.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM chat_archive_setting WHERE id=1)
 OR EXISTS(SELECT 1 FROM chat_archive_snapshot_pending)
 OR EXISTS(SELECT 1 FROM chats WHERE archived != 0 AND archive_action_ms=0 AND archive_snapshot_ms=0)`).Scan(&required)
	return required, err
}

// Record field identities, never message contents. After a restart an
// omitted field cannot prove that a previously failed mutation was stored.
type ChatArchiveField struct {
	Kind        string
	Chat        string
	Version     uint64
	ActionMS    int64
	Pinned      bool
	ReadThrough int64
	ReadIDs     []string
}

// Row zero holds the ordered writer's obligations. Positive rows protect
// mutations already dispatched by the SDK but still waiting for completion.
func (d *DB) PendingChatArchiveFields() ([]ChatArchiveField, int64, error) {
	rows, err := d.sql.Query("SELECT id,fields FROM chat_archive_snapshot_pending ORDER BY id")
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var through int64
	var fields []ChatArchiveField
	for rows.Next() {
		var encoded []byte
		if err := rows.Scan(&through, &encoded); err != nil {
			return nil, 0, err
		}
		var batch []ChatArchiveField
		if err := json.Unmarshal(encoded, &batch); err != nil {
			return nil, 0, err
		}
		fields = append(fields, batch...)
	}
	return fields, through, rows.Err()
}

func (d *DB) AdmitChatArchiveFields(fields []ChatArchiveField) (int64, error) {
	encoded, err := json.Marshal(fields)
	if err != nil {
		return 0, err
	}
	result, err := d.sql.Exec("INSERT INTO chat_archive_snapshot_pending(fields) VALUES(?)", encoded)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (d *DB) BeginChatArchiveSnapshot(fields []ChatArchiveField, through int64, admissions []int64) error {
	encoded, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO chat_archive_snapshot_pending(id,fields) VALUES(0,?)
    ON CONFLICT(id) DO UPDATE SET fields=excluded.fields`, encoded); err != nil {
		return err
	}
	// A private startup batch can overtake an unfinished public dispatch.
	// Consume only the rows transferred to this writer, plus old-process rows.
	ids, err := json.Marshal(admissions)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM chat_archive_snapshot_pending WHERE id>0 AND (id<=? OR id IN (SELECT value FROM json_each(?)))", through, string(ids)); err != nil {
		return err
	}
	return tx.Commit()
}

// SettleChatArchiveRecovery fills gaps only after a complete snapshot persists.
// A local boundary orders incoming messages, never real archive actions: a
// later phone delta can predate the time we finished writing the snapshot.
func (d *DB) SettleChatArchiveRecovery(at time.Time) error {
	if at.IsZero() {
		return nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO chat_archive_setting(id,enabled,timestamp_ms) VALUES(1,0,0)
 ON CONFLICT(id) DO NOTHING`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE chats SET archive_snapshot_ms=? WHERE archived != 0 AND archive_action_ms=0 AND archive_snapshot_ms=0`, at.UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM chat_archive_snapshot_pending WHERE id=0"); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) ArchiveSettingTime() (int64, error) {
	var ms int64
	err := d.sql.QueryRow("SELECT COALESCE((SELECT timestamp_ms FROM chat_archive_setting WHERE id=1),0)").Scan(&ms)
	return ms, err
}

func (d *DB) SetChatArchiveSetting(enabled bool, timestamp time.Time) error {
	if timestamp.IsZero() {
		return nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO chat_archive_setting(id,enabled,timestamp_ms) VALUES(1,?,?)
 ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled,timestamp_ms=excluded.timestamp_ms
	 WHERE excluded.timestamp_ms >= chat_archive_setting.timestamp_ms`, boolToInt(enabled), timestamp.UnixMilli()); err != nil {
		return err
	}
	if err := reconcileChatArchive(tx, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) ApplyChatArchive(jid string, archived bool, timestamp time.Time) error {
	_, err := d.ApplyChatArchiveAction(jid, archived, timestamp, true, false)
	return err
}

// ArchiveUnpinEligible captures the incoming-message guard before buffering.
// An arrival during the wait may undo the archive but cannot undo its unpin.
func (d *DB) ArchiveUnpinEligible(jid string, at time.Time) (bool, error) {
	var eligible bool
	err := d.sql.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM chats WHERE jid=? AND MAX(archive_action_ms,archive_cleared_ms)>?)`, jid, at.UnixMilli()).Scan(&eligible)
	return eligible, err
}

// ApplyChatArchiveAction reports whether this action also wrote the pin.
// A delayed archive must preserve a newer independent pin.
func (d *DB) ApplyChatArchiveAction(jid string, archived bool, timestamp time.Time, unpin, eligibleAtDispatch bool) (bool, error) {
	if timestamp.IsZero() && unpin {
		err := d.SetChatArchived(jid, archived)
		return archived && err == nil, err
	}
	if timestamp.IsZero() {
		timestamp = time.UnixMilli(0)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO chats(jid,kind) VALUES(?,'unknown') ON CONFLICT(jid) DO NOTHING`, jid); err != nil {
		return false, err
	}
	// A replay at the same timestamp must not re-archive a newer arrival.
	var applied bool
	err = tx.QueryRow(`UPDATE chats SET
 archived=CASE WHEN ? AND ? >= archive_cleared_ms THEN 1 ELSE 0 END,
 pinned=CASE WHEN ? AND (? OR ? >= archive_cleared_ms) THEN 0 ELSE pinned END, archive_action_ms=?, archive_snapshot_ms=0
 WHERE jid=? AND ? >= archive_action_ms RETURNING archived`, archived, timestamp.UnixMilli(), archived && unpin, eligibleAtDispatch, timestamp.UnixMilli(), timestamp.UnixMilli(), jid, timestamp.UnixMilli()).Scan(&applied)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err := reconcileChatArchive(tx, jid); err != nil {
		return false, err
	}
	return err == nil && unpin && (applied || (archived && eligibleAtDispatch)), tx.Commit()
}

// ReconcileChatArchiveIncoming runs behind an in-flight app-state replay while
// the original message and incoming boundary remain committed atomically.
func (d *DB) ReconcileChatArchiveIncoming(jid, id string, timestamp time.Time) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := recordChatArchiveIncoming(tx, jid, id, timestamp, 0, 0, true); err != nil {
		return err
	}
	return tx.Commit()
}

func recordChatArchiveIncoming(tx *sql.Tx, jid, id string, timestamp time.Time, observedMS, settingObservedMS int64, stored bool) error {
	if timestamp.IsZero() {
		return nil
	}
	// Message stanzas have second precision. Within that second, a first
	// live delivery observed after a known action wins; later actions retain
	// their real millisecond ordering, and duplicate deliveries never enter here.
	// A local snapshot time must never advance the recorded message time.
	ms := timestamp.UnixMilli()
	if _, err := tx.Exec(`UPDATE chats SET archive_incoming_ms=MAX(archive_incoming_ms,?,
 CASE WHEN ?/1000=?/1000 THEN ?+1 ELSE 0 END,
 CASE WHEN archive_action_ms/1000=?/1000 THEN archive_action_ms+1 ELSE 0 END,
 COALESCE((SELECT CASE WHEN timestamp_ms/1000=?/1000 THEN timestamp_ms+1 ELSE 0 END
 FROM chat_archive_setting WHERE id=1),0)),
 archive_setting_min_ms=MAX(archive_setting_min_ms,?) WHERE jid=?
 AND NOT EXISTS(SELECT 1 FROM message_payload_purges WHERE chat_jid=? AND msg_id=?)
 AND COALESCE((SELECT (? OR (COALESCE(display_text,'')='(message)' AND TRIM(COALESCE(text,''))=''
 AND COALESCE(media_type,'')='' AND COALESCE(buttons,'')=''))
 AND from_me=0 AND edited=0 AND revoked=0 AND deleted_for_me=0
 AND deleted_at IS NULL AND payload_purged_at IS NULL
 AND COALESCE(reaction_to_id,'')='' AND COALESCE(reaction_emoji,'')=''
 FROM messages WHERE chat_jid=? AND msg_id=?),?)`, ms, observedMS, ms, observedMS, ms, ms, settingObservedMS, jid, jid, id, stored, jid, id, !stored); err != nil {
		return err
	}
	return reconcileChatArchive(tx, jid)
}

const incomingClearsArchive = `MAX(archive_action_ms,archive_snapshot_ms) > 0
 AND archive_incoming_ms > MAX(archive_action_ms,archive_snapshot_ms)
 AND EXISTS(SELECT 1 FROM chat_archive_setting WHERE id=1 AND enabled=1
   AND timestamp_ms >= archive_setting_min_ms
   AND archive_incoming_ms > timestamp_ms)`

func reconcileChatArchive(tx *sql.Tx, jid string) error {
	query := `UPDATE chats SET archived=0,
 -- A fallback only orders arrivals. A later real archive still
 -- owns its unpin even when the newer message keeps the chat open.
 archive_cleared_ms=CASE WHEN archive_action_ms>0 THEN MAX(archive_cleared_ms,archive_incoming_ms) ELSE archive_cleared_ms END
 WHERE ` + incomingClearsArchive
	var args []any
	if jid != "" {
		query += " AND jid=?"
		args = append(args, jid)
	}
	_, err := tx.Exec(query, args...)
	return err
}

// Shared by the read-only projection and the durable identity merge.
// An action supersedes a snapshot, even if the snapshot was taken later.
func mergedArchiveFields(snapshot bool) string {
	snapshotMS := "0"
	if snapshot {
		snapshotMS = "MAX(src.archive_snapshot_ms,dst.archive_snapshot_ms)"
	}
	return `
 CASE WHEN src.archive_action_ms > dst.archive_action_ms THEN src.archived
   WHEN dst.archive_action_ms=0 THEN MAX(src.archived,dst.archived) ELSE dst.archived END AS archived,
 MAX(src.archive_action_ms,dst.archive_action_ms) AS archive_action_ms,
 CASE WHEN MAX(src.archive_action_ms,dst.archive_action_ms)=0
   THEN ` + snapshotMS + ` ELSE 0 END AS archive_snapshot_ms,
 MAX(src.archive_incoming_ms,dst.archive_incoming_ms) AS archive_incoming_ms,
 MAX(src.archive_setting_min_ms,dst.archive_setting_min_ms) AS archive_setting_min_ms,
 MAX(src.archive_cleared_ms,dst.archive_cleared_ms) AS archive_cleared_ms`
}

const archiveAlreadyCleared = `archive_action_ms > 0 AND archive_cleared_ms > archive_action_ms`

// A metadata-only phone row has zero here. Explicit unmute clears both rows.
const mergedMute = `COALESCE(NULLIF(dst.muted_until,0),src.muted_until)`

func migrateLIDChatArchive(tx *sql.Tx, lid, phone string) error {
	if _, err := tx.Exec(`UPDATE chats AS dst SET
 (archived,archive_action_ms,archive_snapshot_ms,archive_incoming_ms,archive_setting_min_ms,archive_cleared_ms)
   =(SELECT `+mergedArchiveFields(true)+`),
 muted_until=`+mergedMute+`,
 read_marker_cleared_ms=MAX(src.read_marker_cleared_ms,dst.read_marker_cleared_ms),
 read_reply_clear_order=MAX(src.read_reply_clear_order,dst.read_reply_clear_order)
 FROM chats AS src WHERE src.jid=? AND dst.jid=?`, lid, phone); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE chats SET archived=0 WHERE jid=? AND `+archiveAlreadyCleared, phone); err != nil {
		return err
	}
	return reconcileChatArchive(tx, phone)
}
