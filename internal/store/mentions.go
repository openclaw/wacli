package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

func migrateMentions(d *DB) error {
	exists, err := d.tableExists("messages")
	if err != nil || !exists {
		return err
	}
	_, err = d.sql.Exec(`CREATE TABLE IF NOT EXISTS message_mentions (
 chat_jid TEXT NOT NULL,msg_id TEXT NOT NULL,jids TEXT NOT NULL,PRIMARY KEY(chat_jid,msg_id));
 CREATE TRIGGER IF NOT EXISTS message_mentions_delete AFTER DELETE ON messages BEGIN
 DELETE FROM message_mentions WHERE chat_jid=old.chat_jid AND msg_id=old.msg_id; END;
 CREATE TRIGGER IF NOT EXISTS message_mentions_clear AFTER UPDATE ON messages
 WHEN new.deleted_at IS NOT NULL OR new.payload_purged_at IS NOT NULL OR new.revoked!=0 OR new.deleted_for_me!=0
 OR old.text IS NOT new.text OR old.media_caption IS NOT new.media_caption OR old.display_text IS NOT new.display_text
 BEGIN DELETE FROM message_mentions WHERE chat_jid=new.chat_jid AND msg_id=new.msg_id; END;`)
	if err != nil {
		return err
	}
	for _, operation := range []string{"INSERT", "UPDATE", "DELETE"} {
		if _, err = d.sql.Exec(fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS message_mentions_revision_%s AFTER %s ON message_mentions BEGIN UPDATE retrieval_state SET revision=revision+1 WHERE id=1; END;`, operation, operation)); err != nil {
			return err
		}
	}
	return nil
}

func storeMessageMentions(tx *sql.Tx, p UpsertMessageParams) error {
	if p.MentionedJIDs == nil {
		if !p.Edited {
			return nil
		}
		_, err := tx.Exec(`DELETE FROM message_mentions WHERE chat_jid=? AND msg_id=? AND EXISTS
  (SELECT 1 FROM messages WHERE chat_jid=? AND msg_id=? AND max(ts,content_ts,edited_ts)<=? AND edited!=0 AND COALESCE(text,'')=? AND COALESCE(media_caption,'')=? AND COALESCE(display_text,'')=?)`, p.ChatJID, p.MsgID, p.ChatJID, p.MsgID, p.Timestamp.Unix(), p.Text, p.MediaCaption, strings.TrimSpace(p.DisplayText))
		return err
	}
	data, err := json.Marshal(p.MentionedJIDs)
	if err != nil {
		return err
	}
	// Only the content version accepted by the message upsert can carry metadata.
	_, err = tx.Exec(`INSERT INTO message_mentions SELECT chat_jid,msg_id,? FROM messages
 WHERE chat_jid=? AND msg_id=? AND deleted_at IS NULL AND payload_purged_at IS NULL AND revoked=0 AND deleted_for_me=0
 AND max(ts,content_ts,edited_ts)<=? AND (edited=0 OR ?=1)
 AND COALESCE(text,'')=? AND COALESCE(media_caption,'')=? AND COALESCE(display_text,'')=?
 ON CONFLICT(chat_jid,msg_id) DO UPDATE SET jids=excluded.jids`, string(data), p.ChatJID, p.MsgID, p.Timestamp.Unix(), boolToInt(p.Edited), p.Text, p.MediaCaption, strings.TrimSpace(p.DisplayText))
	return err
}

func attachMessageMentions(db queryRows, messages []Message) error {
	if len(messages) == 0 {
		return nil
	}
	var exists int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='message_mentions'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return nil
	}
	for i := range messages {
		var data string
		err := db.QueryRow(`SELECT jids FROM message_mentions WHERE chat_jid=? AND msg_id=?`, messages[i].ChatJID, messages[i].MsgID).Scan(&data)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(data), &messages[i].MentionedJIDs); err != nil {
			return err
		}
	}
	return nil
}

// Select the source before merging: equal bodies can still represent different edits.
func selectedLIDMentionVersions(tx *sql.Tx, lid, pn string) ([]string, error) {
	rows, err := tx.Query(`SELECT lm.msg_id FROM messages lm LEFT JOIN messages pm ON pm.chat_jid=? AND pm.msg_id=lm.msg_id
 WHERE lm.chat_jid=? AND (pm.msg_id IS NULL OR (lm.edited!=0 AND (pm.edited=0 OR lm.edited_ts>pm.edited_ts)))`, pn, lid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func migrateMentionIdentity(tx *sql.Tx, lid, pn string, selected []string) error {
	for _, id := range selected {
		if _, err := tx.Exec(`DELETE FROM message_mentions WHERE chat_jid=? AND msg_id=?`, pn, id); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO message_mentions SELECT ?,mm.msg_id,mm.jids FROM message_mentions mm
 JOIN messages lm ON lm.chat_jid=mm.chat_jid AND lm.msg_id=mm.msg_id
 JOIN messages pm ON pm.chat_jid=? AND pm.msg_id=mm.msg_id
 WHERE mm.chat_jid=? AND mm.msg_id=? AND pm.deleted_at IS NULL AND pm.payload_purged_at IS NULL AND pm.revoked=0 AND pm.deleted_for_me=0
 AND pm.text IS lm.text AND pm.media_caption IS lm.media_caption AND pm.display_text IS lm.display_text`, pn, pn, lid, id)
		if err != nil {
			return err
		}
	}
	_, err := tx.Exec(`DELETE FROM message_mentions WHERE chat_jid=?`, lid)
	return err
}
