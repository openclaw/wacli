package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ClearChatUnreadThrough reduces the count without resurrecting messages that
// a later read already cleared. The update and recount share one SQLite snapshot.
func (d *DB) ClearChatUnreadThrough(jid string, through time.Time, ids []string) error {
	return d.ClearChatUnreadThroughAt(jid, through, ids, false, nowUTC())
}

// ClearChatUnreadThroughPreservingMarker keeps a marker-only chat unread when
// readable messages remain beyond an explicit handled boundary. There is no
// count to reduce in that case; clearing the marker would acknowledge them all.
func (d *DB) ClearChatUnreadThroughPreservingMarker(jid string, through time.Time, ids []string) error {
	return d.ClearChatUnreadThroughAt(jid, through, ids, true, nowUTC())
}

// ClearChatUnreadThroughAt separates the last read message from the time
// the phone performed the read, which can precede offline delivery.
func (d *DB) ClearChatUnreadThroughAt(jid string, through time.Time, ids []string, preserveMarker bool, at time.Time) error {
	if at.IsZero() {
		at = nowUTC()
	}
	jid = strings.TrimSpace(jid)
	if jid == "" {
		return fmt.Errorf("chat JID is required")
	}
	if through.IsZero() {
		return d.SetChatUnread(jid, false)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids = uniqueNonEmptyStrings(ids)
	if len(ids) > 0 {
		if err := savePendingReadAnchors(tx, jid, ids, at); err != nil {
			return err
		}
	}
	if err := clearChatUnreadThrough(tx, jid, through, ids, preserveMarker, at, ""); err != nil {
		return err
	}
	return tx.Commit()
}

const resolvedReadAnchor = "awaiting_original=0 AND (COALESCE(display_text,'') != '(message)' OR TRIM(COALESCE(text,'')) != '' OR deleted_at IS NOT NULL OR revoked != 0 OR deleted_for_me != 0)"

func (d *DB) ReceiptAnchorTimestamp(chat, id string) (time.Time, error) {
	var ts int64
	err := d.sql.QueryRow(`SELECT ts FROM messages WHERE chat_jid=? AND msg_id=? AND `+resolvedReadAnchor, chat, id).Scan(&ts)
	return fromUnix(ts), err
}

// An older receipt may name a missing message beyond a later partial
// read. Save unresolved IDs even if the receipt cannot change counts yet.
func savePendingReadAnchors(tx *sql.Tx, jid string, ids []string, at time.Time) error {
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`
  INSERT INTO chats(jid, kind, pending_read_ids)
  SELECT ?, 'unknown', json_group_object(value,?) FROM json_each(?) AS ids
  WHERE NOT EXISTS (SELECT 1 FROM messages WHERE chat_jid=? AND msg_id=ids.value AND `+resolvedReadAnchor+`)
  HAVING COUNT(*)>0
  ON CONFLICT(jid) DO UPDATE SET pending_read_ids=(
    SELECT json_group_object(key,read_at) FROM (
      SELECT key,MAX(value) AS read_at FROM (
        SELECT key,value FROM json_each(chats.pending_read_ids)
        UNION ALL SELECT key,value FROM json_each(excluded.pending_read_ids)
      ) GROUP BY key
    ))`, jid, unix(at), string(raw), jid)
	return err
}

func clearChatUnreadThrough(db *sql.Tx, jid string, through time.Time, ids []string, preserveMarker bool, at time.Time, pendingID string) error {
	// A newly stored reply clears a marker even when its message time
	// precedes the marker. It must not date the reply at replay time.
	newReply := at.IsZero()
	if newReply {
		at = through
	}
	args := []any{unix(through)}
	boundary := "0"
	ids = uniqueNonEmptyStrings(ids)
	if len(ids) > 0 {
		boundary = "(SELECT COALESCE(MAX(rowid),0) FROM messages WHERE chat_jid = ? AND ts = ? AND " + resolvedReadAnchor + " AND msg_id IN (" + strings.TrimRight(strings.Repeat("?,", len(ids)), ",") + "))"
		args = append(args, jid, unix(through))
		for _, id := range ids {
			args = append(args, id)
		}
	}
	args = append(args, jid, pendingID, jid, len(ids) == 0, unix(at), preserveMarker, len(ids) == 0, newReply || !preserveMarker)
	_, err := db.ExecContext(storeCtx(), `
  WITH position AS (SELECT ? AS ts, `+boundary+` AS row_id),
  remaining AS (
   SELECT COUNT(*) AS count FROM messages, position
   WHERE chat_jid = ? AND msg_id != ? AND from_me = 0
    AND COALESCE(reaction_to_id, '') = ''
    AND COALESCE(reaction_emoji, '') = ''
    AND revoked = 0 AND deleted_for_me = 0 AND deleted_at IS NULL
    AND (COALESCE(display_text, '') != '(message)' OR TRIM(COALESCE(text, '')) != '')
    AND (messages.ts > position.ts OR (messages.ts = position.ts AND messages.rowid > position.row_id))
  )
  INSERT INTO chats(jid, kind, unread, unread_count, read_through_ts, history_read_at)
  VALUES(?, 'unknown', 0, 0, (SELECT CASE WHEN row_id>0 OR ? THEN ts ELSE 0 END FROM position), ?)
  ON CONFLICT(jid) DO UPDATE SET
   unread_count = MIN(unread_count, (SELECT count FROM remaining)),
   read_through_ts = MAX(COALESCE(read_through_ts, 0), excluded.read_through_ts),
   history_read_at = MAX(COALESCE(history_read_at, 0), excluded.history_read_at),
   unread = CASE WHEN ? AND unread_count = 0 AND unread != 0 AND (SELECT count FROM remaining) > 0
    THEN 1 ELSE MIN(unread_count, (SELECT count FROM remaining)) > 0 END
  WHERE (? OR excluded.read_through_ts>0) AND (
    ? OR MAX(COALESCE(history_unread_ts,0),COALESCE(history_read_at,0)) <= excluded.history_read_at
    OR (unread_count>0 AND (COALESCE(history_unread_ts,0) <= excluded.history_read_at
      OR excluded.read_through_ts > COALESCE(history_covered_ts,0))))`, args...)
	return err
}
