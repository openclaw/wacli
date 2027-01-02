package store

import "encoding/json"

func migrateSentByAI(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	if err := d.addMissingColumns("messages", schemaColumn{"sent_by_ai", `ALTER TABLE messages ADD COLUMN sent_by_ai TEXT`}); err != nil {
		return err
	}
	if err := d.addMissingColumns("scheduled_messages", schemaColumn{"sent_by_ai", `ALTER TABLE scheduled_messages ADD COLUMN sent_by_ai TEXT`}); err != nil {
		return err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := createMessageChangeTriggers(tx); err != nil {
		return err
	}
	// Older writers purge, move and retire rows with their own column lists.
	if _, err := tx.Exec(`CREATE TRIGGER IF NOT EXISTS sent_by_ai_purge AFTER UPDATE OF payload_purged_at ON messages
		WHEN new.payload_purged_at IS NOT NULL AND new.sent_by_ai IS NOT NULL
		BEGIN UPDATE messages SET sent_by_ai=NULL WHERE rowid=new.rowid; END;
	CREATE TRIGGER IF NOT EXISTS sent_by_ai_identity_move AFTER DELETE ON messages
		WHEN old.sent_by_ai IS NOT NULL AND old.payload_purged_at IS NULL AND (SELECT suppress FROM change_state WHERE id=1)!=0
		BEGIN UPDATE messages SET sent_by_ai=old.sent_by_ai
			WHERE msg_id=old.msg_id AND sent_by_ai IS NULL AND payload_purged_at IS NULL
			AND chat_jid=(SELECT new_chat_jid FROM message_changes WHERE operation='identity_move'
				AND chat_jid=old.chat_jid ORDER BY sequence DESC LIMIT 1); END;
	CREATE TRIGGER IF NOT EXISTS sent_by_ai_scheduled_retire AFTER UPDATE OF envelope ON scheduled_messages
		WHEN old.envelope IS NOT NULL AND new.envelope IS NULL AND new.sent_by_ai IS NOT NULL
		BEGIN UPDATE messages SET sent_by_ai=new.sent_by_ai
			WHERE new.state='released' AND chat_jid=new.chat_jid AND msg_id=new.msg_id AND sender_jid=new.sender_jid
			AND from_me=0 AND sent_by_ai IS NULL AND payload_purged_at IS NULL;
		UPDATE scheduled_messages SET sent_by_ai=NULL WHERE rowid=new.rowid; END;
	CREATE TRIGGER IF NOT EXISTS sent_by_ai_scheduled_alias AFTER DELETE ON scheduled_messages
		WHEN old.sent_by_ai IS NOT NULL AND old.envelope IS NOT NULL
		BEGIN UPDATE scheduled_messages SET sent_by_ai=old.sent_by_ai
			WHERE key_id=old.key_id AND msg_id=old.msg_id AND envelope=old.envelope AND sent_by_ai IS NULL; END;`); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) MarkSentByAI(chat, id, mark string) error {
	_, err := d.sql.Exec(`UPDATE messages SET sent_by_ai=? WHERE chat_jid=? AND msg_id=? AND sent_by_ai IS NULL AND payload_purged_at IS NULL`, mark, chat, id)
	return err
}

func attachSentByAI(db queryRows, messages []Message) error {
	if len(messages) == 0 {
		return nil
	}
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('messages') WHERE name='sent_by_ai')`).Scan(&exists); err != nil || !exists {
		return err
	}
	ids := make([]int64, len(messages))
	for i := range messages {
		ids[i] = messages[i].rowID
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := db.Query(`SELECT rowid,sent_by_ai FROM messages
		WHERE sent_by_ai IS NOT NULL AND payload_purged_at IS NULL AND rowid IN (SELECT value FROM json_each(?))`, string(list))
	if err != nil {
		return err
	}
	defer rows.Close()
	marks := make(map[int64]string)
	for rows.Next() {
		var id int64
		var mark string
		if err := rows.Scan(&id, &mark); err != nil {
			return err
		}
		marks[id] = mark
	}
	for i := range messages {
		messages[i].SentByAI = marks[messages[i].rowID]
	}
	return rows.Err()
}
