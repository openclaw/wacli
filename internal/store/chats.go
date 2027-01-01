package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/store/storedb"
)

type ChatListFilter struct {
	// LinkedPhones maps stored linked IDs to verified phone JIDs.
	LinkedPhones map[string]string
	ExactJID     string
	Query        string
	Limit        int
	Archived     *bool
	Pinned       *bool
	Muted        *bool
	Unread       *bool
}

func (d *DB) UpsertChat(jid, kind, name string, lastTS time.Time) error {
	if strings.TrimSpace(kind) == "" {
		kind = "unknown"
	}
	return d.q.UpsertChat(storeCtx(), storedb.UpsertChatParams{
		Jid:           jid,
		Kind:          kind,
		Name:          nullString(name),
		LastMessageTs: sqlNullInt64(unix(lastTS)),
	})
}

func (d *DB) UpdateExistingChatName(jid, name string) error {
	_, err := d.sql.Exec("UPDATE chats SET name=? WHERE jid=? AND name IS NOT ?", name, jid, name)
	return err
}

func (d *DB) UpsertChatMetadata(jid, kind, name string) error {
	if strings.TrimSpace(kind) == "" {
		kind = "unknown"
	}
	return d.q.UpsertChatMetadata(storeCtx(), storedb.UpsertChatMetadataParams{
		Jid:  jid,
		Kind: kind,
		Name: nullString(name),
	})
}

func (d *DB) ListChats(query string, limit int) ([]Chat, error) {
	return d.ListChatsFiltered(ChatListFilter{Query: query, Limit: limit})
}

func (d *DB) CountChats() (int64, error) {
	return d.q.CountChats(storeCtx())
}

