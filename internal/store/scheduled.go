package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"
)

func migrateScheduledMessages(d *DB) error {
	_, err := d.sql.Exec(`CREATE TABLE IF NOT EXISTS scheduled_messages (
		chat_jid TEXT NOT NULL, sender_jid TEXT NOT NULL, key_id TEXT NOT NULL,
		msg_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL DEFAULT 0,
		push_name TEXT NOT NULL DEFAULT '', envelope BLOB, reveal_key BLOB,
		scheduled_at INTEGER NOT NULL DEFAULT 0, history INTEGER NOT NULL DEFAULT 0,
		envelope_at INTEGER, key_at INTEGER, cipher_hash BLOB, cancel_event TEXT, state TEXT NOT NULL DEFAULT 'pending',
		PRIMARY KEY(chat_jid,sender_jid,key_id)
	);
	CREATE INDEX IF NOT EXISTS scheduled_by_message ON scheduled_messages(chat_jid,msg_id,sender_jid);
	CREATE INDEX IF NOT EXISTS scheduled_envelopes ON scheduled_messages(key_id) WHERE envelope IS NOT NULL;
	CREATE INDEX IF NOT EXISTS scheduled_keys ON scheduled_messages(key_id) WHERE reveal_key IS NOT NULL;`)
	return err
}

// ScheduledPart carries either an encrypted envelope or the server's release.
type ScheduledPart struct {
	History                                            bool
	Chat, Sender, Alias, KeyID, ID, PushName, SentByAI string
	CreatedAt, ScheduledAt                             int64
	Envelope, RevealKey                                []byte
}

const retireScheduled = `UPDATE scheduled_messages SET envelope=NULL, reveal_key=NULL, push_name='', sent_by_ai=NULL, state=? `

