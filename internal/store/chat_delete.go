package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ChatDeleteRange is what the store holds of a chat that is to be deleted
// through a time, read in one snapshot across the chat's JIDs.
type ChatDeleteRange struct {
	// Known is whether the store has a chat row under any of them.
	Known bool
	// Last is the newest message at or before the time, which the delete names
	// as its last message; nil when there is none. Reactions are left out, and
	// so are messages deleted for this account, which the phone no longer has,
	// and rows that carry the time of an edit or a deletion instead of their own.
	Last *MessageInfo
	// Newer counts the messages that came or were edited later than the time;
	// NewestAt is the latest of those times. Reactions and deleted messages are
	// left out, as there is nothing to read. A row without readable content
	// counts: it can be a message of a kind this version does not know.
	Newer    int
	NewestAt time.Time
}

// ChatDeleteRange reads the chat stored under jids (the same chat's phone and
// LID forms) for a delete through the given time. Store times are whole
// seconds, so a message stamped in through's second is at or before it.
func (d *DB) ChatDeleteRange(jids []string, through time.Time) (ChatDeleteRange, error) {
	if len(jids) == 0 {
		return ChatDeleteRange{}, fmt.Errorf("chat JID is required")
	}
	if through.IsZero() {
		return ChatDeleteRange{}, fmt.Errorf("through time is required")
	}
	cut := through.UTC().Unix()
	in := "(" + strings.TrimSuffix(strings.Repeat("?,", len(jids)), ",") + ")"
	args := make([]any, len(jids))
	for i, jid := range jids {
		args[i] = jid
	}

	tx, err := d.sql.BeginTx(storeCtx(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ChatDeleteRange{}, err
	}
	defer tx.Rollback()

	var r ChatDeleteRange
	// A message's chat row comes first (foreign key), so the rows say it all.
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM chats WHERE jid IN "+in+")", args...).Scan(&r.Known); err != nil {
		return ChatDeleteRange{}, fmt.Errorf("look up chat: %w", err)
	}
	if !r.Known {
		return r, tx.Commit()
	}

	var last MessageInfo
	var ts int64
	var fromMe int
	// Before v0.30.0 a row stored from an edit alone was not marked as awaiting
	// its original, but its two times are equal. So are those of an original
	// edited within its own second: the text that the edit replaced proves it.
	err = tx.QueryRow(
		"SELECT chat_jid, msg_id, ts, from_me, COALESCE(sender_jid,''), COALESCE(sender_name,'') FROM messages WHERE chat_jid IN "+in+
			" AND COALESCE(reaction_to_id,'') = '' AND COALESCE(reaction_emoji,'') = ''"+
			" AND deleted_for_me = 0 AND "+hasOriginalTimestamp+" AND (edited = 0 OR edited_ts > ts OR EXISTS("+
			"SELECT 1 FROM message_edit_history h WHERE h.chat_jid = messages.chat_jid AND h.msg_id = messages.msg_id)) AND ts > 0 AND ts <= ? ORDER BY ts DESC, rowid DESC LIMIT 1",
		append(append([]any{}, args...), cut)...,
	).Scan(&last.ChatJID, &last.MsgID, &ts, &fromMe, &last.SenderJID, &last.SenderName)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return ChatDeleteRange{}, fmt.Errorf("find last message: %w", err)
	default:
		last.Timestamp = fromUnix(ts)
		last.FromMe = fromMe != 0
		r.Last = &last
	}

	var newest int64
	if err := tx.QueryRow(
		"SELECT COUNT(*), COALESCE(MAX(MAX(ts, edited_ts)),0) FROM messages WHERE chat_jid IN "+in+
			" AND COALESCE(reaction_to_id,'') = '' AND COALESCE(reaction_emoji,'') = ''"+
			" AND deleted_at IS NULL AND MAX(ts, edited_ts) > ?",
		append(append([]any{}, args...), cut)...,
	).Scan(&r.Newer, &newest); err != nil {
		return ChatDeleteRange{}, fmt.Errorf("count newer messages: %w", err)
	}
	r.NewestAt = fromUnix(newest)
	return r, tx.Commit()
}
