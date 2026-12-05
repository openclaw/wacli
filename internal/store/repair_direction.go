package store

import (
	"fmt"
	"strings"
)

// MisattributedGroupMessage is a group message another member sent that an
// older parser stored as outgoing. A member's own revoke or edit carries a
// sender-relative key with fromMe=true, and that flag was copied onto the
// original row (openclaw/wacli#558).
type MisattributedGroupMessage struct {
	ChatJID   string `json:"chat_jid"`
	MsgID     string `json:"msg_id"`
	SenderJID string `json:"sender_jid"`
	Revoked   bool   `json:"revoked"`
	Edited    bool   `json:"edited"`
}

// FindMisattributedGroupMessages lists group rows marked from_me whose sender
// is a person other than the account owner, limited to rows a revoke or edit
// touched, the two mutations known to flip direction. ownJIDs holds every
// identity of the owner (phone and LID); a row from any of them is left alone.
func (d *DB) FindMisattributedGroupMessages(ownJIDs []string) ([]MisattributedGroupMessage, error) {
	own := map[string]bool{}
	for _, raw := range ownJIDs {
		if user := jidUser(raw); user != "" {
			own[user] = true
		}
	}
	if len(own) == 0 {
		return nil, fmt.Errorf("the account's own JID is unknown; run `wacli auth` first")
	}
	rows, err := d.sql.Query(`SELECT chat_jid, msg_id, sender_jid, revoked, edited
		FROM messages
		WHERE chat_jid LIKE '%@g.us' AND from_me != 0 AND (revoked != 0 OR edited != 0)
		  AND (sender_jid LIKE '%@s.whatsapp.net' OR sender_jid LIKE '%@lid')
		ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MisattributedGroupMessage
	for rows.Next() {
		var m MisattributedGroupMessage
		if err := rows.Scan(&m.ChatJID, &m.MsgID, &m.SenderJID, &m.Revoked, &m.Edited); err != nil {
			return nil, err
		}
		if user := jidUser(m.SenderJID); user == "" || own[user] {
			continue
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RepairMisattributedGroupMessages marks the given rows incoming again, in one
// transaction. Only from_me changes; text, media and mutation state stay.
func (d *DB) RepairMisattributedGroupMessages(found []MisattributedGroupMessage) (int, error) {
	if len(found) == 0 {
		return 0, nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, m := range found {
		res, err := tx.Exec(`UPDATE messages SET from_me = 0
			WHERE chat_jid = ? AND msg_id = ? AND sender_jid = ? AND from_me != 0`,
			m.ChatJID, m.MsgID, m.SenderJID)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return 0, fmt.Errorf("repair %s in %s: row changed since it was found", m.MsgID, m.ChatJID)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(found), nil
}

// jidUser returns the user part of a JID without its device suffix, so
// "123:4@s.whatsapp.net" and "123@s.whatsapp.net" compare equal.
func jidUser(jid string) string {
	user, _, ok := strings.Cut(strings.TrimSpace(jid), "@")
	if !ok {
		return ""
	}
	user, _, _ = strings.Cut(user, ":")
	return user
}
