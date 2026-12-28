package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/store/storedb"
)

var ErrMessageNotTombstoned = errors.New("message is not tombstoned")

type UpsertMessageParams struct {
	GroupAuthorLID           string
	Scheduled                *ScheduledPart
	ResolvePendingRead       bool
	IncrementUnread          bool
	HistoryDiagnostic        string
	ParentMsgID              string
	AssociationType          string
	MentionedJIDs            []string
	ArchiveIncoming          bool
	ArchiveObservedMS        int64
	ArchiveSettingObservedMS int64
	ChatJID                  string
	ChatName                 string
	MsgID                    string
	SenderJID                string
	SenderName               string
	Timestamp                time.Time
	FromMe                   bool
	Text                     string
	DisplayText              string
	QuotedMsgID              string
	QuotedSenderJID          string
	Buttons                  []Button
	IsForwarded              bool
	ForwardingScore          uint32
	SentByAI                 string
	ReactionToID             string
	ReactionEmoji            string
	MediaType                string
	MediaCaption             string
	Filename                 string
	MimeType                 string
	DirectPath               string
	MediaKey                 []byte
	FileSHA256               []byte
	FileEncSHA256            []byte
	FileLength               uint64
	Edited                   bool
	Revoked                  bool
	DeletedForMe             bool
	DeletedAt                time.Time
	DeletionReason           string
	// SkipOwnReadMark keeps a FromMe row from marking the chat read. Set it for
	// rows that are not replies, such as calls and poll votes.
	SkipOwnReadMark bool
}

func (d *DB) messageSelectColumns(snippet string) string {
	return fmt.Sprintf(`m.rowid, m.chat_jid, COALESCE(c.name,''), m.msg_id, COALESCE(m.sender_jid,''), COALESCE(m.sender_name,''), m.ts, m.from_me, COALESCE(m.text,''), COALESCE(m.display_text,''), COALESCE(m.quoted_msg_id,''), COALESCE(m.quoted_sender_jid,''), m.is_forwarded, m.forwarding_score, COALESCE(m.reaction_to_id,''), COALESCE(m.reaction_emoji,''), COALESCE(m.media_type,''), COALESCE(m.media_caption,''), COALESCE(m.filename,''), COALESCE(m.mime_type,''), COALESCE(m.direct_path,''), COALESCE(m.local_path,''), COALESCE(m.downloaded_at,0), CASE WHEN s.msg_id IS NULL THEN 0 ELSE 1 END, COALESCE(s.starred_at,0), m.revoked, m.deleted_for_me, COALESCE(m.deleted_at,0), COALESCE(m.deletion_reason,''), COALESCE(m.payload_purged_at,0), m.edited, COALESCE(m.buttons,''), %s, %s`, d.receiptColumns(), snippetSQL(snippet))
}

// receiptColumns counts, per message, how many recipients have it and how many
// have read it. A store from before the receipt table answers zero to both.
func (d *DB) receiptColumns() string {
	if !d.receiptsEnabled {
		return "0, 0"
	}
	return `(SELECT COUNT(*) FROM message_receipts r WHERE r.chat_jid = m.chat_jid AND r.msg_id = m.msg_id), ` +
		`(SELECT COUNT(*) FROM message_receipts r WHERE r.chat_jid = m.chat_jid AND r.msg_id = m.msg_id AND r.status IN ('read','played'))`
}

func snippetSQL(snippet string) string {
	if strings.TrimSpace(snippet) == "" {
		return "''"
	}
	return snippet
}

