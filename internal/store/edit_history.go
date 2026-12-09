package store

import "database/sql"

type MessageRevision struct {
	ID           int64  `json:"revision"`
	VersionAt    int64  `json:"version_at"`
	ReplacedAt   int64  `json:"replaced_at"`
	Text         string `json:"text"`
	MediaCaption string `json:"media_caption"`
	Truncated    bool   `json:"truncated"`
}

func migrateEditHistory(d *DB) error {
	exists, err := d.tableExists("messages")
	if err != nil || !exists {
		return err
	}
	_, err = d.sql.Exec(`CREATE TABLE IF NOT EXISTS message_edit_history (
 id INTEGER PRIMARY KEY AUTOINCREMENT,chat_jid TEXT NOT NULL,msg_id TEXT NOT NULL,
 version_at INTEGER NOT NULL,replaced_at INTEGER NOT NULL,text TEXT NOT NULL,media_caption TEXT NOT NULL,truncated INTEGER NOT NULL);
 CREATE INDEX IF NOT EXISTS message_edit_history_key ON message_edit_history(chat_jid,msg_id,id);
 CREATE TRIGGER IF NOT EXISTS message_edit_history_capture AFTER UPDATE ON messages
 WHEN new.edited!=0 AND old.deleted_at IS NULL AND new.deleted_at IS NULL
 AND old.payload_purged_at IS NULL AND new.payload_purged_at IS NULL
 AND old.revoked=0 AND new.revoked=0 AND old.deleted_for_me=0 AND new.deleted_for_me=0
 AND (old.text IS NOT new.text OR old.media_caption IS NOT new.media_caption)
 AND (SELECT suppress FROM change_state WHERE id=1)=0
 BEGIN
 INSERT INTO message_edit_history(chat_jid,msg_id,version_at,replaced_at,text,media_caption,truncated)
 VALUES(old.chat_jid,old.msg_id,max(old.ts,old.content_ts,old.edited_ts),new.edited_ts,
 substr(COALESCE(old.text,''),1,16384),substr(COALESCE(old.media_caption,''),1,16384),
 length(COALESCE(old.text,''))>16384 OR length(COALESCE(old.media_caption,''))>16384);
 DELETE FROM message_edit_history WHERE chat_jid=old.chat_jid AND msg_id=old.msg_id AND id NOT IN
 (SELECT id FROM message_edit_history WHERE chat_jid=old.chat_jid AND msg_id=old.msg_id ORDER BY id DESC LIMIT 20);
 END;
 CREATE TRIGGER IF NOT EXISTS message_edit_history_delete AFTER DELETE ON messages BEGIN
 DELETE FROM message_edit_history WHERE chat_jid=old.chat_jid AND msg_id=old.msg_id; END;
 CREATE TRIGGER IF NOT EXISTS message_edit_history_purge AFTER UPDATE ON messages
 WHEN new.deleted_at IS NOT NULL OR new.payload_purged_at IS NOT NULL OR new.revoked!=0 OR new.deleted_for_me!=0
 BEGIN DELETE FROM message_edit_history WHERE chat_jid=new.chat_jid AND msg_id=new.msg_id; END;`)
	return err
}

func (d *DB) MessageEditHistory(chat, id string) ([]MessageRevision, error) {
	out := []MessageRevision{}
	var exists int
	if err := d.readQuery().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='message_edit_history'`).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return out, nil
	}
	rows, err := d.readQuery().Query(`SELECT id,version_at,replaced_at,text,media_caption,truncated FROM message_edit_history
 WHERE chat_jid=? AND msg_id=? ORDER BY id DESC LIMIT 20`, chat, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r MessageRevision
		if err := rows.Scan(&r.ID, &r.VersionAt, &r.ReplacedAt, &r.Text, &r.MediaCaption, &r.Truncated); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func migrateEditHistoryIdentity(tx *sql.Tx, lid, pn string) error {
	if _, err := tx.Exec(`DELETE FROM message_edit_history WHERE chat_jid IN (?,?) AND
 (EXISTS(SELECT 1 FROM message_payload_purges p WHERE p.chat_jid IN (?,?) AND p.msg_id=message_edit_history.msg_id)
 OR EXISTS(SELECT 1 FROM messages m WHERE m.chat_jid IN (?,?) AND m.msg_id=message_edit_history.msg_id AND (m.deleted_at IS NOT NULL OR m.payload_purged_at IS NOT NULL OR m.revoked!=0 OR m.deleted_for_me!=0)))`, lid, pn, lid, pn, lid, pn); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE message_edit_history SET chat_jid=? WHERE chat_jid=?`, pn, lid); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM message_edit_history WHERE id IN
 (SELECT id FROM (SELECT id,row_number() OVER(PARTITION BY msg_id ORDER BY id DESC) AS n
 FROM message_edit_history WHERE chat_jid=?) WHERE n>20)`, pn)
	return err
}
