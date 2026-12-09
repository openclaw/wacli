package store

import (
	"database/sql"
	"fmt"
	"strings"
)

func migrateMemberLabels(d *DB) error {
	if _, err := d.sql.Exec(`CREATE TABLE IF NOT EXISTS group_member_labels (
 group_jid TEXT NOT NULL, user_jid TEXT NOT NULL, label TEXT NOT NULL, label_timestamp INTEGER NOT NULL,
 PRIMARY KEY(group_jid,user_jid))`); err != nil {
		return err
	}
	for _, table := range []string{"groups", "chats"} {
		exists, err := d.tableExists(table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if _, err := d.sql.Exec(fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS group_member_labels_%s_delete AFTER DELETE ON %s BEGIN
 DELETE FROM group_member_labels WHERE group_jid=old.jid; END`, table, table)); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) UpsertMemberLabel(group, user, label string, timestamp int64) error {
	if !strings.HasSuffix(group, "@g.us") || user == "" || timestamp <= 0 {
		return fmt.Errorf("group, participant and positive label timestamp are required")
	}
	_, err := d.sql.Exec(`INSERT INTO group_member_labels VALUES(?,?,?,?) ON CONFLICT(group_jid,user_jid)
 DO UPDATE SET label=excluded.label,label_timestamp=excluded.label_timestamp
 WHERE excluded.label_timestamp>group_member_labels.label_timestamp`, group, user, label, timestamp)
	return err
}

func (d *DB) attachMemberLabels(group string, participants []GroupParticipant) error {
	exists, err := d.tableExists("group_member_labels")
	if err != nil || !exists {
		return err
	}
	rows, err := d.sql.Query(`SELECT user_jid,label,label_timestamp FROM group_member_labels WHERE group_jid=?`, group)
	if err != nil {
		return err
	}
	defer rows.Close()
	type label struct {
		text      string
		timestamp int64
	}
	labels := make(map[string]label)
	for rows.Next() {
		var user string
		var l label
		if err := rows.Scan(&user, &l.text, &l.timestamp); err != nil {
			return err
		}
		labels[user] = l
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range participants {
		if l, ok := labels[participants[i].UserJID]; ok {
			participants[i].Label = &l.text
			participants[i].LabelUpdatedAt = &l.timestamp
		}
	}
	return nil
}

func migrateMemberLabelIdentity(tx *sql.Tx, lid, pn string) error {
	_, err := tx.Exec(`INSERT INTO group_member_labels(group_jid,user_jid,label,label_timestamp)
 SELECT group_jid,?,label,label_timestamp FROM group_member_labels WHERE user_jid=?
 ON CONFLICT(group_jid,user_jid) DO UPDATE SET label=excluded.label,label_timestamp=excluded.label_timestamp
 WHERE excluded.label_timestamp>group_member_labels.label_timestamp`, pn, lid)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM group_member_labels WHERE user_jid=?`, lid)
	return err
}