// LinkedChatUsers limits session lookups to linked IDs present in the chat index.
func (d *DB) LinkedChatUsers() ([]string, error) {
	rows, err := d.sql.Query("SELECT substr(jid,1,length(jid)-4) FROM chats WHERE jid GLOB '*@lid'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []string
	for rows.Next() {
		var user string
		if err := rows.Scan(&user); err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

// Older read-only mirrors do not run migrations. Treat missing snapshot
// timestamps as zero and retain the legacy flags on pre-action schemas.
func (d *DB) linkedChatState() (string, error) {
	archived := "CASE WHEN (" + archiveAlreadyCleared + ") OR (" + incomingClearsArchive + ") THEN 0 ELSE archived END"
	snapshot, err := d.tableHasColumn("chats", "archive_snapshot_ms")
	if err != nil {
		return "", err
	}
	fields := mergedArchiveFields(snapshot)
	// Incoming messages clear the archive but leave its unpin in force. Read the latest action owner’s
	// pin, including any later pin, instead of unpinning every archived row.
	pin := `CASE WHEN dst.archive_action_ms>0 AND dst.archive_action_ms>=src.archive_action_ms THEN dst.pinned
 WHEN src.archive_action_ms>dst.archive_action_ms THEN src.pinned END`
	if !snapshot {
		actions, err := d.tableHasColumn("chats", "archive_action_ms")
		if err != nil {
			return "", err
		}
		if !actions {
			pin = "NULL"
			fields = "MAX(src.archived,dst.archived) AS archived"
			archived = "archived"
		}
	}
	return `WITH pairs AS (
 SELECT src.jid AS lid,dst.jid AS phone,dst.muted_until,` + pin + ` AS owner_pin,` + fields + `
 FROM json_each(?) AS mapping
 JOIN chats AS src ON src.jid=mapping.key
 JOIN chats AS dst ON dst.jid=mapping.value
), flags AS (
 SELECT lid,phone,owner_pin,muted_until,` + archived + ` AS archived FROM pairs
), settings AS (
 -- A zero or expired phone deadline cannot date an independent linked mute.
 SELECT lid AS jid,phone,owner_pin,archived,
 CASE WHEN muted_until=-1 OR muted_until>? THEN muted_until END AS muted_until FROM flags
 UNION ALL SELECT phone,phone,owner_pin,archived,muted_until FROM flags
), displayed AS (
 SELECT c.jid,c.kind,c.name,c.last_message_ts,COALESCE(s.owner_pin,c.pinned) AS pinned,c.unread,c.unread_count,
   COALESCE(s.phone,c.jid) AS conversation,
   COALESCE(s.archived,c.archived) AS archived,COALESCE(s.muted_until,c.muted_until) AS muted_until
 FROM chats c LEFT JOIN settings s ON c.jid=s.jid
)`, nil
}

func (d *DB) ListChatsFiltered(f ChatListFilter) ([]Chat, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	now := nowUTC().Unix()
	source := "chats"
	const columns = `SELECT jid, kind, COALESCE(name,''), COALESCE(last_message_ts,0), COALESCE(archived,0), COALESCE(pinned,0), COALESCE(muted_until,0), COALESCE(unread,0), COALESCE(unread_count,0)`
	q := columns
	var args []any
	if len(f.LinkedPhones) > 0 {
		encoded, err := json.Marshal(f.LinkedPhones)
		if err != nil {
			return nil, err
		}
		state, err := d.linkedChatState()
		if err != nil {
			return nil, err
		}
		q = state + ", matches AS (SELECT *"
		source = "displayed"
		args = append(args, string(encoded), now)
	}
	q += " FROM " + source + " WHERE 1=1"
	if f.ExactJID != "" {
		q += " AND jid=?"
		args = append(args, f.ExactJID)
	}
	if strings.TrimSpace(f.Query) != "" {
		q += ` AND (LOWER(name) LIKE LOWER(?) ESCAPE '\' OR LOWER(jid) LIKE LOWER(?) ESCAPE '\')`
		needle := likeContains(f.Query)
		args = append(args, needle, needle)
	}
	if f.Archived != nil {
		q += ` AND archived = ?`
		args = append(args, boolToInt(*f.Archived))
	}
	if f.Pinned != nil {
		q += ` AND pinned = ?`
		args = append(args, boolToInt(*f.Pinned))
	}
	if f.Muted != nil {
		if *f.Muted {
			q += ` AND (muted_until = -1 OR muted_until > ?)`
		} else {
			q += ` AND (muted_until = 0 OR (muted_until > 0 AND muted_until <= ?))`
		}
		args = append(args, now)
	}
	if f.Unread != nil {
		if *f.Unread {
			q += ` AND unread != 0`
		} else {
			q += ` AND unread = 0`
		}
	}
	if len(f.LinkedPhones) > 0 {
		// Return every matching row for the selected conversations so the CLI
		// can still combine unread counts, names and timestamps.
		q += `), selected AS (
 SELECT conversation FROM matches GROUP BY conversation
 ORDER BY MAX(pinned) DESC,MAX(last_message_ts) DESC,conversation LIMIT ?
 ) ` + columns + ` FROM matches JOIN selected USING(conversation)
 ORDER BY pinned DESC,last_message_ts DESC`
	} else {
		q += ` ORDER BY pinned DESC,last_message_ts DESC LIMIT ?`
	}
	args = append(args, f.Limit)

	return d.queryChats(q, args...)
}

func (d *DB) queryChats(q string, args ...any) ([]Chat, error) {
	rows, err := d.sql.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Chat
	for rows.Next() {
		var c Chat
		var ts int64
		var archived, pinned, unread, unreadCount int
		if err := rows.Scan(&c.JID, &c.Kind, &c.Name, &ts, &archived, &pinned, &c.MutedUntil, &unread, &unreadCount); err != nil {
			return nil, err
		}
		c.LastMessageTS = fromUnix(ts)
		c.Archived = archived != 0
		c.Pinned = pinned != 0
		applyChatUnread(&c, unread, unreadCount)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *DB) GetChat(jid string) (Chat, error) {
	row, err := d.q.GetChat(storeCtx(), jid)
	if err != nil {
		return Chat{}, err
	}
	return chatFromRow(row), nil
}

func (d *DB) SetChatArchived(jid string, archived bool) error {
	if archived {
		return d.q.SetChatArchivedAndUnpin(storeCtx(), storedb.SetChatArchivedAndUnpinParams{Jid: jid, Archived: boolToInt64(archived)})
	}
	return d.q.SetChatArchived(storeCtx(), storedb.SetChatArchivedParams{Jid: jid, Archived: boolToInt64(archived)})
}

// SetLinkedChatPinned applies an ordered pin to both existing aliases, even
// if the latest archive action was recorded before the mapping was known.
func (d *DB) SetLinkedChatPinned(phone, lid string, pinned bool) error {
	_, err := d.sql.Exec(`INSERT INTO chats(jid,kind,pinned)
 SELECT ?1,'unknown',?3 UNION ALL SELECT jid,kind,?3 FROM chats WHERE jid=?2
 ON CONFLICT(jid) DO UPDATE SET pinned=excluded.pinned`, phone, lid, pinned)
	return err
}

func (d *DB) SetChatPinned(jid string, pinned bool) error {
	return d.q.SetChatPinned(storeCtx(), storedb.SetChatPinnedParams{Jid: jid, Pinned: boolToInt64(pinned)})
}

func (d *DB) SetChatMutedUntil(jid string, mutedUntil int64) error {
	return d.q.SetChatMutedUntil(storeCtx(), storedb.SetChatMutedUntilParams{Jid: jid, MutedUntil: mutedUntil})
}

// UnmuteLinkedChat clears a known linked mute without creating a second row.
func (d *DB) UnmuteLinkedChat(phone, lid string) error {
	_, err := d.sql.Exec(`INSERT INTO chats(jid,kind,muted_until)
 SELECT ?1,'unknown',0 UNION ALL SELECT jid,kind,0 FROM chats WHERE jid=?2
 ON CONFLICT(jid) DO UPDATE SET muted_until=0`, phone, lid)
	return err
}

func (d *DB) SetChatUnread(jid string, unread bool) error {
	if unread {
		return d.MarkChatUnreadAt(jid, nowUTC())
	}
	return d.SetChatUnreadCount(jid, 0)
}

func (d *DB) MarkChatUnreadAt(jid string, at time.Time) error {
	return d.MarkChatUnreadInOrder(jid, at, time.Now())
}

// MarkChatUnreadInOrder uses the same dispatch clock as a buffered read.
func (d *DB) MarkChatUnreadInOrder(jid string, at, received time.Time) error {
	if at.IsZero() {
		at = received
	}
	_, err := d.sql.ExecContext(storeCtx(), `
		INSERT INTO chats(jid, kind, unread, history_marked_at, history_marked_order)
		VALUES(?, 'unknown', 1, ?, ?)
		ON CONFLICT(jid) DO UPDATE SET unread=1, history_marked_at=excluded.history_marked_at, history_marked_order=excluded.history_marked_order
        WHERE read_reply_clear_order<=excluded.history_marked_order
          AND (COALESCE(history_marked_at,0),COALESCE(history_marked_order,0)) <= (excluded.history_marked_at,excluded.history_marked_order)
          AND ((COALESCE(history_read_at,0),COALESCE(history_read_order,0)) <= (excluded.history_marked_at,excluded.history_marked_order)
            -- A partial receipt that overtook this buffered marker would
            -- have kept it in place if the marker had been stored first.
            OR (history_read_order>excluded.history_marked_order AND unread_count=0
              AND read_through_rowid IS NOT NULL AND MAX(read_marker_cleared_ms,COALESCE(history_cleared_at,0))<excluded.history_marked_at))
          AND (COALESCE(history_unread_ts,0),COALESCE(history_unread_order,0)) <= (excluded.history_marked_at,excluded.history_marked_order)
	`, jid, at.UnixMilli(), received.UnixNano())
	return err
}

func (d *DB) SetChatUnreadCount(jid string, count int) error {
	if count < 0 {
		count = 0
	}
	unread := 0
	if count > 0 {
		unread = 1
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(storeCtx(), `
		INSERT INTO chats(jid, kind, unread, unread_count,history_cleared_at,history_read_at,history_read_order)
		VALUES(?, 'unknown', ?, ?, CASE WHEN ?=0 THEN ? END, CASE WHEN ?=0 THEN ? END, CASE WHEN ?=0 THEN ? END)
		ON CONFLICT(jid) DO UPDATE SET unread=excluded.unread, unread_count=excluded.unread_count,
			history_marked_at=CASE WHEN excluded.unread!=0 THEN history_marked_at END,
			history_cleared_at=COALESCE(excluded.history_cleared_at,history_cleared_at),
			history_read_at=COALESCE(excluded.history_read_at,history_read_at),
			history_read_order=COALESCE(excluded.history_read_order,history_read_order)
	`, jid, unread, count, unread, now.UnixMilli(), unread, now.UnixMilli(), unread, now.UnixNano())
	return err
}

// Remember the first attempt even when the download or an insert fails.
// A retry must not supersede a later snapshot from the same second.
func (d *DB) BeginHistoryDelivery(id string) error {
	_, err := d.sql.Exec(`INSERT INTO history_delivery_order(notification_id,first_seen) VALUES(?,?)
		ON CONFLICT(notification_id) DO NOTHING`, id, time.Now().UnixNano())
	return err
}

func (d *DB) FinishHistoryDelivery(id string) error {
	_, err := d.sql.Exec(`DELETE FROM history_delivery_order WHERE notification_id=?`, id)
	return err
}

// ApplyHistoryUnread runs after importing the conversation's messages.
// Add only the still-unread arrivals after the snapshot. A read boundary
// applies to snapshot time, not the latest message. A read can cover only a
// prefix, and the phone can update its marker without sending a message.
// A marker-only notification can be newer than the most recent count.
// Keep both positions so a deferred count cannot undo a later marker.
func (d *DB) ApplyHistoryUnread(jid string, reported *uint32, marked bool, latest uint64, snapshotID string, snapshotTS int64, latestIDs ...string) error {
	var count uint32
	if reported != nil {
		count = *reported
	}
	// An empty snapshot can update counts. Keep its unknown coverage
	// separate from the furthest message already counted by any snapshot.
	cutoff := latest
	if cutoff == 0 && snapshotTS > 0 {
		cutoff = uint64(snapshotTS)
	}
	// Without message IDs the entire last second is covered. Remember
	// that exclusive boundary even if a later snapshot supplies no rows.
	before := latest
	if latest > 0 && len(latestIDs) == 0 {
		before++
	}
	ids, err := json.Marshal(latestIDs)
	if err != nil {
		return err
	}
	// A live delivery can share the snapshot's last second without being
	// in that snapshot. Count it on only one side of the boundary.
	snapshotMS := max(snapshotTS, int64(latest)) * 1000
	result, err := d.sql.ExecContext(storeCtx(), `
		WITH newer AS (SELECT COUNT(*) AS n FROM messages JOIN chats ON jid=chat_jid WHERE `+receiptEligible+`
			AND counted_live!=0 AND (ts,COALESCE(original_rowid,messages.rowid)) >
				(COALESCE(read_through_ts,0),COALESCE(read_through_rowid,0))
			AND (ts > ? OR (ts = ? AND ? AND msg_id NOT IN (SELECT value FROM json_each(?))))),
		suffix AS (SELECT COUNT(*) AS n FROM messages JOIN chats ON jid=chat_jid WHERE `+receiptEligible+`
			AND (ts > read_through_ts OR (ts = read_through_ts AND COALESCE(original_rowid,messages.rowid) > COALESCE(read_through_rowid,0)))
			AND (ts < ? OR (ts = ? AND (? OR msg_id IN (SELECT value FROM json_each(?))))))
		INSERT INTO chats(jid, kind, unread, unread_count, history_unread_ts, history_unread_ids, history_covered_ts,
			history_count_ts, history_seen_before, history_count_order, history_unread_order, history_covered_ids, history_reported_count)
		VALUES(?, 'unknown', ?, ?, :snapshot, json_array(:id), CASE WHEN :reported THEN :latest ELSE 0 END,
			CASE WHEN :reported THEN :snapshot END, CASE WHEN :reported THEN :before ELSE 0 END,
			CASE WHEN :reported THEN COALESCE((SELECT first_seen FROM history_delivery_order WHERE notification_id=:id),:arrival) END,
			COALESCE((SELECT first_seen FROM history_delivery_order WHERE notification_id=:id),:arrival),
			CASE WHEN :reported THEN :covered END, CASE WHEN :reported THEN :count END)
		ON CONFLICT(jid) DO UPDATE SET
			history_reported_count=COALESCE(excluded.history_reported_count,chats.history_reported_count),
			history_count_order=COALESCE(excluded.history_count_order,chats.history_count_order),
			history_unread_order=CASE WHEN (chats.history_unread_ts,chats.history_unread_order) > (:snapshot,excluded.history_unread_order)
				THEN chats.history_unread_order ELSE excluded.history_unread_order END,
			history_covered_ts=CASE WHEN :reported THEN excluded.history_covered_ts ELSE chats.history_covered_ts END,
			history_covered_ids=CASE WHEN :reported THEN excluded.history_covered_ids ELSE chats.history_covered_ids END,
			history_seen_before=MAX(COALESCE(chats.history_seen_before,0),excluded.history_seen_before),
			history_count_ts=COALESCE(excluded.history_count_ts,chats.history_count_ts),
			history_unread_ts=MAX(COALESCE(chats.history_unread_ts,0),:snapshot),
			history_unread_ids=CASE WHEN chats.history_unread_ts>=:snapshot OR (NOT :reported AND chats.history_count_ts IS NOT NULL)
				THEN json_insert(chats.history_unread_ids,'$[#]',:id) ELSE excluded.history_unread_ids END,
			history_marked_at=CASE WHEN (chats.history_marked_at,chats.history_marked_order) > (:snapshot,excluded.history_unread_order) THEN chats.history_marked_at END,
			unread=excluded.unread OR COALESCE((chats.history_marked_at,chats.history_marked_order) > (:snapshot,excluded.history_unread_order),0)
				OR (chats.unread!=0 AND COALESCE((chats.history_unread_ts,chats.history_unread_order) > (:snapshot,excluded.history_unread_order),0))
				OR (chats.unread_count>0 AND (NOT :reported OR (SELECT n FROM newer)>0)),
			unread_count=CASE
				WHEN NOT :reported THEN chats.unread_count
				WHEN (chats.history_read_at,COALESCE(chats.history_read_order,0)) >= (:snapshot,excluded.history_unread_order) THEN
					MAX(chats.unread_count, MIN(excluded.unread_count,(SELECT n FROM suffix))
						+ MIN(chats.unread_count,(SELECT n FROM newer)))
				ELSE excluded.unread_count + MIN(chats.unread_count,(SELECT n FROM newer)) END
		WHERE (chats.history_read_at IS NULL OR (chats.history_read_at,COALESCE(chats.history_read_order,0)) < (:snapshot,excluded.history_unread_order)
			OR (excluded.unread_count > 0 AND chats.read_through_ts IS NOT NULL AND COALESCE(chats.history_cleared_at,0)<:snapshot AND (SELECT n FROM suffix)>0))
			AND NOT EXISTS (SELECT 1 FROM json_each(chats.history_unread_ids)
				WHERE value=:id AND :snapshot IN (chats.history_unread_ts,chats.history_count_ts))
			AND CASE WHEN :reported THEN chats.history_count_ts IS NULL OR
					(chats.history_count_ts,chats.history_count_order)<(:snapshot,excluded.history_count_order)
				ELSE chats.history_unread_ts IS NULL OR
					(chats.history_unread_ts,chats.history_unread_order)<(:snapshot,excluded.history_unread_order) END
	`, jid, cutoff, cutoff, len(latestIDs) != 0, string(ids), jid, cutoff, cutoff, len(latestIDs) == 0, string(ids),
		jid, boolToInt(count > 0 || marked), count,
		sql.Named("snapshot", snapshotMS), sql.Named("id", snapshotID),
		sql.Named("reported", reported != nil && (count > 0 || !marked)), sql.Named("latest", latest), sql.Named("before", before),
		sql.Named("arrival", time.Now().UnixNano()), sql.Named("covered", string(ids)), sql.Named("count", count))
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 0 {
		return err
	}
	// Keep skipped IDs too. Another replay after the history receipt
	// will no longer have the first attempt's pending delivery record.
	_, err = d.sql.Exec(`UPDATE chats SET history_unread_ids=json_insert(history_unread_ids,'$[#]',?)
		WHERE jid=? AND ? IN (history_unread_ts,history_count_ts) AND NOT EXISTS(SELECT 1 FROM json_each(history_unread_ids) WHERE value=?)`,
		snapshotID, jid, snapshotMS, snapshotID)
	return err
}

// A snapshot with only a timestamp covers its entire last second in either
// delivery order. When it contains IDs, those messages already have rows.
func incrementChatUnread(db storedb.DBTX, jid string, ts time.Time) (bool, error) {
	result, err := db.ExecContext(storeCtx(), `
		INSERT INTO chats(jid, kind, unread, unread_count)
		VALUES(?, 'unknown', 1, 1)
		ON CONFLICT(jid) DO UPDATE SET
			unread=1,
			unread_count=COALESCE(chats.unread_count, 0) + 1
		WHERE MAX(COALESCE(chats.read_through_ts,0),COALESCE(chats.history_seen_before,0)) <= ?
	`, jid, unix(ts))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (d *DB) DeleteChat(jid string) error {
	jid = strings.TrimSpace(jid)
	if jid == "" {
		return fmt.Errorf("chat JID is required")
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	q := d.q.WithTx(tx)
	ctx := storeCtx()
	if err := q.DeletePollVotesForChat(ctx, jid); err != nil {
		return err
	}
	if err := q.DeletePollsForChat(ctx, jid); err != nil {
		return err
	}
	if err := q.DeleteMessageLocationsForChat(ctx, jid); err != nil {
		return err
	}
	if err := q.DeleteStarredForChat(ctx, jid); err != nil {
		return err
	}
	if err := q.DeleteChat(ctx, jid); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	tx = nil
	return nil
}

const staleChatJIDsSQL = `
	SELECT jid FROM (
		SELECT
			c.jid,
			CASE
				WHEN COALESCE(MAX(m.ts), 0) > COALESCE(c.last_message_ts, 0) THEN COALESCE(MAX(m.ts), 0)
				ELSE COALESCE(c.last_message_ts, 0)
			END AS activity_ts
		FROM chats c
		LEFT JOIN messages m ON m.chat_jid = c.jid
		GROUP BY c.jid
	)
	WHERE activity_ts > 0 AND activity_ts < ?
`

func (d *DB) DeleteChatsOlderThan(days int) (int64, error) {
	if days <= 0 {
		return 0, fmt.Errorf("days must be positive")
	}
	cutoff := nowUTC().AddDate(0, 0, -days)
	cutoffUnix := unix(cutoff)
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.Exec(`DELETE FROM poll_votes WHERE chat_jid IN (`+staleChatJIDsSQL+`)`, cutoffUnix); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM polls WHERE chat_jid IN (`+staleChatJIDsSQL+`)`, cutoffUnix); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM starred WHERE chat_jid IN (`+staleChatJIDsSQL+`)`, cutoffUnix); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM message_locations WHERE chat_jid IN (`+staleChatJIDsSQL+`)`, cutoffUnix); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`DELETE FROM chats WHERE jid IN (`+staleChatJIDsSQL+`)`, cutoffUnix)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	tx = nil
	return res.RowsAffected()
}

func (d *DB) ListChatsOlderThan(days int) ([]Chat, error) {
	if days <= 0 {
		return nil, fmt.Errorf("days must be positive")
	}
	cutoff := nowUTC().AddDate(0, 0, -days)
	return d.queryChats(`
		SELECT jid, kind, name, last_message_ts, archived, pinned, muted_until, unread, unread_count
		FROM (
			SELECT
				c.jid,
				c.kind,
				COALESCE(c.name,'') AS name,
				COALESCE(c.last_message_ts,0) AS last_message_ts,
				COALESCE(c.archived,0) AS archived,
				COALESCE(c.pinned,0) AS pinned,
				COALESCE(c.muted_until,0) AS muted_until,
				COALESCE(c.unread,0) AS unread,
				COALESCE(c.unread_count,0) AS unread_count,
				CASE
					WHEN COALESCE(MAX(m.ts), 0) > COALESCE(c.last_message_ts, 0) THEN COALESCE(MAX(m.ts), 0)
					ELSE COALESCE(c.last_message_ts, 0)
				END AS activity_ts
			FROM chats c
			LEFT JOIN messages m ON m.chat_jid = c.jid
			GROUP BY c.jid
		)
		WHERE activity_ts > 0 AND activity_ts < ?
		ORDER BY activity_ts ASC
	`, unix(cutoff))
}

func (d *DB) CountChatMessages(jid string) (int64, error) {
	jid = strings.TrimSpace(jid)
	if jid == "" {
		return 0, fmt.Errorf("chat JID is required")
	}
	return d.q.CountChatMessages(storeCtx(), jid)
}

func chatFromRow(row storedb.GetChatRow) Chat {
	c := Chat{
		JID:           row.Jid,
		Kind:          row.Kind,
		Name:          row.Name,
		LastMessageTS: fromUnix(row.LastMessageTs),
		Archived:      row.Archived != 0,
		Pinned:        row.Pinned != 0,
		MutedUntil:    row.MutedUntil,
	}
	applyChatUnread(&c, int(row.Unread), int(row.UnreadCount))
	return c
}

func applyChatUnread(c *Chat, unread, unreadCount int) {
	c.Unread = unread != 0
	c.UnreadCount = max(unreadCount, 0)
}

func sqlNullInt64(n int64) sql.NullInt64 {
	return sql.NullInt64{Int64: n, Valid: true}
}