// A phone mapping can first become available between the two deliveries.
// Move the parked identity before matching either a release or a cancellation.
func reconcileScheduled(tx *sql.Tx, p ScheduledPart) error {
	if p.Alias == "" {
		return nil
	}
	chat := p.Chat
	if p.Chat == p.Sender {
		chat = p.Alias
	}
	// The two direct-chat addresses can switch independently.
	const aliases = `chat_jid IN (?,?) AND sender_jid IN (?,?) AND NOT (chat_jid=? AND sender_jid=?)`
	// If both forms have a row, keep a terminal decision over any pending
	// payload. Otherwise combine the envelope and key without losing either.
	if _, err := tx.Exec(`INSERT INTO scheduled_messages
		(chat_jid,sender_jid,key_id,msg_id,created_at,push_name,sent_by_ai,envelope,reveal_key,scheduled_at,history,envelope_at,key_at,cipher_hash,cancel_event,state)
		SELECT ?,?,key_id,msg_id,created_at,push_name,sent_by_ai,envelope,reveal_key,scheduled_at,history,envelope_at,key_at,cipher_hash,cancel_event,state
		FROM scheduled_messages WHERE `+aliases+`
		ON CONFLICT(chat_jid,sender_jid,key_id) DO UPDATE SET
			msg_id=CASE WHEN excluded.msg_id='' THEN msg_id ELSE excluded.msg_id END,
			created_at=max(created_at,excluded.created_at),
			envelope_at=coalesce(envelope_at,excluded.envelope_at),
			key_at=coalesce(key_at,excluded.key_at),
			history=CASE WHEN excluded.envelope IS NULL THEN history WHEN envelope IS NULL THEN excluded.history
				ELSE min(history,excluded.history) END,
			push_name=CASE WHEN excluded.msg_id='' THEN push_name ELSE excluded.push_name END,
			sent_by_ai=CASE WHEN excluded.state='pending' AND envelope IS NOT NULL THEN sent_by_ai ELSE excluded.sent_by_ai END,
			envelope=CASE WHEN excluded.state='pending' THEN coalesce(envelope,excluded.envelope) ELSE excluded.envelope END,
			reveal_key=CASE WHEN excluded.state='pending' THEN coalesce(reveal_key,excluded.reveal_key) ELSE excluded.reveal_key END,
			scheduled_at=CASE WHEN reveal_key IS NULL THEN excluded.scheduled_at ELSE scheduled_at END,
			cipher_hash=coalesce(excluded.cipher_hash,cipher_hash),
			cancel_event=CASE WHEN excluded.created_at>=created_at THEN excluded.cancel_event ELSE cancel_event END,
			state=CASE WHEN excluded.state='pending' THEN state ELSE excluded.state END
		WHERE state='pending' OR (state='canceled' AND excluded.state='canceled')
			OR (excluded.state='released' AND excluded.envelope IS NULL)`, p.Chat, p.Sender, chat, p.Chat, p.Alias, p.Sender, p.Chat, p.Sender); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM scheduled_messages WHERE `+aliases, chat, p.Chat, p.Alias, p.Sender, p.Chat, p.Sender)
	return err
}

// A late delivery must not re-arm an obsolete schedule or undo a cancellation.
// Keep only identities and timing once a schedule is retired.
func (d *DB) StageScheduled(p ScheduledPart) (*ScheduledPart, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := reconcileScheduled(tx, p); err != nil {
		return nil, err
	}
	if p.Envelope != nil || p.RevealKey != nil {
		// Identity reconciliation can join the halves long after both were
		// received. The completing event decides history vs live effects.
		var envelopeAt, keyAt sql.NullInt64
		if p.Envelope != nil {
			envelopeAt = sql.NullInt64{Int64: time.Now().UnixNano(), Valid: true}
		}
		if p.RevealKey != nil {
			keyAt = sql.NullInt64{Int64: time.Now().UnixNano(), Valid: true}
		}
		if _, err := tx.Exec(`INSERT INTO scheduled_messages
		(chat_jid,sender_jid,key_id,msg_id,created_at,push_name,sent_by_ai,envelope,reveal_key,scheduled_at,history,envelope_at,key_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(chat_jid,sender_jid,key_id) DO UPDATE SET
			msg_id=CASE WHEN excluded.envelope IS NULL THEN msg_id ELSE excluded.msg_id END,
			created_at=max(created_at,excluded.created_at),
			envelope_at=coalesce(envelope_at,excluded.envelope_at),
			key_at=coalesce(key_at,excluded.key_at),
			history=CASE WHEN excluded.envelope IS NULL THEN history WHEN envelope IS NULL THEN excluded.history
				ELSE min(history,excluded.history) END,
			push_name=CASE WHEN excluded.envelope IS NULL THEN push_name ELSE excluded.push_name END,
			sent_by_ai=CASE WHEN excluded.envelope IS NULL THEN sent_by_ai ELSE coalesce(excluded.sent_by_ai,sent_by_ai) END,
			envelope=coalesce(excluded.envelope,envelope),
			reveal_key=coalesce(excluded.reveal_key,reveal_key),
			scheduled_at=CASE WHEN excluded.reveal_key IS NULL THEN scheduled_at ELSE excluded.scheduled_at END
		WHERE state='pending' AND (msg_id='' OR excluded.msg_id='' OR msg_id=excluded.msg_id)`,
			p.Chat, p.Sender, p.KeyID, p.ID, p.CreatedAt, p.PushName, nullString(p.SentByAI), p.Envelope, p.RevealKey, p.ScheduledAt, p.History, envelopeAt, keyAt); err != nil {
			return nil, err
		}
	}

	var retry bool
	err = tx.QueryRow(`SELECT msg_id,created_at,push_name,coalesce(sent_by_ai,''),envelope,reveal_key,scheduled_at,(history AND coalesce(envelope_at>=key_at,0)),state='released'
		FROM scheduled_messages WHERE chat_jid=? AND sender_jid=? AND key_id=? AND (state='pending' OR (state='released' AND envelope IS NOT NULL))`,
		p.Chat, p.Sender, p.KeyID).Scan(&p.ID, &p.CreatedAt, &p.PushName, &p.SentByAI, &p.Envelope, &p.RevealKey, &p.ScheduledAt, &p.History, &retry)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tx.Commit()
	}
	if err != nil {
		return nil, err
	}
	if p.ID == "" {
		return nil, tx.Commit()
	}

	if !retry {
		if err := discardUnfinished(tx, p, p.CreatedAt-1); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(retireScheduled+`WHERE chat_jid=? AND sender_jid=? AND msg_id=? AND key_id<>? AND created_at<? AND state='released' AND envelope IS NOT NULL`,
			"superseded", p.Chat, p.Sender, p.ID, p.KeyID, p.CreatedAt); err != nil {
			return nil, err
		}
	}
	// A revoke or purge can precede both the envelope and identity repair.
	aliasChat := p.Chat
	if p.Chat == p.Sender && p.Alias != "" {
		aliasChat = p.Alias
	}
	var blocked bool
	err = tx.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM scheduled_messages WHERE chat_jid=? AND sender_jid=? AND msg_id=? AND key_id<>?
		  AND (state='released' OR (state='canceled' AND key_id LIKE 'cancel:%' AND created_at>=?) OR created_at>?)
		UNION ALL SELECT 1 FROM messages WHERE chat_jid IN (?,?) AND msg_id=? AND
		  (deleted_at IS NOT NULL OR revoked<>0 OR deleted_for_me<>0 OR payload_purged_at IS NOT NULL
		   OR from_me<>0 OR (awaiting_original=0 AND
		     (edited<>0 OR (NOT ? AND (coalesce(display_text,'')<>'(message)' OR coalesce(text,'')<>'')))))
		UNION ALL SELECT 1 FROM message_payload_purges WHERE chat_jid IN (?,?) AND msg_id=?)`,
		p.Chat, p.Sender, p.ID, p.KeyID, p.CreatedAt, p.CreatedAt, p.Chat, aliasChat, p.ID, retry, p.Chat, aliasChat, p.ID).Scan(&blocked)
	if err != nil {
		return nil, err
	}
	// A replay can switch address forms before the session learns the
	// mapping. Suppress only the identical sealed packet, never join keys
	// across two unverified senders.
	if !blocked && !retry && p.Chat == p.Sender {
		digest := sha256.Sum256(p.Envelope)
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM scheduled_messages
			WHERE key_id=? AND msg_id=? AND cipher_hash=? AND chat_jid=sender_jid
			AND (chat_jid LIKE '%@lid')<>(? LIKE '%@lid') AND state='released' AND envelope IS NULL)`,
			p.KeyID, p.ID, digest[:], p.Chat).Scan(&blocked); err != nil {
			return nil, err
		}
	}
	if blocked {
		if _, err := tx.Exec(retireScheduled+`WHERE chat_jid=? AND sender_jid=? AND key_id=?`, "superseded", p.Chat, p.Sender, p.KeyID); err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	if _, err := tx.Exec(retireScheduled+`WHERE chat_jid=? AND sender_jid=? AND msg_id=? AND key_id<>? AND created_at<? AND state='pending'`,
		"superseded", p.Chat, p.Sender, p.ID, p.KeyID, p.CreatedAt); err != nil {
		return nil, err
	}
	if len(p.RevealKey) == 0 {
		return nil, tx.Commit()
	}
	return &p, tx.Commit()
}

// The release decision, message and unread transition commit together.
// Keep both parts until secondary writes (e.g. locations and polls) finish.
func commitScheduledRelease(tx *sql.Tx, p ScheduledPart) error {
	if _, err := tx.Exec(retireScheduled+`WHERE chat_jid=? AND sender_jid=? AND msg_id=? AND key_id<>? AND state='pending'`,
		"superseded", p.Chat, p.Sender, p.ID, p.KeyID); err != nil {
		return err
	}
	digest := sha256.Sum256(p.Envelope)
	result, err := tx.Exec(`UPDATE scheduled_messages SET state='released',cipher_hash=? WHERE chat_jid=? AND sender_jid=? AND key_id=?
		AND msg_id=? AND state IN ('pending','released') AND envelope IS NOT NULL AND reveal_key IS NOT NULL`,
		digest[:], p.Chat, p.Sender, p.KeyID, p.ID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("scheduled message is no longer pending")
	}
	return nil
}

func (d *DB) FinishScheduled(p ScheduledPart) error {
	_, err := d.sql.Exec(retireScheduled+`WHERE chat_jid=? AND sender_jid=? AND key_id=? AND state='released'`,
		"released", p.Chat, p.Sender, p.KeyID)
	return err
}

func discardUnfinished(tx *sql.Tx, p ScheduledPart, through int64) error {
	chat, sender, id := p.Chat, p.Sender, p.ID
	// Only roll back this revision's unfinished insert. A completed
	// release, later edit or independent deletion is never undone.
	aliasChat := chat
	if p.Alias != "" && chat == sender {
		aliasChat = p.Alias
	}
	var counted bool
	var originalChat string
	err := tx.QueryRow(`DELETE FROM messages
			WHERE chat_jid IN (?,?) AND msg_id=? AND sender_jid IN (?,?) AND from_me=0 AND edited=0
			AND revoked=0 AND deleted_for_me=0 AND deleted_at IS NULL AND payload_purged_at IS NULL
			AND EXISTS (SELECT 1 FROM scheduled_messages s WHERE s.chat_jid=?
				AND s.sender_jid=? AND s.msg_id=messages.msg_id AND s.scheduled_at=messages.ts
				AND s.created_at<=? AND s.state='released' AND s.envelope IS NOT NULL)
			RETURNING chat_jid,counted_live`, chat, aliasChat, id, sender, p.Alias, chat, sender, through).Scan(&originalChat, &counted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if counted {
		if _, err := tx.Exec(`UPDATE chats SET unread_count=unread_count-1, unread=unread_count>1 WHERE jid=? AND unread_count>0`, originalChat); err != nil {
			return err
		}
	}
	return nil
}

// An unschedule can arrive before the original, when its reveal ID isn't known.
func (d *DB) CancelScheduled(p ScheduledPart, unschedule bool) (bool, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := reconcileScheduled(tx, p); err != nil {
		return false, err
	}
	chat, sender, id := p.Chat, p.Sender, p.ID
	if unschedule {
		// Replaying a cancellation must not cancel a different key that
		// was scheduled later in the same second.
		var replay bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM scheduled_messages
			WHERE chat_jid=? AND sender_jid=? AND msg_id=? AND state='canceled' AND cancel_event=? AND created_at=?)`,
			chat, sender, id, p.KeyID, p.CreatedAt).Scan(&replay); err != nil {
			return false, err
		}
		if replay {
			return true, tx.Commit()
		}
		if err := discardUnfinished(tx, p, p.CreatedAt); err != nil {
			return false, err
		}
	}
	result, err := tx.Exec(retireScheduled+`, created_at=?,cancel_event=? WHERE chat_jid=? AND sender_jid=? AND msg_id=? AND created_at<=? AND (state='pending' OR (state='canceled' AND NOT ?) OR (state='released' AND envelope IS NOT NULL))`,
		"canceled", p.CreatedAt, p.KeyID, chat, sender, id, p.CreatedAt, unschedule)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if unschedule && n == 0 {
		if _, err := tx.Exec(`INSERT INTO scheduled_messages(chat_jid,sender_jid,key_id,msg_id,state,created_at,cancel_event)
			VALUES(?,?,?,?,'canceled',?,?) ON CONFLICT(chat_jid,sender_jid,key_id) DO UPDATE SET
			created_at=excluded.created_at,cancel_event=excluded.cancel_event WHERE excluded.created_at>created_at`, chat, sender, "cancel:"+id, id, p.CreatedAt, p.KeyID); err != nil {
			return false, err
		}
	}
	// A revoke of a visible message always uses normal tombstone handling.
	var visible bool
	if n > 0 && !unschedule {
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM messages WHERE chat_jid=? AND msg_id=? AND revoked=0)`, chat, id).Scan(&visible); err != nil {
			return false, err
		}
	}
	return unschedule || (n > 0 && !visible), tx.Commit()
}

// ScheduledPairs returns identities only. The app must verify both aliases
// against the session's current mapping before attempting to release a pair.
func (d *DB) ScheduledPairs() ([]ScheduledPart, error) {
	rows, err := d.sql.Query(`SELECT DISTINCT e.chat_jid,e.sender_jid,e.key_id FROM scheduled_messages e
		WHERE e.envelope IS NOT NULL AND EXISTS (SELECT 1 FROM scheduled_messages k
			WHERE k.key_id=e.key_id AND k.reveal_key IS NOT NULL)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pairs []ScheduledPart
	for rows.Next() {
		var p ScheduledPart
		if err := rows.Scan(&p.Chat, &p.Sender, &p.KeyID); err != nil {
			return nil, err
		}
		pairs = append(pairs, p)
	}
	return pairs, rows.Err()
}
