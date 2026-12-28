package store

import "encoding/json"

func migrateSentByAI(d *DB) error {
	if exists, err := d.tableExists("messages"); err != nil || !exists {
		return err
	}
	if err := d.addMissingColumns("messages", schemaColumn{"sent_by_ai", `ALTER TABLE messages ADD COLUMN sent_by_ai TEXT`}); err != nil {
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
	return tx.Commit()
}

func attachSentByAI(db queryRows, messages []Message) error {
	if len(messages) == 0 {
		return nil
	}
	// A read-only open cannot add the column to an older store.
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('messages') WHERE name='sent_by_ai')`).Scan(&exists); err != nil || !exists {
		return err
	}
	ids := make([]int64, len(messages))
	for i := range messages {
		ids[i] = messages[i].rowID
	}
	// One parameter keeps large pages under SQLite's statement length limit.
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := db.Query(`SELECT rowid,sent_by_ai FROM messages
		WHERE sent_by_ai IS NOT NULL AND rowid IN (SELECT value FROM json_each(?))`, string(list))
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
