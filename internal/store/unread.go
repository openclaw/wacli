package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ReadCoversArchiveField compares the saved prefix with an older failed
// read. A missing named anchor cannot be inferred from its timestamp.
func (d *DB) ReadCoversArchiveField(field ChatArchiveField) (bool, error) {
	ids, err := json.Marshal(field.ReadIDs)
	if err != nil {
		return false, err
	}
	var covered bool
	err = d.sql.QueryRow(`WITH anchors AS (
        SELECT ts,COALESCE(original_rowid,rowid) AS pos FROM messages
        WHERE chat_jid=? AND msg_id IN (SELECT value FROM json_each(?)) AND `+resolvedReadAnchor+`
    ) SELECT EXISTS(SELECT 1 FROM chats WHERE jid=? AND history_read_at>=?
        AND (SELECT count(*) FROM anchors)=?
        AND (read_through_ts,COALESCE(read_through_rowid,0)) >= (
          COALESCE((SELECT MAX(ts) FROM anchors),?),
          COALESCE((SELECT MAX(pos) FROM anchors WHERE ts=(SELECT MAX(ts) FROM anchors)),0))
        AND (read_marker_cleared_ms>=? OR history_marked_at IS NULL OR history_marked_at>?))`,
		field.Chat, string(ids), field.Chat, field.ActionMS, len(field.ReadIDs), field.ReadThrough, field.ActionMS, field.ActionMS).Scan(&covered)
	return covered, err
}

// A subsequent delivery can increment the unread count without reversing
// the stored action that cleared a manual unread marker.
func (d *DB) ReadClearedMarkerAfter(jid string, actionMS int64) (bool, error) {
	var cleared bool
	err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM chats
    WHERE jid=? AND read_marker_cleared_ms>?)`, jid, actionMS).Scan(&cleared)
	return cleared, err
}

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
	return d.clearChatUnreadThroughAt(jid, through, ids, preserveMarker, at, time.Now())
}

// ApplySnapshotRead keeps dispatch order against same-millisecond actions.
// Timestamp-only reads clear older markers even when later messages exist.
func (d *DB) ApplySnapshotRead(jid string, through time.Time, ids []string, at, received time.Time) error {
	return d.clearChatUnreadThroughAt(jid, through, ids, true, at, received)
}

func (d *DB) clearChatUnreadThroughAt(jid string, through time.Time, ids []string, preserveMarker bool, at, received time.Time) error {
	if at.IsZero() {
		at = received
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
	order := received.UnixNano()
	if len(ids) > 0 {
		if err := savePendingReadAnchors(tx, jid, ids, at, order); err != nil {
			return err
		}
	}
	if err := clearChatUnreadThrough(tx, jid, through, ids, preserveMarker, at, "", order); err != nil {
		return err
	}
	return tx.Commit()
}

// An edit received before the original creates a row dated at the edit, and a
// deletion a contentless row dated at deletion. Neither timestamp can locate
// the message on the phone.
const hasOriginalTimestamp = `awaiting_original=0
 AND (deleted_at IS NOT ts OR COALESCE(text,'')!='' OR COALESCE(media_type,'')!='' OR buttons IS NOT NULL
      OR COALESCE(display_text,'') NOT IN ('','This message was deleted','This message was deleted for me'))`

const resolvedReadAnchor = hasOriginalTimestamp + `
 AND (COALESCE(display_text,'') != '(message)' OR TRIM(COALESCE(text,'')) != '' OR deleted_at IS NOT NULL OR revoked != 0 OR deleted_for_me != 0)`

func (d *DB) ReceiptAnchorTimestamp(chat, id string) (time.Time, error) {
	var ts int64
	err := d.sql.QueryRow(`SELECT ts FROM messages WHERE chat_jid=? AND msg_id=? AND `+resolvedReadAnchor, chat, id).Scan(&ts)
	return fromUnix(ts), err
}

// An older receipt may name a missing message beyond a later partial
// read. Save unresolved IDs even if the receipt cannot change counts yet.
func savePendingReadAnchors(tx *sql.Tx, jid string, ids []string, at time.Time, order int64) error {
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`
  INSERT INTO chats(jid, kind, pending_read_ids)
  SELECT ?, 'unknown', json_group_object(value,json_array(?,?)) FROM json_each(?) AS ids
  WHERE NOT EXISTS (SELECT 1 FROM messages WHERE chat_jid=? AND msg_id=ids.value AND `+resolvedReadAnchor+`)
  HAVING COUNT(*)>0
  ON CONFLICT(jid) DO UPDATE SET pending_read_ids=(
    SELECT json_group_object(key,json(value)) FROM (
      SELECT key,value,ROW_NUMBER() OVER (PARTITION BY key ORDER BY value->>0 DESC,value->>1) AS rank FROM (
        SELECT key,value FROM json_each(chats.pending_read_ids)
        UNION ALL SELECT key,value FROM json_each(excluded.pending_read_ids)
      )
    ) WHERE rank=1)`, jid, at.UnixMilli(), order, string(raw), jid)
	return err
}

// A recovered read anchor predates the still-unread peers in its second.
// Sort it first for both history and receipt selection.
func resolvePendingRead(tx *sql.Tx, chat, id string, ts time.Time, readAt, order int64) error {
	if _, err := tx.Exec(`UPDATE messages SET original_rowid=0, counted_live=0 WHERE chat_jid=? AND msg_id=?`, chat, id); err != nil {
		return err
	}
	if err := clearChatUnreadThrough(tx, chat, ts, []string{id}, true, time.UnixMilli(readAt), id, order); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE chats SET
		read_through_rowid=CASE WHEN read_through_ts >= :ts THEN read_through_rowid END,
		read_through_ts=MAX(COALESCE(read_through_ts,0),:ts),
		pending_read_ids=(SELECT json_group_object(key,json(value)) FROM json_each(pending_read_ids) WHERE key!=:id)
		WHERE jid=:jid`, sql.Named("ts", unix(ts)), sql.Named("id", id), sql.Named("jid", chat))
	return err
}