func (d *DB) UpsertMessage(p UpsertMessageParams) error {
	var deletedAt sql.NullInt64
	if p.Revoked || p.DeletedForMe || !p.DeletedAt.IsZero() {
		if p.DeletedAt.IsZero() {
			p.DeletedAt = p.Timestamp
		}
		if p.DeletedAt.IsZero() {
			p.DeletedAt = nowUTC()
		}
		deletedAt = sql.NullInt64{Int64: unix(p.DeletedAt), Valid: true}
		if strings.TrimSpace(p.DeletionReason) == "" {
			switch {
			case p.DeletedForMe:
				p.DeletionReason = MessageDeletionReasonWhatsAppDeleteForMe
			case p.Revoked:
				p.DeletionReason = MessageDeletionReasonWhatsAppRevoke
			default:
				p.DeletionReason = MessageDeletionReasonExplicit
			}
		}
	}
	var buttonsJSON sql.NullString
	if len(p.Buttons) > 0 {
		if b, err := json.Marshal(p.Buttons); err == nil {
			buttonsJSON = sql.NullString{String: string(b), Valid: true}
		}
	}
	editedTS := int64(0)
	if p.Edited {
		editedTS = unix(p.Timestamp)
	}
	params := storedb.UpsertMessageParams{
		ChatJid:    p.ChatJID,
		ChatName:   nullString(p.ChatName),
		MsgID:      p.MsgID,
		SenderJid:  nullString(p.SenderJID),
		SenderName: nullString(p.SenderName),
		Ts:         unix(p.Timestamp),
		FromMe:     boolToInt64(p.FromMe),
		// Raw message content must match the conversation, including surrounding
		// whitespace. Keep normalization confined to display fields and names.
		Text:            nullStringIfEmpty(p.Text),
		DisplayText:     nullString(p.DisplayText),
		QuotedMsgID:     nullString(p.QuotedMsgID),
		QuotedSenderJid: nullString(p.QuotedSenderJID),
		IsForwarded:     boolToInt64(p.IsForwarded),
		ForwardingScore: int64(p.ForwardingScore),
		SentByAi:        nullString(p.SentByAI),
		ReactionToID:    nullString(p.ReactionToID),
		ReactionEmoji:   nullString(p.ReactionEmoji),
		MediaType:       nullString(p.MediaType),
		MediaCaption:    nullStringIfEmpty(p.MediaCaption),
		Filename:        nullString(p.Filename),
		MimeType:        nullString(p.MimeType),
		DirectPath:      nullString(p.DirectPath),
		MediaKey:        p.MediaKey,
		FileSha256:      p.FileSHA256,
		FileEncSha256:   p.FileEncSHA256,
		FileLength:      sqlNullInt64(int64(p.FileLength)),
		Revoked:         boolToInt64(p.Revoked),
		DeletedForMe:    boolToInt64(p.DeletedForMe),
		DeletedAt:       deletedAt,
		DeletionReason:  nullString(p.DeletionReason),
		Edited:          boolToInt64(p.Edited),
		EditedTs:        editedTS,
		Buttons:         buttonsJSON,
		ChatJid_2:       strings.TrimSpace(p.ChatJID),
		MsgID_2:         strings.TrimSpace(p.MsgID),
	}
	markRead := p.marksChatRead()
	group := strings.HasSuffix(p.ChatJID, "@g.us")
	if group && p.GroupAuthorLID == "" && strings.HasSuffix(p.SenderJID, "@lid") {
		p.GroupAuthorLID = p.SenderJID
	}
	if !group && p.Scheduled == nil && !p.ArchiveIncoming && !p.IncrementUnread && !p.ResolvePendingRead && !markRead && p.MentionedJIDs == nil && p.ParentMsgID == "" && p.HistoryDiagnostic == "" && !p.Edited {
		return d.q.UpsertMessage(storeCtx(), params)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Decide and write under the writer lock before reading message state.
	// A deferred read-then-write transaction can fail with SQLITE_BUSY_SNAPSHOT.
	if p.ArchiveIncoming {
		if err := recordChatArchiveIncoming(tx, p.ChatJID, p.MsgID, p.Timestamp, p.ArchiveObservedMS, p.ArchiveSettingObservedMS, false); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(storeCtx(), `UPDATE chats SET unread = unread WHERE jid = ?`, p.ChatJID); err != nil {
		return err
	}
	// A first-seen edit uses the target ID but carries the edit time.
	// It cannot locate a read receipt until the original arrives.
	var awaitingOriginal bool
	if p.Edited {
		if err := tx.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM messages WHERE chat_jid=? AND msg_id=? AND `+resolvedReadAnchor+`)`, p.ChatJID, p.MsgID).Scan(&awaitingOriginal); err != nil {
			return err
		}
		// An edit can be the only readable copy. Show a marker without
		// claiming a receipt position until we have the original.
		if awaitingOriginal && p.IncrementUnread {
			if _, err := tx.Exec(`INSERT INTO chats(jid,kind,unread)
				SELECT ?, 'unknown', 1 WHERE NOT EXISTS (
					SELECT 1 FROM messages WHERE chat_jid=? AND msg_id=? AND awaiting_original!=0)
				ON CONFLICT(jid) DO UPDATE SET unread=1 WHERE NOT EXISTS (
					SELECT 1 FROM json_each(chats.pending_read_ids) WHERE key=?)`,
				p.ChatJID, p.ChatJID, p.MsgID, p.MsgID); err != nil {
				return err
			}
		}
	}
	// The delivery receipt covers both the row and its unread transition.
	// Recheck under the writer lock in case another delivery won the race.
	var pendingReadAt, pendingOrder int64
	// Edits share the target ID but do not provide the original position.
	if !p.Edited && (p.IncrementUnread || p.ResolvePendingRead) {
		// Either a live retry or a history import can supply the missing anchor.
		if err := tx.QueryRow(`SELECT COALESCE(MAX(value->>0),0), COALESCE(MAX(value->>1),0) FROM chats, json_each(chats.pending_read_ids)
			WHERE jid=? AND key=?`, p.ChatJID, p.MsgID).Scan(&pendingReadAt, &pendingOrder); err != nil {
			return err
		}
	}
	var countedLive bool
	if p.IncrementUnread && !p.Edited && pendingReadAt == 0 {
		row, err := d.q.WithTx(tx).GetMessage(storeCtx(), storedb.GetMessageParams{ChatJid: p.ChatJID, MsgID: p.MsgID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		first := err != nil || messageFromGetRow(row).IsUnreadPlaceholder()
		if !first && messageFromGetRow(row).Edited {
			if err := tx.QueryRow(`SELECT awaiting_original FROM messages WHERE chat_jid=? AND msg_id=?`, p.ChatJID, p.MsgID).Scan(&first); err != nil {
				return err
			}
		}
		if first {
			if countedLive, err = incrementChatUnread(tx, p.ChatJID, p.Timestamp); err != nil {
				return err
			}
		}
	}
	if markRead {
		stored, err := ownReplyStored(tx, p.ChatJID, p.MsgID)
		if err != nil {
			return err
		}
		markRead = !stored
	}
	if p.HistoryDiagnostic != "" {
		if err := recordMessageDiagnostic(tx, p.ChatJID, p.MsgID, DiagnosticKind(p.HistoryDiagnostic), p.HistoryDiagnostic, true); err != nil {
			return err
		}
	}
	if p.Scheduled != nil {
		if err := commitScheduledRelease(tx, *p.Scheduled); err != nil {
			return err
		}
	}
	if group && !p.Revoked {
		// When only one delivery carries a LID, require the same sender
		// and quote payload. Pending edits and empty placeholders can
		// acquire the original payload from the same participant.
		if _, err := tx.Exec(`UPDATE messages SET group_author_lid=''
			WHERE chat_jid=? AND msg_id=? AND deleted_at IS NULL AND payload_purged_at IS NULL
			AND CASE WHEN ?='' THEN group_author_lid LIKE '%@lid' OR sender_jid LIKE '%@lid'
				ELSE group_author_lid IS NULL AND coalesce(sender_jid,'') NOT LIKE '%@lid'
					AND (sender_jid IS NOT ? OR from_me!=? OR (awaiting_original=0 AND NOT (
						coalesce(display_text,'')='(message)' AND trim(coalesce(text,''))='' AND from_me=0
						AND edited=0 AND revoked=0 AND deleted_for_me=0 AND buttons IS NULL
						AND media_type IS NULL AND reaction_to_id IS NULL AND reaction_emoji IS NULL))) END
			AND (sender_jid,from_me,text,media_type,media_caption,filename,mime_type,direct_path,
				media_key,file_sha256,file_enc_sha256,file_length) IS NOT (?,?,?,?,?,?,?,?,?,?,?,?)`,
			p.ChatJID, p.MsgID, p.GroupAuthorLID, params.SenderJid, params.FromMe,
			params.SenderJid, params.FromMe, params.Text, params.MediaType, params.MediaCaption,
			params.Filename, params.MimeType, params.DirectPath, params.MediaKey, params.FileSha256, params.FileEncSha256, params.FileLength); err != nil {
			return err
		}
	}
	if err := d.q.WithTx(tx).UpsertMessage(storeCtx(), params); err != nil {
		return err
	}
	if group && p.GroupAuthorLID != "" && !p.Revoked {
		// Keep the delivery identity across number changes. Conflicting
		// evidence disables private quotes instead of choosing a winner.
		if _, err := tx.Exec(`UPDATE messages SET group_author_lid=CASE
			WHEN group_author_lid IS NULL THEN ? ELSE '' END
			WHERE chat_jid=? AND msg_id=? AND from_me=? AND deleted_at IS NULL AND payload_purged_at IS NULL
			AND (group_author_lid IS NULL OR group_author_lid NOT IN ('',?))`,
			p.GroupAuthorLID, p.ChatJID, p.MsgID, p.FromMe, p.GroupAuthorLID); err != nil {
			return err
		}
	}
	if awaitingOriginal || p.ResolvePendingRead || countedLive {
		if _, err := tx.Exec(`UPDATE messages SET awaiting_original=?, counted_live=counted_live OR ?
			WHERE chat_jid=? AND msg_id=? AND (awaiting_original!=? OR ?)`, awaitingOriginal, countedLive, p.ChatJID, p.MsgID, awaitingOriginal, countedLive); err != nil {
			return err
		}
	}
	if pendingReadAt != 0 {
		if err := resolvePendingRead(tx, p.ChatJID, p.MsgID, p.Timestamp, pendingReadAt, pendingOrder); err != nil {
			return err
		}
	}
	if p.ParentMsgID != "" {
		if err := storeHDParent(tx, p); err != nil {
			return err
		}
	}
	if err := storeMessageMentions(tx, p); err != nil {
		return err
	}
	if markRead {
		if err := clearChatUnreadThrough(tx, p.ChatJID, p.Timestamp, []string{p.MsgID}, true, time.Time{}, "", time.Now().UnixNano()); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

// Contentless protocol rows never contributed unread content. Edits, deletion
// tombstones and previously read payloads must remain duplicates even if empty.
func (m Message) IsUnreadPlaceholder() bool {
	return m.DisplayText == "(message)" && strings.TrimSpace(m.Text) == "" &&
		!m.FromMe && !m.Edited && !m.Revoked && !m.DeletedForMe &&
		m.DeletedAt == nil && m.PayloadPurgedAt == nil &&
		m.ReactionToID == "" && m.ReactionEmoji == "" &&
		m.MediaType == "" && len(m.Buttons) == 0
}

// marksChatRead reports whether storing this row means the account answered the
// chat. Only a real message from this account counts: reactions, edits,
// deletions and contentless protocol rows do not, mirroring which incoming rows
// are readable. SkipOwnReadMark opts a row out (calls, votes).
func (p UpsertMessageParams) marksChatRead() bool {
	return p.FromMe && !p.SkipOwnReadMark && !p.Timestamp.IsZero() &&
		strings.TrimSpace(p.ChatJID) != "" &&
		!p.Edited && !p.Revoked && !p.DeletedForMe && p.DeletedAt.IsZero() &&
		strings.TrimSpace(p.ReactionToID) == "" && strings.TrimSpace(p.ReactionEmoji) == "" &&
		(p.DisplayText != "(message)" || strings.TrimSpace(p.Text) != "")
}

// ownReplyStored reports whether this message ID is already stored as a reply.
// Re-storing it (replay, retry, backfill) must not clear an unread marker or
// count that was set after the original reply.
func ownReplyStored(db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, chatJID, msgID string) (bool, error) {
	var one int
	// A tombstone is proof of prior processing even after its payload is purged.
	err := db.QueryRowContext(storeCtx(), `SELECT 1 FROM messages WHERE chat_jid = ? AND msg_id = ? AND from_me = 1 AND (revoked != 0 OR deleted_for_me != 0 OR deleted_at IS NOT NULL OR (COALESCE(reaction_to_id,'') = '' AND COALESCE(reaction_emoji,'') = '' AND (COALESCE(display_text,'') != '(message)' OR TRIM(COALESCE(text,'')) != '')))`, strings.TrimSpace(chatJID), strings.TrimSpace(msgID)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (d *DB) MarkMessageRevoked(chatJID, msgID string) error {
	n, err := d.q.MarkMessageRevoked(storeCtx(), storedb.MarkMessageRevokedParams{
		DeletedAt:      sql.NullInt64{Int64: nowUTC().Unix(), Valid: true},
		DeletionReason: nullString(MessageDeletionReasonWhatsAppRevoke),
		ChatJid:        strings.TrimSpace(chatJID),
		MsgID:          strings.TrimSpace(msgID),
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteForMeIdentity binds the local row and the fields used by WhatsApp's
// patch. The chat and case-sensitive message ID travel separately.
type DeleteForMeIdentity struct {
	RowID     int64  `json:"row_id"`
	FromMe    bool   `json:"from_me"`
	Sender    string `json:"sender"`
	Timestamp int64  `json:"timestamp"`
}

func (m Message) DeleteForMeIdentity() DeleteForMeIdentity {
	return DeleteForMeIdentity{RowID: m.rowID, FromMe: m.FromMe, Sender: m.SenderJID, Timestamp: unix(m.Timestamp)}
}

// An accepted local patch must never create a placeholder or tombstone a
// replacement inserted under the same chat and message ID during the call.
func (d *DB) MarkBoundMessageDeletedForMe(msg Message) error {
	result, err := d.sql.Exec(`UPDATE messages SET deleted_for_me=1,
		deleted_at=coalesce(deleted_at,?), deletion_reason=CASE WHEN deleted_at IS NULL THEN ? ELSE deletion_reason END,
		edited=0, edited_ts=0
		WHERE rowid=? AND chat_jid=? AND msg_id=? AND from_me=? AND coalesce(sender_jid,'')=? AND ts=?
		AND revoked=0 AND payload_purged_at IS NULL AND (deleted_at IS NULL OR deleted_for_me=1)`,
		nowUTC().Unix(), MessageDeletionReasonWhatsAppDeleteForMe, msg.rowID, msg.ChatJID, msg.MsgID, msg.FromMe, msg.SenderJID, unix(msg.Timestamp))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("the stored message changed during deletion")
	}
	return nil
}

func (d *DB) MarkMessageDeletedForMe(chatJID, msgID, senderJID string, fromMe bool, deletedAt time.Time) error {
	chatJID = strings.TrimSpace(chatJID)
	msgID = strings.TrimSpace(msgID)
	if chatJID == "" {
		return fmt.Errorf("chat JID is required")
	}
	if msgID == "" {
		return fmt.Errorf("message ID is required")
	}
	if deletedAt.IsZero() {
		deletedAt = nowUTC()
	}
	n, err := d.q.MarkMessageDeletedForMe(storeCtx(), storedb.MarkMessageDeletedForMeParams{
		DeletedAt:      sql.NullInt64{Int64: unix(deletedAt), Valid: true},
		DeletionReason: nullString(MessageDeletionReasonWhatsAppDeleteForMe),
		ChatJid:        chatJID,
		MsgID:          msgID,
	})
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	return d.UpsertMessage(UpsertMessageParams{
		ChatJID:      chatJID,
		MsgID:        msgID,
		SenderJID:    senderJID,
		Timestamp:    deletedAt,
		FromMe:       fromMe,
		DeletedForMe: true,
		DeletedAt:    deletedAt,
	})
}

func (d *DB) MarkMessageDeletedForMePreserveMedia(chatJID, msgID string) error {
	chatJID = strings.TrimSpace(chatJID)
	msgID = strings.TrimSpace(msgID)
	if chatJID == "" {
		return fmt.Errorf("chat JID is required")
	}
	if msgID == "" {
		return fmt.Errorf("message ID is required")
	}
	n, err := d.q.MarkMessageDeletedForMePreserveMedia(storeCtx(), storedb.MarkMessageDeletedForMePreserveMediaParams{
		DeletedAt:      sql.NullInt64{Int64: nowUTC().Unix(), Valid: true},
		DeletionReason: nullString(MessageDeletionReasonWhatsAppDeleteForMe),
		ChatJid:        chatJID,
		MsgID:          msgID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (d *DB) ClearMessageLocalMedia(chatJID, msgID string) error {
	chatJID = strings.TrimSpace(chatJID)
	msgID = strings.TrimSpace(msgID)
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE messages SET local_path = NULL, downloaded_at = NULL WHERE chat_jid = ? AND msg_id = ?`, chatJID, msgID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec(`DELETE FROM message_local_media_aliases WHERE chat_jid = ? AND msg_id = ?`, chatJID, msgID); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) MessageLocalMediaPaths(chatJID, msgID string) ([]string, error) {
	rows, err := d.sql.Query(`
		SELECT local_path FROM messages
		WHERE chat_jid = ? AND msg_id = ? AND COALESCE(local_path, '') != ''
		UNION
		SELECT local_path FROM message_local_media_aliases
		WHERE chat_jid = ? AND msg_id = ? AND COALESCE(local_path, '') != ''
		ORDER BY 1
	`, strings.TrimSpace(chatJID), strings.TrimSpace(msgID), strings.TrimSpace(chatJID), strings.TrimSpace(msgID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, rows.Err()
}

func (d *DB) UpdateMessageText(chatJID, msgID, text string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n, err := d.q.WithTx(tx).UpdateMessageText(storeCtx(), storedb.UpdateMessageTextParams{
		// Explicit edits need the same raw-content preservation as sync upserts.
		Text:        nullStringIfEmpty(text),
		DisplayText: nullString(text),
		ChatJid:     strings.TrimSpace(chatJID),
		MsgID:       strings.TrimSpace(msgID),
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec(`DELETE FROM message_mentions WHERE chat_jid=? AND msg_id=?`, strings.TrimSpace(chatJID), strings.TrimSpace(msgID)); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) PurgeMessage(chatJID, msgID string) error {
	chatJID = strings.TrimSpace(chatJID)
	msgID = strings.TrimSpace(msgID)
	if chatJID == "" {
		return fmt.Errorf("chat JID is required")
	}
	if msgID == "" {
		return fmt.Errorf("message ID is required")
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var deletedAt sql.NullInt64
	var deletionReason sql.NullString
	if err := tx.QueryRow(`SELECT deleted_at, deletion_reason FROM messages WHERE chat_jid = ? AND msg_id = ?`, chatJID, msgID).Scan(&deletedAt, &deletionReason); err != nil {
		return err
	}
	if !deletedAt.Valid {
		return ErrMessageNotTombstoned
	}
	if strings.TrimSpace(deletionReason.String) == "" {
		deletionReason = nullString(MessageDeletionReasonExplicit)
	}
	purgedAt := nowUTC().Unix()
	if _, err := tx.Exec(`
		INSERT INTO message_payload_purges(chat_jid, msg_id, purged_at, deleted_at, deletion_reason)
		VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(chat_jid, msg_id) DO UPDATE SET
			purged_at = min(message_payload_purges.purged_at, excluded.purged_at),
			deleted_at = min(message_payload_purges.deleted_at, excluded.deleted_at),
			deletion_reason = COALESCE(NULLIF(message_payload_purges.deletion_reason, ''), excluded.deletion_reason)
	`, chatJID, msgID, purgedAt, deletedAt.Int64, deletionReason.String); err != nil {
		return err
	}
	for _, stmt := range []string{
		`DELETE FROM poll_votes WHERE chat_jid = ? AND (poll_msg_id = ? OR vote_msg_id = ?)`,
		`DELETE FROM polls WHERE chat_jid = ? AND msg_id = ?`,
		`DELETE FROM starred WHERE chat_jid = ? AND msg_id = ?`,
		`DELETE FROM message_local_media_aliases WHERE chat_jid = ? AND msg_id = ?`,
		`DELETE FROM message_locations WHERE chat_jid = ? AND msg_id = ?`,
	} {
		args := []any{chatJID, msgID}
		if strings.Contains(stmt, "vote_msg_id") {
			args = append(args, msgID)
		}
		if _, err := tx.Exec(stmt, args...); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(clearMessagePayloadSQL+`,
			group_author_lid = NULL, payload_purged_at = COALESCE(payload_purged_at, ?)
		WHERE chat_jid = ? AND msg_id = ?
	`, purgedAt, chatJID, msgID); err != nil {
		return err
	}
	return tx.Commit()
}

// Purge and LID migration clear the same payload, but only purge records a new timestamp.
const clearMessagePayloadSQL = `
		UPDATE messages SET
			chat_name = NULL,
			sender_jid = NULL,
			sender_name = NULL,
			text = NULL,
			display_text = NULL,
			quoted_msg_id = NULL,
			quoted_sender_jid = NULL,
			is_forwarded = 0,
			forwarding_score = 0,
			sent_by_ai = NULL,
			reaction_to_id = NULL,
			reaction_emoji = NULL,
			media_type = NULL,
			media_caption = NULL,
			filename = NULL,
			mime_type = NULL,
			direct_path = NULL,
			media_key = NULL,
			file_sha256 = NULL,
			file_enc_sha256 = NULL,
			file_length = NULL,
			local_path = NULL,
			downloaded_at = NULL,
			media_unavailable_at = NULL,
			edited = 0,
			edited_ts = 0,
			buttons = NULL`

type ListMessagesParams struct {
	key       *messagePageKey
	ChatJID   string
	ChatJIDs  []string
	SenderJID string
	Limit     int
	Before    *time.Time
	After     *time.Time
	FromMe    *bool
	Asc       bool
	Forwarded bool
	Starred   bool
}

func (d *DB) ListMessages(p ListMessagesParams) ([]Message, error) {
	if p.Limit <= 0 {
		p.Limit = 50
	}
	const from = `
		FROM messages m
		LEFT JOIN chats c ON c.jid = m.chat_jid
		LEFT JOIN starred s ON s.chat_jid = m.chat_jid AND s.msg_id = m.msg_id
		WHERE m.deleted_at IS NULL`
	filter, filterArgs := p.messageFilter()
	order := " ORDER BY m.ts DESC, m.rowid DESC"
	if p.Asc {
		order = " ORDER BY m.ts ASC, m.rowid ASC"
	}
	query := `SELECT ` + d.messageSelectColumns("") + from
	var args []any
	if chats := uniqueNonEmptyStrings(append([]string{p.ChatJID}, p.ChatJIDs...)); len(chats) > 1 {
		// One chat under several JIDs (a phone number and its LID): take each
		// JID's first rows through idx_messages_chat_ts and order only those.
		// With "chat_jid IN (...)" SQLite reads and sorts every message of the
		// chat, and computes each one's columns, to return the first few.
		parts := make([]string, 0, len(chats))
		for _, chat := range chats {
			parts = append(parts, `SELECT rid FROM (SELECT m.rowid AS rid`+from+` AND m.chat_jid = ?`+filter+order+` LIMIT ?)`)
			args = append(args, chat)
			args = append(args, filterArgs...)
			args = append(args, p.Limit)
		}
		query += ` AND m.rowid IN (` + strings.Join(parts, ` UNION ALL `) + `)`
	} else {
		query, args = appendStringFilter(query, args, "m.chat_jid", p.ChatJID, p.ChatJIDs)
		query += filter
		args = append(args, filterArgs...)
	}
	query += order + " LIMIT ?"
	args = append(args, p.Limit)
	return d.scanMessages(query, args...)
}

// messageFilter is the part of ListMessages' WHERE clause that does not name
// a chat.
func (p ListMessagesParams) messageFilter() (string, []any) {
	var filter string
	var args []any
	if p.key != nil {
		op := "<"
		if p.Asc {
			op = ">"
		}
		filter += " AND (m.ts" + op + "? OR (m.ts=? AND m.rowid" + op + "?))"
		args = append(args, p.key.ts, p.key.ts, p.key.row)
	}
	if p.After != nil {
		filter += " AND m.ts > ?"
		args = append(args, unix(*p.After))
	}
	if p.Before != nil {
		filter += " AND m.ts < ?"
		args = append(args, unix(*p.Before))
	}
	if strings.TrimSpace(p.SenderJID) != "" {
		filter += " AND m.sender_jid = ?"
		args = append(args, strings.TrimSpace(p.SenderJID))
	}
	if p.FromMe != nil {
		filter += " AND m.from_me = ?"
		args = append(args, boolToInt(*p.FromMe))
	}
	if p.Forwarded {
		filter += " AND m.is_forwarded = 1"
	}
	if p.Starred {
		filter += " AND s.msg_id IS NOT NULL"
	}
	return filter, args
}

func appendStringFilter(query string, args []any, column, value string, values []string) (string, []any) {
	filterValues := uniqueNonEmptyStrings(append([]string{value}, values...))
	switch len(filterValues) {
	case 0:
		return query, args
	case 1:
		query += " AND " + column + " = ?"
		args = append(args, filterValues[0])
		return query, args
	default:
		query += " AND " + column + " IN (" + strings.TrimRight(strings.Repeat("?,", len(filterValues)), ",") + ")"
		for _, v := range filterValues {
			args = append(args, v)
		}
		return query, args
	}
}

func uniqueNonEmptyStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func (d *DB) GetMessage(chatJID, msgID string) (Message, error) {
	row, err := d.q.GetMessage(storeCtx(), storedb.GetMessageParams{ChatJid: chatJID, MsgID: msgID})
	if err != nil {
		return Message{}, err
	}
	messages := []Message{messageFromGetRow(row)}
	if err := attachMessageMetadata(d.readQuery(), messages); err != nil {
		return Message{}, err
	}
	return messages[0], nil
}

// A number alone cannot identify who owned it when a group message arrived.
func (d *DB) GroupAuthorLID(m Message) (string, error) {
	var lid string
	err := d.sql.QueryRow(`SELECT coalesce(group_author_lid,CASE WHEN sender_jid LIKE '%@lid' THEN sender_jid ELSE '' END)
		FROM messages WHERE rowid=? AND chat_jid=? AND msg_id=? AND deleted_at IS NULL AND payload_purged_at IS NULL`, m.rowID, m.ChatJID, m.MsgID).Scan(&lid)
	return lid, err
}

func (d *DB) CountMessages() (int64, error) {
	return d.q.CountMessages(storeCtx())
}

func (d *DB) GetOldestMessageInfo(chatJID string) (MessageInfo, error) {
	chatJID = strings.TrimSpace(chatJID)
	if chatJID == "" {
		return MessageInfo{}, fmt.Errorf("chat JID is required")
	}
	row, err := d.q.GetOldestMessageInfo(storeCtx(), chatJID)
	if err != nil {
		return MessageInfo{}, err
	}
	return messageInfoFromRow(row), nil
}

func (d *DB) GetLatestMessageInfo(chatJID string) (MessageInfo, error) {
	chatJID = strings.TrimSpace(chatJID)
	if chatJID == "" {
		return MessageInfo{}, fmt.Errorf("chat JID is required")
	}
	row, err := d.q.GetLatestMessageInfo(storeCtx(), chatJID)
	if err != nil {
		return MessageInfo{}, err
	}
	return messageInfoFromRow(storedb.GetOldestMessageInfoRow(row)), nil
}

func (d *DB) GetNextMessageInfo(chatJID, msgID string) (MessageInfo, error) {
	chatJID = strings.TrimSpace(chatJID)
	if chatJID == "" {
		return MessageInfo{}, fmt.Errorf("chat JID is required")
	}
	row, err := d.q.GetNextMessageInfo(storeCtx(), storedb.GetNextMessageInfoParams{ChatJid: chatJID, MsgID: msgID})
	if err != nil {
		return MessageInfo{}, err
	}
	return messageInfoFromRow(storedb.GetOldestMessageInfoRow(row)), nil
}

func (d *DB) MessageContext(chatJID, msgID string, before, after int) ([]Message, error) {
	if before < 0 {
		before = 0
	}
	if after < 0 {
		after = 0
	}
	target, err := d.GetMessage(chatJID, msgID)
	if err != nil {
		return nil, err
	}

	beforeRows, err := d.q.MessageContextBefore(storeCtx(), storedb.MessageContextBeforeParams{
		ChatJid: chatJID,
		Ts:      unix(target.Timestamp),
		Ts_2:    unix(target.Timestamp),
		Rowid:   target.rowID,
		Limit:   int64(before),
	})
	if err != nil {
		return nil, err
	}

	afterRows, err := d.q.MessageContextAfter(storeCtx(), storedb.MessageContextAfterParams{
		ChatJid: chatJID,
		Ts:      unix(target.Timestamp),
		Ts_2:    unix(target.Timestamp),
		Rowid:   target.rowID,
		Limit:   int64(after),
	})
	if err != nil {
		return nil, err
	}
	beforeMessages := make([]Message, 0, len(beforeRows))
	for _, row := range beforeRows {
		beforeMessages = append(beforeMessages, messageFromGetRow(storedb.GetMessageRow(row)))
	}
	afterMessages := make([]Message, 0, len(afterRows))
	for _, row := range afterRows {
		afterMessages = append(afterMessages, messageFromGetRow(storedb.GetMessageRow(row)))
	}

	// Reverse before rows back to chronological order.
	for i, j := 0, len(beforeMessages)-1; i < j; i, j = i+1, j-1 {
		beforeMessages[i], beforeMessages[j] = beforeMessages[j], beforeMessages[i]
	}

	out := make([]Message, 0, len(beforeMessages)+1+len(afterMessages))
	out = append(out, beforeMessages...)
	out = append(out, target)
	out = append(out, afterMessages...)
	if err := attachMessageMetadata(d.readQuery(), out); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) scanMessages(query string, args ...any) ([]Message, error) {
	return scanMessagesFrom(d.readQuery(), false, query, args...)
}

func scanMessagesFrom(db queryRows, ranked bool, query string, args ...any) ([]Message, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var ts int64
		var fromMe int
		var forwarded int
		var forwardingScore int64
		var downloadedAt int64
		var starred int
		var starredAt int64
		var revoked int
		var deletedForMe int
		var deletedAt int64
		var deletionReason string
		var payloadPurgedAt int64
		var buttonsJSON string
		var edited int
		dest := []any{&m.rowID, &m.ChatJID, &m.ChatName, &m.MsgID, &m.SenderJID, &m.SenderName, &ts, &fromMe, &m.Text, &m.DisplayText, &m.QuotedMsgID, &m.QuotedSenderJID, &forwarded, &forwardingScore, &m.ReactionToID, &m.ReactionEmoji, &m.MediaType, &m.MediaCaption, &m.Filename, &m.MimeType, &m.DirectPath, &m.LocalPath, &downloadedAt, &starred, &starredAt, &revoked, &deletedForMe, &deletedAt, &deletionReason, &payloadPurgedAt, &edited, &buttonsJSON, &m.DeliveredTo, &m.ReadBy, &m.Snippet}
		if ranked {
			dest = append(dest, &m.rank)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		m.Timestamp = fromUnix(ts)
		m.FromMe = fromMe != 0
		m.IsForwarded = forwarded != 0
		m.ForwardingScore = uint32(forwardingScore)
		m.DownloadedAt = fromUnix(downloadedAt)
		m.Starred = starred != 0
		m.StarredAt = fromUnix(starredAt)
		m.Revoked = revoked != 0
		m.DeletedForMe = deletedForMe != 0
		m.DeletedAt = timePointerFromUnix(deletedAt)
		m.DeletionReason = deletionReason
		m.PayloadPurgedAt = timePointerFromUnix(payloadPurgedAt)
		m.Edited = edited != 0
		if buttonsJSON != "" {
			_ = json.Unmarshal([]byte(buttonsJSON), &m.Buttons)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := attachMessageMetadata(db, out); err != nil {
		return nil, err
	}
	return out, nil
}

// The three SQLc queries have identical result columns. Explicit row
// conversions make a change to any one of those shapes a compile error.
func messageFromGetRow(row storedb.GetMessageRow) Message {
	m := Message{
		rowID:           row.Rowid,
		ChatJID:         row.ChatJid,
		ChatName:        row.Name,
		MsgID:           row.MsgID,
		SenderJID:       row.SenderJid,
		SenderName:      row.SenderName,
		Timestamp:       fromUnix(row.Ts),
		FromMe:          row.FromMe != 0,
		Text:            row.Text,
		DisplayText:     row.DisplayText,
		QuotedMsgID:     row.QuotedMsgID,
		QuotedSenderJID: row.QuotedSenderJid,
		IsForwarded:     row.IsForwarded != 0,
		ForwardingScore: uint32(row.ForwardingScore),
		ReactionToID:    row.ReactionToID,
		ReactionEmoji:   row.ReactionEmoji,
		MediaType:       row.MediaType,
		MediaCaption:    row.MediaCaption,
		Filename:        row.Filename,
		MimeType:        row.MimeType,
		DirectPath:      row.DirectPath,
		LocalPath:       row.LocalPath,
		DownloadedAt:    fromUnix(row.DownloadedAt),
		Starred:         row.Column24 != 0,
		StarredAt:       fromUnix(row.StarredAt),
		Revoked:         row.Revoked != 0,
		DeletedForMe:    row.DeletedForMe != 0,
		DeletedAt:       timePointerFromUnix(row.DeletedAt),
		DeletionReason:  row.DeletionReason,
		PayloadPurgedAt: timePointerFromUnix(row.PayloadPurgedAt),
		Edited:          row.Edited != 0,
		Snippet:         row.Column33,
	}
	if row.Buttons != "" {
		_ = json.Unmarshal([]byte(row.Buttons), &m.Buttons)
	}
	return m
}

func timePointerFromUnix(value int64) *time.Time {
	if value <= 0 {
		return nil
	}
	t := fromUnix(value)
	return &t
}

func messageInfoFromRow(row storedb.GetOldestMessageInfoRow) MessageInfo {
	return MessageInfo{
		ChatJID:    row.ChatJid,
		MsgID:      row.MsgID,
		Timestamp:  fromUnix(row.Ts),
		FromMe:     row.FromMe != 0,
		SenderJID:  row.SenderJid,
		SenderName: row.SenderName,
	}
}
