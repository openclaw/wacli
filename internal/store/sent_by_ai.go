package store

import "database/sql"

func migrateSentByAI(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	// New stores get the column from the core schema, before the change
	// journal lists the columns it watches. Upgraded ones need their own trigger.
	if exists, err := d.tableHasColumn("messages", "sent_by_ai"); err != nil || exists {
		return err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`ALTER TABLE messages ADD COLUMN sent_by_ai TEXT;
		CREATE TRIGGER messages_sent_by_ai AFTER UPDATE OF sent_by_ai ON messages
		WHEN old.sent_by_ai IS NOT new.sent_by_ai AND new.deleted_at IS NULL BEGIN
			UPDATE retrieval_state SET revision=revision+1 WHERE id=1;
			INSERT INTO message_changes(recorded_at,operation,chat_jid,msg_id,message_ts)
			SELECT CAST(strftime('%s','now') AS INTEGER),'upsert',new.chat_jid,new.msg_id,new.ts
			WHERE (SELECT suppress FROM change_state WHERE id=1)=0;
		END;`); err != nil {
		return err
	}
	return tx.Commit()
}

// A read-only open cannot add the column to an older store.
func attachSentByAI(db queryRows, messages []Message) error {
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('messages') WHERE name='sent_by_ai')`).Scan(&exists); err != nil || !exists {
		return err
	}
	for i := range messages {
		err := db.QueryRow(`SELECT COALESCE(sent_by_ai,'') FROM messages WHERE rowid=?`, messages[i].rowID).Scan(&messages[i].SentByAI)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	return nil
}
