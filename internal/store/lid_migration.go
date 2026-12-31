package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrLIDMigrationPurgedMediaPending = errors.New("purged alias media must be removed before LID migration")

type MessageLocalMedia struct {
	ChatJID   string
	MsgID     string
	LocalPath string
}

// HistoricalLIDJIDs returns distinct hidden-user JIDs stored in chat, group,
// message, poll, receipt, and call identity columns. A recipient that only ever
// reported on a message, never sending one, appears nowhere else, and an
// identity nobody discovers is never migrated. The app layer resolves these
// through whatsmeow.
func (d *DB) HistoricalLIDJIDs() ([]string, error) {
	rows, err := d.sql.Query(`
		SELECT jid FROM chats WHERE jid GLOB '*@lid'
 UNION SELECT user_jid FROM group_member_labels WHERE user_jid GLOB '*@lid'
 UNION SELECT participant_jid FROM group_participant_events WHERE participant_jid GLOB '*@lid'
 UNION SELECT actor_jid FROM group_participant_events WHERE actor_jid GLOB '*@lid'
		UNION
		SELECT chat_jid FROM label_associations WHERE chat_jid GLOB '*@lid'
 UNION SELECT chat_jid FROM message_diagnostics WHERE chat_jid GLOB '*@lid'
		UNION
		SELECT chat_jid FROM messages WHERE chat_jid GLOB '*@lid'
		UNION
		SELECT sender_jid FROM messages WHERE sender_jid GLOB '*@lid'
		UNION
		SELECT quoted_sender_jid FROM messages WHERE quoted_sender_jid GLOB '*@lid'
		AND NOT EXISTS (SELECT 1 FROM private_group_replies p WHERE p.msg_id=messages.msg_id AND p.chat_jid=messages.chat_jid)
		UNION
		SELECT owner_jid FROM groups WHERE owner_jid GLOB '*@lid'
		UNION
		SELECT user_jid FROM group_participants WHERE user_jid GLOB '*@lid'
		UNION
		SELECT chat_jid FROM polls WHERE chat_jid GLOB '*@lid'
		UNION
		SELECT sender_jid FROM polls WHERE sender_jid GLOB '*@lid' AND chat_jid NOT GLOB '*@g.us'
		UNION
		SELECT chat_jid FROM poll_votes WHERE chat_jid GLOB '*@lid'
		UNION
		SELECT voter_jid FROM poll_votes WHERE voter_jid GLOB '*@lid'
		UNION
		SELECT chat_jid FROM message_origins WHERE chat_jid GLOB '*@lid'
		UNION
		SELECT chat_jid FROM local_send_intents WHERE chat_jid GLOB '*@lid'
		UNION
		SELECT chat_jid FROM message_payload_purges WHERE chat_jid GLOB '*@lid'
		UNION
		SELECT chat_jid FROM message_receipts WHERE chat_jid GLOB '*@lid'
		UNION
		SELECT recipient_jid FROM message_receipts WHERE recipient_jid GLOB '*@lid'
		UNION
		SELECT sender_jid FROM call_events WHERE sender_jid GLOB '*@lid'
		ORDER BY 1
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var jid sql.NullString
		if err := rows.Scan(&jid); err != nil {
			return nil, err
		}
		if jid.Valid {
			if s := strings.TrimSpace(jid.String); s != "" {
				out = append(out, s)
			}
		}
	}
	return out, rows.Err()
}

// MigrateLIDToPN rewrites one historical hidden-user JID to its phone-number
// JID. It is idempotent and merges duplicate chat/message rows created by the
// old split storage behavior.
func (d *DB) MigrateLIDToPN(lidJID, pnJID string) error {
	lidJID = strings.TrimSpace(lidJID)
	pnJID = strings.TrimSpace(pnJID)
	if lidJID == "" || pnJID == "" {
		return fmt.Errorf("lid and phone-number JIDs are required")
	}
	if lidJID == pnJID {
		return nil
	}
	pendingMedia, err := d.LIDMigrationPurgedMedia(lidJID, pnJID)
	if err != nil {
		return err
	}
	if len(pendingMedia) > 0 {
		return fmt.Errorf("%w: %d file(s)", ErrLIDMigrationPurgedMediaPending, len(pendingMedia))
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

	if err := migrateLIDChatToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateLIDChatArchive(tx, lidJID, pnJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO label_associations(label_id,chat_jid,msg_id,labeled,updated_at)
		SELECT label_id,?,msg_id,labeled,updated_at FROM label_associations WHERE chat_jid=?
		ON CONFLICT(label_id,chat_jid,msg_id) DO UPDATE SET labeled=excluded.labeled,updated_at=excluded.updated_at
		WHERE excluded.updated_at>label_associations.updated_at`, pnJID, lidJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM label_associations WHERE chat_jid=?`, lidJID); err != nil {
		return err
	}
	// Record reconciliation once, in the same transaction as the identity merge.
	if _, err := tx.Exec(`INSERT INTO message_changes(recorded_at,operation,chat_jid,msg_id,new_chat_jid,reason,message_ts)
 SELECT CAST(strftime('%s','now') AS INTEGER),'identity_move',chat_jid,msg_id,?,'identity_normalization',ts FROM messages WHERE chat_jid=? ORDER BY rowid`, pnJID, lidJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE change_state SET suppress=1 WHERE id=1`); err != nil {
		return err
	}
	if err := migrateDiagnosticIdentity(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateEditHistoryIdentity(tx, lidJID, pnJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO message_origins SELECT ?,msg_id,local_send FROM message_origins WHERE chat_jid=? ON CONFLICT(chat_jid,msg_id) DO UPDATE SET local_send=max(local_send,excluded.local_send)`, pnJID, lidJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM message_origins WHERE chat_jid=?`, lidJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE message_arrivals SET chat_jid=? WHERE chat_jid=?`, pnJID, lidJID); err != nil {
		return err
	}
	// Retain the earliest insertion position; alias reconciliation is not a new arrival.
	if _, err := tx.Exec(`DELETE FROM message_arrivals WHERE chat_jid=? AND sequence NOT IN (SELECT min(sequence) FROM message_arrivals WHERE chat_jid=? GROUP BY msg_id)`, pnJID, pnJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE message_arrivals SET local_send=COALESCE((SELECT local_send FROM message_origins o WHERE o.chat_jid=message_arrivals.chat_jid AND o.msg_id=message_arrivals.msg_id),local_send) WHERE chat_jid=?`, pnJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO local_send_intents SELECT ?,msg_id,created_at FROM local_send_intents WHERE chat_jid=?`, pnJID, lidJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM local_send_intents WHERE chat_jid=?`, lidJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE private_group_replies SET chat_jid=? WHERE chat_jid=?`, pnJID, lidJID); err != nil {
		return err
	}
	if err := migrateLIDMessagesToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE change_state SET suppress=0 WHERE id=1`); err != nil {
		return err
	}
	if err := migrateLIDSenderToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateMemberLabelIdentity(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateGroupParticipantEventIdentity(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateLIDGroupIdentitiesToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateLIDMessageLocationsToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateLIDMessageReceiptsToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateLIDPollsToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := migrateLIDCallEventsToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if err := deleteLIDChat(tx, lidJID); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	tx = nil
	return nil
}

func (d *DB) LIDMigrationPurgedMedia(lidJID, pnJID string) ([]MessageLocalMedia, error) {
	lidJID = strings.TrimSpace(lidJID)
	pnJID = strings.TrimSpace(pnJID)
	if lidJID == "" || pnJID == "" {
		return nil, fmt.Errorf("lid and phone-number JIDs are required")
	}
	rows, err := d.sql.Query(`
		SELECT DISTINCT m.chat_jid, m.msg_id, m.local_path
		FROM messages m
		WHERE m.chat_jid IN (?, ?)
			AND COALESCE(m.local_path, '') != ''
			AND EXISTS (
				SELECT 1 FROM message_payload_purges p
				WHERE p.chat_jid IN (?, ?) AND p.msg_id = m.msg_id
			)
		UNION
		SELECT a.chat_jid, a.msg_id, a.local_path
		FROM message_local_media_aliases a
		WHERE a.chat_jid IN (?, ?)
			AND EXISTS (
				SELECT 1 FROM message_payload_purges p
				WHERE p.chat_jid IN (?, ?) AND p.msg_id = a.msg_id
			)
		ORDER BY 1, 2, 3
	`, lidJID, pnJID, lidJID, pnJID, lidJID, pnJID, lidJID, pnJID)
	if err != nil {
		return nil, fmt.Errorf("load purged alias media: %w", err)
	}
	defer rows.Close()
	var out []MessageLocalMedia
	for rows.Next() {
		var item MessageLocalMedia
		if err := rows.Scan(&item.ChatJID, &item.MsgID, &item.LocalPath); err != nil {
			return nil, fmt.Errorf("scan purged alias media: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func migrateLIDChatToPN(tx *sql.Tx, lidJID, pnJID string) error {
	if _, err := tx.Exec(`
		INSERT INTO chats(jid, kind, name, last_message_ts)
		SELECT
			?,
			CASE WHEN kind = '' OR kind = 'unknown' THEN 'dm' ELSE kind END,
			name,
			last_message_ts
		FROM chats
		WHERE jid = ?
		ON CONFLICT(jid) DO UPDATE SET
			kind = CASE
				WHEN chats.kind = '' OR chats.kind = 'unknown' OR excluded.kind = 'dm' THEN excluded.kind
				ELSE chats.kind
			END,
			name = CASE
				WHEN excluded.name IS NOT NULL
					AND excluded.name != ''
					AND (
						chats.name IS NULL
						OR chats.name = ''
						OR chats.name = chats.jid
						OR instr(chats.name, '@') > 0
					)
				THEN excluded.name
				ELSE chats.name
			END,
			last_message_ts = max(COALESCE(chats.last_message_ts, 0), COALESCE(excluded.last_message_ts, 0))
	`, pnJID, lidJID); err != nil {
		return fmt.Errorf("merge lid chat into pn chat: %w", err)
	}

	// Before copying messages, add only unread arrivals unique to the
	// other alias and beyond the newest phone snapshot's coverage.
	if _, err := tx.Exec(`
		WITH newest AS MATERIALIZED (
			SELECT * FROM chats WHERE jid IN (?1,?2)
			ORDER BY history_count_ts DESC, history_count_order DESC LIMIT 1
		), counts AS (
			SELECT n.unread_count + CASE WHEN n.history_count_ts IS NULL THEN o.unread_count
				ELSE MIN(o.unread_count, (SELECT COUNT(*) FROM messages m
					WHERE m.chat_jid=o.jid AND m.counted_live!=0 AND `+receiptContent+`
					AND m.ts>=COALESCE(n.history_seen_before,0)
					AND NOT (m.ts=n.history_covered_ts AND EXISTS(SELECT 1 FROM json_each(n.history_covered_ids) WHERE value=m.msg_id))
					AND NOT EXISTS(SELECT 1 FROM messages d WHERE d.chat_jid=n.jid AND d.msg_id=m.msg_id AND d.counted_live!=0)))
				END AS total,
				n.unread OR (o.unread AND (n.history_unread_ts IS NULL OR (o.history_marked_at,o.history_marked_order)>(n.history_unread_ts,n.history_unread_order)
					OR (o.unread_count=0 AND o.history_marked_at IS NULL AND o.history_unread_ts IS NULL AND n.history_read_at IS NULL)
					OR (o.history_unread_ts,o.history_unread_order)>(n.history_unread_ts,n.history_unread_order))) AS marked
			FROM newest n JOIN chats o ON o.jid IN (?1,?2) AND o.jid!=n.jid
		)
		UPDATE chats SET unread_count=total, unread=total>0 OR COALESCE(marked,0)
		FROM counts WHERE jid=?2
	`, lidJID, pnJID); err != nil {
		return fmt.Errorf("merge snapshot unread counts: %w", err)
	}

	if _, err := tx.Exec(`
		INSERT INTO chats(jid, kind, name, last_message_ts)
		SELECT
			?,
			'dm',
			NULLIF(chat_name, ''),
			ts
		FROM messages
		WHERE chat_jid = ?
		ORDER BY ts DESC, rowid DESC
		LIMIT 1
		ON CONFLICT(jid) DO UPDATE SET
			name = CASE
				WHEN excluded.name IS NOT NULL
					AND excluded.name != ''
					AND (
						chats.name IS NULL
						OR chats.name = ''
						OR chats.name = chats.jid
						OR instr(chats.name, '@') > 0
					)
				THEN excluded.name
				ELSE chats.name
			END,
			last_message_ts = max(COALESCE(chats.last_message_ts, 0), COALESCE(excluded.last_message_ts, 0))
	`, pnJID, lidJID); err != nil {
		return fmt.Errorf("create pn chat from lid messages: %w", err)
	}

	return nil
}

func migrateLIDMessagesToPN(tx *sql.Tx, lidJID, pnJID string) error {
	selectedMentions, err := selectedLIDMentionVersions(tx, lidJID, pnJID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO message_payload_purges(chat_jid, msg_id, purged_at, deleted_at, deletion_reason)
		SELECT ?, msg_id, purged_at, deleted_at, deletion_reason
		FROM message_payload_purges
		WHERE chat_jid = ?
		ON CONFLICT(chat_jid, msg_id) DO UPDATE SET
			purged_at = min(message_payload_purges.purged_at, excluded.purged_at),
			deleted_at = min(message_payload_purges.deleted_at, excluded.deleted_at),
			deletion_reason = COALESCE(NULLIF(message_payload_purges.deletion_reason, ''), excluded.deletion_reason)
	`, pnJID, lidJID); err != nil {
		return fmt.Errorf("migrate lid message purge ledger: %w", err)
	}

	if _, err := tx.Exec(`
		INSERT INTO message_local_media_aliases(chat_jid, msg_id, local_path, downloaded_at)
		SELECT ?, source.msg_id, source.local_path, source.downloaded_at
		FROM messages source
		JOIN messages destination ON destination.chat_jid = ? AND destination.msg_id = source.msg_id
		WHERE source.chat_jid = ?
			AND COALESCE(source.local_path, '') != ''
			AND COALESCE(destination.local_path, '') != ''
			AND destination.local_path != source.local_path
			AND NOT EXISTS (
				SELECT 1 FROM message_payload_purges p
				WHERE p.chat_jid IN (?, ?) AND p.msg_id = source.msg_id
			)
		ON CONFLICT(chat_jid, msg_id, local_path) DO UPDATE SET
			downloaded_at = COALESCE(message_local_media_aliases.downloaded_at, excluded.downloaded_at)
	`, pnJID, pnJID, lidJID, lidJID, pnJID); err != nil {
		return fmt.Errorf("preserve displaced lid message media: %w", err)
	}

	if _, err := tx.Exec(`
		INSERT INTO messages(
			chat_jid, chat_name, msg_id, sender_jid, sender_name, ts, content_ts, from_me, text, display_text,
			quoted_msg_id, quoted_sender_jid,
			is_forwarded, forwarding_score, reaction_to_id, reaction_emoji,
			media_type, media_caption, filename, mime_type, direct_path,
			media_key, file_sha256, file_enc_sha256, file_length, local_path, downloaded_at,
			revoked, deleted_for_me, deleted_at, deletion_reason, payload_purged_at, edited, edited_ts, buttons,
			poll_retries, awaiting_original, original_rowid, counted_live
		)
		SELECT
			?,
			chat_name,
			msg_id,
			CASE WHEN sender_jid = ? THEN ? ELSE sender_jid END,
			sender_name,
			ts,
			content_ts,
			from_me,
			text,
			display_text,
			quoted_msg_id,
			CASE WHEN quoted_sender_jid = ? AND NOT EXISTS (SELECT 1 FROM private_group_replies p
				WHERE p.msg_id=source.msg_id AND p.author_lid=source.chat_jid) THEN ? ELSE quoted_sender_jid END,
			is_forwarded,
			forwarding_score,
			reaction_to_id,
			reaction_emoji,
			media_type,
			media_caption,
			filename,
			mime_type,
			direct_path,
			media_key,
			file_sha256,
			file_enc_sha256,
			file_length,
			local_path,
			downloaded_at,
			revoked,
			deleted_for_me,
			deleted_at,
			deletion_reason,
			payload_purged_at,
			edited,
			edited_ts,
			buttons,
			poll_retries,
			awaiting_original,
			COALESCE(original_rowid, rowid),
			counted_live
		FROM messages AS source
		WHERE chat_jid = ?
			AND (source.payload_purged_at IS NOT NULL OR NOT EXISTS (
				SELECT 1 FROM message_payload_purges p WHERE p.chat_jid = ? AND p.msg_id = source.msg_id
			))
		ON CONFLICT(chat_jid, msg_id) DO UPDATE SET
			original_rowid = min(COALESCE(messages.original_rowid,messages.rowid), excluded.original_rowid),
			counted_live = messages.counted_live OR excluded.counted_live,
			poll_retries = messages.poll_retries | excluded.poll_retries,
			awaiting_original = min(messages.awaiting_original, excluded.awaiting_original),
			chat_name = COALESCE(NULLIF(messages.chat_name, ''), excluded.chat_name),
			sender_jid = COALESCE(NULLIF(messages.sender_jid, ''), excluded.sender_jid),
			sender_name = COALESCE(NULLIF(messages.sender_name, ''), excluded.sender_name),
			ts = CASE WHEN messages.deleted_at IS NOT NULL OR excluded.deleted_at IS NOT NULL THEN messages.ts WHEN excluded.edited != 0 THEN messages.ts WHEN messages.edited != 0 AND excluded.edited = 0 THEN excluded.ts ELSE max(messages.ts, excluded.ts) END,
			content_ts = max(messages.ts, messages.content_ts, excluded.ts, excluded.content_ts),
			from_me = messages.from_me,
			text = CASE WHEN messages.deleted_at IS NOT NULL OR excluded.deleted_at IS NOT NULL THEN COALESCE(NULLIF(messages.text, ''), excluded.text) WHEN excluded.edited != 0 AND (messages.edited = 0 OR excluded.edited_ts > messages.edited_ts) THEN excluded.text WHEN messages.edited != 0 AND excluded.edited = 0 THEN messages.text ELSE COALESCE(NULLIF(messages.text, ''), excluded.text) END,
			display_text = CASE WHEN messages.deleted_at IS NOT NULL OR excluded.deleted_at IS NOT NULL THEN COALESCE(NULLIF(messages.display_text, ''), excluded.display_text) WHEN excluded.edited != 0 AND (messages.edited = 0 OR excluded.edited_ts > messages.edited_ts) THEN excluded.display_text WHEN messages.edited != 0 AND excluded.edited = 0 THEN messages.display_text ELSE COALESCE(NULLIF(messages.display_text, ''), excluded.display_text) END,
			quoted_msg_id = COALESCE(NULLIF(messages.quoted_msg_id, ''), excluded.quoted_msg_id),
			quoted_sender_jid = COALESCE(NULLIF(messages.quoted_sender_jid, ''), excluded.quoted_sender_jid),
			is_forwarded = CASE WHEN messages.is_forwarded != 0 THEN messages.is_forwarded ELSE excluded.is_forwarded END,
			forwarding_score = max(messages.forwarding_score, excluded.forwarding_score),
			reaction_to_id = COALESCE(NULLIF(messages.reaction_to_id, ''), excluded.reaction_to_id),
			reaction_emoji = COALESCE(NULLIF(messages.reaction_emoji, ''), excluded.reaction_emoji),
			media_type = COALESCE(NULLIF(messages.media_type, ''), excluded.media_type),
			media_caption = COALESCE(NULLIF(messages.media_caption, ''), excluded.media_caption),
			filename = COALESCE(NULLIF(messages.filename, ''), excluded.filename),
			mime_type = COALESCE(NULLIF(messages.mime_type, ''), excluded.mime_type),
			direct_path = COALESCE(NULLIF(messages.direct_path, ''), excluded.direct_path),
			media_key = CASE WHEN messages.media_key IS NOT NULL AND length(messages.media_key) > 0 THEN messages.media_key ELSE excluded.media_key END,
			file_sha256 = CASE WHEN messages.file_sha256 IS NOT NULL AND length(messages.file_sha256) > 0 THEN messages.file_sha256 ELSE excluded.file_sha256 END,
			file_enc_sha256 = CASE WHEN messages.file_enc_sha256 IS NOT NULL AND length(messages.file_enc_sha256) > 0 THEN messages.file_enc_sha256 ELSE excluded.file_enc_sha256 END,
			file_length = CASE WHEN messages.file_length IS NOT NULL AND messages.file_length > 0 THEN messages.file_length ELSE excluded.file_length END,
			local_path = COALESCE(NULLIF(messages.local_path, ''), excluded.local_path),
			downloaded_at = CASE WHEN messages.downloaded_at IS NOT NULL AND messages.downloaded_at > 0 THEN messages.downloaded_at ELSE excluded.downloaded_at END,
			revoked = CASE WHEN messages.revoked != 0 OR excluded.revoked != 0 THEN 1 ELSE 0 END,
			deleted_for_me = CASE WHEN messages.deleted_for_me != 0 OR excluded.deleted_for_me != 0 THEN 1 ELSE 0 END,
			deleted_at = COALESCE(messages.deleted_at, excluded.deleted_at),
			deletion_reason = CASE WHEN messages.deleted_at IS NOT NULL THEN COALESCE(NULLIF(messages.deletion_reason, ''), excluded.deletion_reason) ELSE excluded.deletion_reason END,
			payload_purged_at = COALESCE(messages.payload_purged_at, excluded.payload_purged_at),
			edited = CASE WHEN messages.deleted_at IS NOT NULL OR excluded.deleted_at IS NOT NULL THEN 0 WHEN messages.edited != 0 OR excluded.edited != 0 THEN 1 ELSE 0 END,
			edited_ts = CASE WHEN messages.deleted_at IS NOT NULL OR excluded.deleted_at IS NOT NULL THEN 0 ELSE max(COALESCE(messages.edited_ts, 0), COALESCE(excluded.edited_ts, 0)) END,
			buttons = COALESCE(messages.buttons, excluded.buttons)
		WHERE messages.payload_purged_at IS NULL
	`, pnJID, lidJID, pnJID, lidJID, pnJID, lidJID, pnJID); err != nil {
		return fmt.Errorf("merge lid messages into pn chat: %w", err)
	}

	if _, err := tx.Exec(`
		INSERT INTO message_local_media_aliases(chat_jid, msg_id, local_path, downloaded_at)
		SELECT ?, msg_id, local_path, downloaded_at
		FROM message_local_media_aliases
		WHERE chat_jid = ?
		ON CONFLICT(chat_jid, msg_id, local_path) DO UPDATE SET
			downloaded_at = COALESCE(message_local_media_aliases.downloaded_at, excluded.downloaded_at)
	`, pnJID, lidJID); err != nil {
		return fmt.Errorf("migrate lid message media aliases: %w", err)
	}

	if _, err := tx.Exec(`
		UPDATE messages
		SET deleted_at = COALESCE(deleted_at, (
				SELECT p.deleted_at FROM message_payload_purges p
				WHERE p.chat_jid = messages.chat_jid AND p.msg_id = messages.msg_id
			)),
			deletion_reason = COALESCE(NULLIF(deletion_reason, ''), (
				SELECT p.deletion_reason FROM message_payload_purges p
				WHERE p.chat_jid = messages.chat_jid AND p.msg_id = messages.msg_id
			)),
			payload_purged_at = COALESCE(payload_purged_at, (
				SELECT p.purged_at FROM message_payload_purges p
				WHERE p.chat_jid = messages.chat_jid AND p.msg_id = messages.msg_id
			))
		WHERE chat_jid = ?
			AND EXISTS (
				SELECT 1 FROM message_payload_purges p
				WHERE p.chat_jid = messages.chat_jid AND p.msg_id = messages.msg_id
			)
	`, pnJID); err != nil {
		return fmt.Errorf("apply migrated message purge ledger: %w", err)
	}

	if _, err := tx.Exec(clearMessagePayloadSQL+`
		WHERE chat_jid = ? AND payload_purged_at IS NOT NULL
	`, pnJID); err != nil {
		return fmt.Errorf("preserve purged lid message tombstones: %w", err)
	}

	if _, err := tx.Exec(`INSERT OR IGNORE INTO hd_media_parents(message_rowid,parent_id,association_type)
 SELECT dest.rowid,hd.parent_id,hd.association_type FROM hd_media_parents hd
 JOIN messages src ON src.rowid=hd.message_rowid
 JOIN messages dest ON dest.chat_jid=? AND dest.msg_id=src.msg_id AND dest.media_type=src.media_type
 WHERE src.chat_jid=? AND dest.deleted_at IS NULL AND dest.payload_purged_at IS NULL
 AND dest.revoked=0 AND dest.deleted_for_me=0`, pnJID, lidJID); err != nil {
		return err
	}
	if err := migrateMentionIdentity(tx, lidJID, pnJID, selectedMentions); err != nil {
		return err
	}
	if err := migrateLIDReplayState(tx, lidJID, pnJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM messages WHERE chat_jid = ?`, lidJID); err != nil {
		return fmt.Errorf("delete migrated lid messages: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM message_payload_purges WHERE chat_jid = ?`, lidJID); err != nil {
		return fmt.Errorf("delete migrated lid message purge ledger: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM message_local_media_aliases WHERE chat_jid = ?`, lidJID); err != nil {
		return fmt.Errorf("delete migrated lid message media aliases: %w", err)
	}
	return nil
}

// The read boundary refers to original row IDs so messages from the two
// aliases keep their relative order even when copied in the same second.
func migrateLIDReplayState(tx *sql.Tx, lid, pn string) error {
	_, err := tx.Exec(`
		WITH aliases AS MATERIALIZED (SELECT * FROM chats WHERE jid IN (?1,?2)),
		latest AS (
			SELECT MAX(read_through_ts) AS through_ts, MAX(history_unread_ts) AS snapshot_ts,
				MAX(history_read_at) AS read_at, MAX(history_marked_at) AS marked_at,
				MAX(history_count_ts) AS count_ts, MAX(history_seen_before) AS seen_before FROM aliases
		)
		UPDATE chats SET
			pending_read_ids=(SELECT json_group_object(key,json(value)) FROM (
				SELECT key,value,ROW_NUMBER() OVER (PARTITION BY key ORDER BY value->>0 DESC,value->>1) AS rank
				FROM aliases, json_each(pending_read_ids)) WHERE rank=1),
			history_cleared_at=(SELECT MAX(history_cleared_at) FROM aliases),
			history_marked_order=(SELECT MAX(history_marked_order) FROM aliases WHERE history_marked_at=marked_at),
			read_through_ts=through_ts,
			read_through_rowid=(
				SELECT MAX(COALESCE(dst.original_rowid,dst.rowid,a.read_through_rowid))
				FROM aliases a LEFT JOIN messages src ON src.rowid=a.read_through_rowid AND src.chat_jid=a.jid
				LEFT JOIN messages dst ON dst.chat_jid=?2 AND dst.msg_id=src.msg_id
				WHERE a.read_through_ts=through_ts),
			history_read_at=read_at, history_marked_at=marked_at, history_seen_before=seen_before,
			history_read_order=(SELECT MAX(history_read_order) FROM aliases WHERE history_read_at=read_at),
			history_covered_ts=(SELECT history_covered_ts FROM aliases WHERE history_count_ts=count_ts ORDER BY history_count_order DESC LIMIT 1),
			history_covered_ids=(SELECT history_covered_ids FROM aliases WHERE history_count_ts=count_ts ORDER BY history_count_order DESC LIMIT 1),
			history_reported_count=(SELECT history_reported_count FROM aliases WHERE history_count_ts=count_ts ORDER BY history_count_order DESC LIMIT 1),
			history_count_order=(SELECT MAX(history_count_order) FROM aliases WHERE history_count_ts=count_ts),
			history_unread_order=(SELECT MAX(history_unread_order) FROM aliases WHERE history_unread_ts=snapshot_ts),
			history_unread_ts=snapshot_ts, history_count_ts=count_ts,
			history_unread_ids=(SELECT json_group_array(DISTINCT value) FROM aliases, json_each(history_unread_ids)
				WHERE history_unread_ts=snapshot_ts OR history_count_ts=count_ts)
		FROM latest WHERE jid=?2 AND EXISTS(SELECT 1 FROM aliases WHERE jid=?1)
	`, lid, pn)
	if err != nil {
		return fmt.Errorf("merge chat replay state: %w", err)
	}
	// The two counts were added before their read positions were merged.
	// A newer phone snapshot can include messages still absent locally.
	_, err = tx.Exec(`
		WITH remaining AS (SELECT COUNT(*) AS n FROM messages JOIN chats ON jid=chat_jid
			WHERE `+receiptAnchor+` AND (ts > read_through_ts OR
				(ts = read_through_ts AND COALESCE(original_rowid,messages.rowid) > COALESCE(read_through_rowid,0))))
		UPDATE chats SET unread_count=MIN(unread_count,n),
			unread=(n>0 OR COALESCE((history_marked_at,history_marked_order)>(history_read_at,history_read_order),0)
				OR COALESCE((history_unread_ts,history_unread_order)>(history_read_at,history_read_order)
					AND history_unread_order IS NOT history_count_order,0))
		FROM remaining WHERE jid=? AND unread_count>0 AND read_through_ts>0
			AND (history_read_at,COALESCE(history_read_order,0))>=(COALESCE(history_count_ts,0),COALESCE(history_count_order,0))
			AND ((history_covered_ts>0 AND read_through_ts>=history_covered_ts)
				OR ((history_count_ts IS NULL OR json_array_length(history_covered_ids)>0)
					AND unread_count<=(SELECT COUNT(*) FROM messages WHERE `+receiptAnchor+`)))
			AND EXISTS(SELECT 1 FROM chats WHERE jid=?)
	`, pn, pn, pn, lid)
	if err != nil {
		return fmt.Errorf("reconcile merged read boundary: %w", err)
	}
	// A receipt under one alias may already have its message under the other.
	rows, err := tx.Query(`SELECT msg_id,ts,p.value->>0,p.value->>1 FROM chats c, json_each(c.pending_read_ids) p
		JOIN messages ON chat_jid=c.jid AND msg_id=p.key WHERE c.jid=? AND `+resolvedReadAnchor, pn)
	if err != nil {
		return err
	}
	defer rows.Close()
	type anchor struct {
		id            string
		ts, at, order int64
	}
	var pending []anchor
	for rows.Next() {
		var a anchor
		if err := rows.Scan(&a.id, &a.ts, &a.at, &a.order); err != nil {
			return err
		}
		pending = append(pending, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, a := range pending {
		// This row already existed when we merged. Retain its ordering
		// relative to other messages from the same second.
		if err := clearChatUnreadThrough(tx, pn, fromUnix(a.ts), []string{a.id}, true, time.UnixMilli(a.at), a.id, a.order); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE chats SET pending_read_ids=(
			SELECT json_group_object(key,json(value)) FROM json_each(pending_read_ids) WHERE key!=?)
			WHERE jid=?`, a.id, pn); err != nil {
			return err
		}
	}
	return nil
}

func migrateLIDSenderToPN(tx *sql.Tx, lidJID, pnJID string) error {
	if _, err := tx.Exec(`UPDATE messages SET sender_jid = ? WHERE sender_jid = ?`, pnJID, lidJID); err != nil {
		return fmt.Errorf("rewrite lid message senders: %w", err)
	}
	if _, err := tx.Exec(`UPDATE messages SET quoted_sender_jid = ? WHERE quoted_sender_jid = ?
		AND NOT EXISTS (SELECT 1 FROM private_group_replies p WHERE p.msg_id=messages.msg_id AND p.chat_jid=messages.chat_jid)`, pnJID, lidJID); err != nil {
		return fmt.Errorf("rewrite lid quoted message senders: %w", err)
	}
	return nil
}

func migrateLIDGroupIdentitiesToPN(tx *sql.Tx, lidJID, pnJID string) error {
	if _, err := tx.Exec(`UPDATE groups SET owner_jid = ? WHERE owner_jid = ?`, pnJID, lidJID); err != nil {
		return fmt.Errorf("rewrite lid group owners: %w", err)
	}
	if _, err := tx.Exec(`
		INSERT INTO group_participants(group_jid, user_jid, role, updated_at)
		SELECT group_jid, ?, role, updated_at
		FROM group_participants
		WHERE user_jid = ?
		ON CONFLICT(group_jid, user_jid) DO UPDATE SET
			role = CASE
				WHEN excluded.updated_at >= group_participants.updated_at THEN excluded.role
				ELSE group_participants.role
			END,
			updated_at = max(group_participants.updated_at, excluded.updated_at)
	`, pnJID, lidJID); err != nil {
		return fmt.Errorf("merge lid group participants: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM group_participants WHERE user_jid = ?`, lidJID); err != nil {
		return fmt.Errorf("delete lid group participants: %w", err)
	}
	return nil
}

// migrateLIDMessageReceiptsToPN carries what recipients reported across with
// the messages they reported on. Without this the rows would go down with the
// LID chat row and a delivered or read message would fall back to sent.
func migrateLIDMessageReceiptsToPN(tx *sql.Tx, lidJID, pnJID string) error {
	const rank = `CASE %s.status WHEN 'delivered' THEN 1 WHEN 'read' THEN 2 WHEN 'played' THEN 3 ELSE 0 END`
	// The recipient is the same person under both identities, in this chat and
	// in every group they report in, so it is rewritten too: leaving it would
	// count one recipient twice.
	if _, err := tx.Exec(fmt.Sprintf(`
		INSERT INTO message_receipts(chat_jid, msg_id, recipient_jid, status, ts)
		SELECT CASE WHEN chat_jid = ?1 THEN ?2 ELSE chat_jid END,
			msg_id,
			CASE WHEN recipient_jid = ?1 THEN ?2 ELSE recipient_jid END,
			status, ts
		FROM message_receipts
		WHERE chat_jid = ?1 OR recipient_jid = ?1
		ON CONFLICT(chat_jid, msg_id, recipient_jid) DO UPDATE SET
			status = CASE WHEN %s > %s THEN excluded.status ELSE message_receipts.status END,
			ts = CASE WHEN %s > %s THEN excluded.ts ELSE message_receipts.ts END
	`,
		fmt.Sprintf(rank, "excluded"), fmt.Sprintf(rank, "message_receipts"),
		fmt.Sprintf(rank, "excluded"), fmt.Sprintf(rank, "message_receipts"),
	), lidJID, pnJID); err != nil {
		return fmt.Errorf("migrate lid message receipts: %w", err)
	}
	if _, err := tx.Exec(
		`DELETE FROM message_receipts WHERE chat_jid = ? OR recipient_jid = ?`, lidJID, lidJID,
	); err != nil {
		return fmt.Errorf("delete migrated lid message receipts: %w", err)
	}
	return nil
}

func migrateLIDMessageLocationsToPN(tx *sql.Tx, lidJID, pnJID string) error {
	if _, err := tx.Exec(`
		INSERT INTO message_locations(chat_jid, msg_id, latitude, longitude, name, address, is_live)
		SELECT ?, msg_id, latitude, longitude, name, address, is_live
		FROM message_locations
		WHERE chat_jid = ?
			AND NOT EXISTS (
				SELECT 1 FROM message_payload_purges p
				WHERE p.chat_jid IN (?, ?) AND p.msg_id = message_locations.msg_id
			)
		ON CONFLICT(chat_jid, msg_id) DO UPDATE SET
			latitude = excluded.latitude,
			longitude = excluded.longitude,
			name = COALESCE(NULLIF(excluded.name, ''), message_locations.name),
			address = COALESCE(NULLIF(excluded.address, ''), message_locations.address),
			is_live = excluded.is_live
	`, pnJID, lidJID, lidJID, pnJID); err != nil {
		return fmt.Errorf("migrate lid message locations: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM message_locations WHERE chat_jid = ?`, lidJID); err != nil {
		return fmt.Errorf("delete migrated lid message locations: %w", err)
	}
	if _, err := tx.Exec(`
		DELETE FROM message_locations
		WHERE EXISTS (
			SELECT 1 FROM message_payload_purges p
			WHERE p.chat_jid = message_locations.chat_jid AND p.msg_id = message_locations.msg_id
		)
	`); err != nil {
		return fmt.Errorf("suppress destination-only purged locations: %w", err)
	}
	return nil
}

// migrateLIDCallEventsToPN carries call history across with its chat.
// call_events references chats(jid) ON DELETE CASCADE, so without this step
// deleteLIDChat would silently delete every call recorded while only the
// hidden-user identity was known. A call already recorded under the
// phone-number chat (same call, event and time) keeps its own values and only
// fills what it lacks from the hidden-user row, as UpsertCallEvent merges.
// The caller is the same person under both identities, so sender_jid is
// rewritten in every chat, groups included.
func migrateLIDCallEventsToPN(tx *sql.Tx, lidJID, pnJID string) error {
	if _, err := tx.Exec(`
		INSERT INTO call_events(
			chat_jid, chat_name, sender_jid, sender_name, call_id, msg_id, event_type,
			direction, media, outcome, reason, call_type, duration_secs, ts, participants
		)
		SELECT ?2, chat_name,
			CASE WHEN sender_jid = ?1 THEN ?2 ELSE sender_jid END,
			sender_name, call_id, msg_id, event_type,
			direction, media, outcome, reason, call_type, duration_secs, ts, participants
		FROM call_events
		WHERE chat_jid = ?1
		ON CONFLICT(chat_jid, call_id, event_type, ts) DO UPDATE SET
			chat_name=COALESCE(NULLIF(call_events.chat_name,''), excluded.chat_name),
			sender_jid=COALESCE(NULLIF(call_events.sender_jid,''), excluded.sender_jid),
			sender_name=COALESCE(NULLIF(call_events.sender_name,''), excluded.sender_name),
			msg_id=COALESCE(NULLIF(call_events.msg_id,''), excluded.msg_id),
			direction=COALESCE(NULLIF(call_events.direction,''), excluded.direction),
			media=COALESCE(NULLIF(call_events.media,''), excluded.media),
			outcome=COALESCE(NULLIF(call_events.outcome,''), excluded.outcome),
			reason=COALESCE(NULLIF(call_events.reason,''), excluded.reason),
			call_type=COALESCE(NULLIF(call_events.call_type,''), excluded.call_type),
			duration_secs=CASE WHEN call_events.duration_secs > 0 THEN call_events.duration_secs ELSE excluded.duration_secs END,
			participants=COALESCE(NULLIF(call_events.participants,''), excluded.participants)
	`, lidJID, pnJID); err != nil {
		return fmt.Errorf("migrate lid call events: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM call_events WHERE chat_jid = ?`, lidJID); err != nil {
		return fmt.Errorf("delete migrated lid call events: %w", err)
	}
	if _, err := tx.Exec(`UPDATE call_events SET sender_jid = ? WHERE sender_jid = ?`, pnJID, lidJID); err != nil {
		return fmt.Errorf("rewrite lid call senders: %w", err)
	}
	return nil
}

func migrateLIDPollsToPN(tx *sql.Tx, lidJID, pnJID string) error {
	if err := migrateLIDPollRowsToPN(tx, lidJID, pnJID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM polls WHERE chat_jid = ? OR (sender_jid = ? AND chat_jid NOT GLOB '*@g.us')`, lidJID, lidJID); err != nil {
		return fmt.Errorf("delete migrated lid polls: %w", err)
	}
	if _, err := tx.Exec(`
		DELETE FROM polls
		WHERE EXISTS (
			SELECT 1 FROM message_payload_purges p
			WHERE p.chat_jid = polls.chat_jid AND p.msg_id = polls.msg_id
		)
	`); err != nil {
		return fmt.Errorf("suppress destination-only purged polls: %w", err)
	}

	if _, err := tx.Exec(`
		INSERT INTO poll_votes(chat_jid, poll_msg_id, voter_jid, vote_msg_id, selected_options_json, ts)
		SELECT
			CASE WHEN chat_jid = ? THEN ? ELSE chat_jid END,
			poll_msg_id,
			CASE WHEN voter_jid = ? THEN ? ELSE voter_jid END,
			vote_msg_id,
			selected_options_json,
			ts
		FROM poll_votes
		WHERE chat_jid = ? OR voter_jid = ?
		ON CONFLICT(chat_jid, poll_msg_id, voter_jid) DO UPDATE SET
			vote_msg_id = excluded.vote_msg_id,
			selected_options_json = excluded.selected_options_json,
			ts = excluded.ts
		WHERE excluded.ts >= poll_votes.ts
	`, lidJID, pnJID, lidJID, pnJID, lidJID, lidJID); err != nil {
		return fmt.Errorf("merge lid poll votes into pn rows: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM poll_votes WHERE chat_jid = ? OR voter_jid = ?`, lidJID, lidJID); err != nil {
		return fmt.Errorf("delete migrated lid poll votes: %w", err)
	}
	if _, err := tx.Exec(`
		DELETE FROM poll_votes
		WHERE EXISTS (
			SELECT 1 FROM message_payload_purges p
			WHERE p.chat_jid = poll_votes.chat_jid
				AND (p.msg_id = poll_votes.poll_msg_id OR p.msg_id = poll_votes.vote_msg_id)
		)
	`); err != nil {
		return fmt.Errorf("suppress migrated purged poll votes: %w", err)
	}
	return nil
}

func migrateLIDPollRowsToPN(tx *sql.Tx, lidJID, pnJID string) error {
	rows, err := tx.Query(`
		SELECT chat_jid, msg_id, COALESCE(sender_jid,''), question, options_json, selectable_count, created_ts
		FROM polls
		WHERE chat_jid = ? OR (sender_jid = ? AND chat_jid NOT GLOB '*@g.us')
	`, lidJID, lidJID)
	if err != nil {
		return fmt.Errorf("load lid polls: %w", err)
	}
	defer rows.Close()

	type pollRow struct {
		chatJID         string
		msgID           string
		senderJID       string
		question        string
		optionsJSON     string
		selectableCount int64
		createdTS       int64
	}
	var polls []pollRow
	for rows.Next() {
		var p pollRow
		if err := rows.Scan(&p.chatJID, &p.msgID, &p.senderJID, &p.question, &p.optionsJSON, &p.selectableCount, &p.createdTS); err != nil {
			return fmt.Errorf("scan lid poll: %w", err)
		}
		polls = append(polls, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, p := range polls {
		destChat := p.chatJID
		if destChat == lidJID {
			destChat = pnJID
		}
		destSender := p.senderJID
		if destSender == lidJID && !strings.HasSuffix(p.chatJID, "@g.us") {
			destSender = pnJID
		}
		var payloadPurged int
		if err := tx.QueryRow(`
			SELECT EXISTS(SELECT 1 FROM message_payload_purges WHERE chat_jid = ? AND msg_id = ?)
		`, destChat, p.msgID).Scan(&payloadPurged); err != nil {
			return fmt.Errorf("check migrated poll purge ledger: %w", err)
		}
		if payloadPurged != 0 {
			if _, err := tx.Exec(`DELETE FROM poll_votes WHERE chat_jid = ? AND poll_msg_id = ?`, destChat, p.msgID); err != nil {
				return fmt.Errorf("delete purged migrated poll votes: %w", err)
			}
			if _, err := tx.Exec(`DELETE FROM polls WHERE chat_jid = ? AND msg_id = ?`, destChat, p.msgID); err != nil {
				return fmt.Errorf("delete purged migrated poll: %w", err)
			}
			continue
		}
		optionsJSON, err := mergedPollOptionsJSONTx(tx, destChat, p.msgID, p.optionsJSON)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO polls(chat_jid, msg_id, sender_jid, question, options_json, selectable_count, created_ts)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(chat_jid, msg_id) DO UPDATE SET
				sender_jid = COALESCE(NULLIF(excluded.sender_jid, ''), polls.sender_jid),
				question = excluded.question,
				options_json = excluded.options_json,
				selectable_count = excluded.selectable_count,
				created_ts = max(polls.created_ts, excluded.created_ts)
		`, destChat, p.msgID, destSender, p.question, optionsJSON, p.selectableCount, p.createdTS); err != nil {
			return fmt.Errorf("merge lid poll into pn row: %w", err)
		}
	}
	return nil
}

func mergedPollOptionsJSONTx(tx *sql.Tx, chatJID, msgID, incomingJSON string) (string, error) {
	incoming, err := decodePollOptionsJSON(incomingJSON)
	if err != nil {
		return "", err
	}
	var existingJSON string
	err = tx.QueryRow(`SELECT options_json FROM polls WHERE chat_jid = ? AND msg_id = ?`, chatJID, msgID).Scan(&existingJSON)
	if err == nil {
		existing, err := decodePollOptionsJSON(existingJSON)
		if err != nil {
			return "", err
		}
		incoming = mergePollOptions(incoming, existing)
	} else if err != sql.ErrNoRows {
		return "", err
	}
	out, err := json.Marshal(incoming)
	if err != nil {
		return "", fmt.Errorf("marshal migrated poll options: %w", err)
	}
	return string(out), nil
}

func decodePollOptionsJSON(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var options []string
	if err := json.Unmarshal([]byte(raw), &options); err != nil {
		return nil, fmt.Errorf("unmarshal migrated poll options: %w", err)
	}
	return options, nil
}

func deleteLIDChat(tx *sql.Tx, lidJID string) error {
	if _, err := tx.Exec(`DELETE FROM chats WHERE jid = ?`, lidJID); err != nil {
		return fmt.Errorf("delete migrated lid chat: %w", err)
	}
	return nil
}