func clearChatUnreadThrough(db *sql.Tx, jid string, through time.Time, ids []string, preserveMarker bool, at time.Time, pendingID string, order int64) error {
	// A newly stored reply clears a marker even when its message time
	// precedes the marker. It must not date the reply at replay time.
	newReply := at.IsZero()
	if newReply {
		at = through
	}
	args := []any{unix(through)}
	boundary := "NULL"
	ids = uniqueNonEmptyStrings(ids)
	if len(ids) > 0 {
		boundary = "(SELECT MAX(COALESCE(original_rowid,rowid)) FROM messages WHERE chat_jid = ? AND ts = ? AND " + resolvedReadAnchor + " AND msg_id IN (" + strings.TrimRight(strings.Repeat("?,", len(ids)), ",") + "))"
		args = append(args, jid, unix(through))
		for _, id := range ids {
			args = append(args, id)
		}
	}
	// Phone actions have millisecond precision even for the same message.
	positionArgs := args
	args = append(args, jid, at.UnixMilli(), order, jid, pendingID, jid, len(ids) == 0, at.UnixMilli(), order, at.UnixMilli(),
		sql.Named("keepNewer", preserveMarker && !newReply), sql.Named("preserve", preserveMarker && len(ids) > 0),
		sql.Named("unnamed", len(ids) == 0), sql.Named("reply", newReply))
	result, err := db.ExecContext(storeCtx(), `
  WITH position AS (SELECT ? AS ts, `+boundary+` AS row_id),
  remaining AS (
   -- An older receipt can clear a late live arrival. It cannot account
   -- for messages missing from a newer snapshot without a boundary.
   SELECT MAX(COUNT(*),COALESCE((SELECT history_reported_count FROM chats
     WHERE jid=? AND history_covered_ts=0 AND (history_count_ts,history_count_order)>(?,?)),0)) AS count FROM messages, position
   WHERE chat_jid = ? AND msg_id != ? AND from_me = 0 AND awaiting_original=0
    AND COALESCE(reaction_to_id, '') = ''
    AND COALESCE(reaction_emoji, '') = ''
    AND revoked = 0 AND deleted_for_me = 0 AND deleted_at IS NULL
    AND (COALESCE(display_text, '') != '(message)' OR TRIM(COALESCE(text, '')) != '')
    AND (messages.ts > position.ts OR (messages.ts = position.ts AND COALESCE(original_rowid,messages.rowid) > COALESCE(position.row_id,0)))
  )
  INSERT INTO chats(jid, kind, unread, unread_count, read_through_ts, history_read_at, history_read_order, read_through_rowid,read_marker_cleared_ms)
  VALUES(?, 'unknown', 0, 0, (SELECT CASE WHEN row_id IS NOT NULL OR ? THEN ts ELSE 0 END FROM position), ?, ?,
    (SELECT row_id FROM position),?)
  ON CONFLICT(jid) DO UPDATE SET
   -- Keep the time of a read that actually covers a marker. The furthest
   -- stored anchor may come from a different, earlier read.
   -- A newly stored reply clears a marker by arrival order, even when
   -- its second-precision phone timestamp precedes the marker.
   read_reply_clear_order=CASE WHEN :reply AND (SELECT count FROM remaining)=0
     THEN MAX(read_reply_clear_order,excluded.history_read_order) ELSE read_reply_clear_order END,
   read_marker_cleared_ms=CASE WHEN :preserve AND (SELECT count FROM remaining)>0 THEN read_marker_cleared_ms
     ELSE MAX(read_marker_cleared_ms,excluded.history_read_at) END,
   unread_count = MIN(unread_count, (SELECT count FROM remaining)),
   read_through_rowid = CASE
    WHEN read_through_ts IS NULL OR excluded.read_through_ts > read_through_ts THEN excluded.read_through_rowid
    WHEN excluded.read_through_ts = read_through_ts AND excluded.read_through_rowid > COALESCE(read_through_rowid,0)
     THEN excluded.read_through_rowid ELSE read_through_rowid END,
   read_through_ts = MAX(COALESCE(read_through_ts, 0), excluded.read_through_ts),
   history_read_at = MAX(COALESCE(history_read_at, 0), excluded.history_read_at),
   history_read_order = CASE WHEN excluded.history_read_at>COALESCE(history_read_at,0)
     OR (excluded.history_read_at=history_read_at AND (excluded.read_through_ts,COALESCE(excluded.read_through_rowid,0))
       > (COALESCE(read_through_ts,0),COALESCE(read_through_rowid,0)))
     THEN excluded.history_read_order ELSE history_read_order END,
   history_marked_at = CASE
     WHEN :preserve AND unread_count=0 AND unread!=0 AND (SELECT count FROM remaining)>0 THEN history_marked_at
     WHEN :keepNewer AND (history_marked_at,history_marked_order) > (excluded.history_read_at,excluded.history_read_order)
       THEN history_marked_at END,
   unread = CASE WHEN :keepNewer AND (
     (history_marked_at,history_marked_order) > (excluded.history_read_at,excluded.history_read_order)
     OR (unread!=0 AND history_unread_order IS NOT history_count_order
       AND (history_unread_ts,history_unread_order) > (excluded.history_read_at,excluded.history_read_order))) THEN 1
    WHEN :preserve AND unread_count = 0 AND unread != 0 AND (SELECT count FROM remaining) > 0
    THEN 1 ELSE MIN(unread_count, (SELECT count FROM remaining)) > 0 END
  WHERE (:unnamed OR excluded.read_through_ts>0)
   AND NOT COALESCE(:keepNewer AND MAX(COALESCE(history_marked_at,0),COALESCE(history_unread_ts,0))>=excluded.history_read_at
    AND history_read_at>=excluded.history_read_at AND (excluded.read_through_ts,COALESCE(excluded.read_through_rowid,0))
      <= (read_through_ts,COALESCE(read_through_rowid,0)),0)
   AND (
    NOT :keepNewer OR ((COALESCE(history_unread_ts,0),COALESCE(history_unread_order,0)) <= (excluded.history_read_at,excluded.history_read_order)
      AND (COALESCE(history_read_at,0),COALESCE(history_read_order,0)) <= (excluded.history_read_at,excluded.history_read_order))
    -- A newer partial receipt can overtake a buffered read. Let the
    -- original read clear an older marker if its own range covers it.
    OR (unread_count=0 AND history_read_order>excluded.history_read_order
      AND (COALESCE(history_marked_at,0),COALESCE(history_marked_order,0)) <= (excluded.history_read_at,excluded.history_read_order)
      AND (COALESCE(history_unread_ts,0),COALESCE(history_unread_order,0)) <= (excluded.history_read_at,excluded.history_read_order)
      AND (NOT :preserve OR (SELECT count FROM remaining)=0))
    OR (unread_count>0 AND (excluded.read_through_ts,COALESCE(excluded.read_through_rowid,0))
      > (COALESCE(read_through_ts,0),COALESCE(read_through_rowid,0))
      AND ((COALESCE(history_count_ts,0),COALESCE(history_count_order,0)) <= (excluded.history_read_at,excluded.history_read_order)
      OR (history_covered_ts=0 AND excluded.read_through_rowid IS NOT NULL)
      OR (history_covered_ts>0 AND excluded.read_through_ts>history_covered_ts)
      OR (excluded.read_through_ts=history_covered_ts AND json_array_length(history_covered_ids)>0
        AND EXISTS(SELECT 1 FROM messages m WHERE m.chat_jid=chats.jid AND m.ts=history_covered_ts
          AND COALESCE(m.original_rowid,m.rowid)=excluded.read_through_rowid AND m.counted_live!=0
          AND m.msg_id NOT IN (SELECT value FROM json_each(history_covered_ids)))))))`, args...)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 0 {
		return err
	}
	// A delayed receipt can extend coverage without changing the current
	// count or marker, even in a chat that already appears read.
	if len(ids) == 0 {
		_, err = db.Exec("UPDATE chats SET read_through_ts=?,read_through_rowid=NULL WHERE jid=? AND COALESCE(read_through_ts,0)<?", unix(through), jid, unix(through))
		return err
	}
	_, err = db.Exec(`WITH position AS (SELECT ? AS ts, `+boundary+` AS row_id)
		UPDATE chats SET read_through_ts=ts, read_through_rowid=row_id FROM position
		WHERE jid=? AND row_id IS NOT NULL AND (ts,row_id)>(COALESCE(read_through_ts,0),COALESCE(read_through_rowid,0))`,
		append(positionArgs, jid)...)
	return err
}
