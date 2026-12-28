package store

import (
	"database/sql"
	"strconv"
	"strings"
)

func migrateHDParents(d *DB) error {
	exists, err := d.tableExists("messages")
	if err != nil || !exists {
		return err
	}
	// The parent need not be present yet. Only the child owns this link.
	_, err = d.sql.Exec(`CREATE TABLE IF NOT EXISTS hd_media_parents (
 message_rowid INTEGER PRIMARY KEY, parent_id TEXT NOT NULL, association_type TEXT NOT NULL);
 CREATE TRIGGER IF NOT EXISTS hd_media_delete AFTER DELETE ON messages BEGIN
 DELETE FROM hd_media_parents WHERE message_rowid=old.rowid; END;
 CREATE TRIGGER IF NOT EXISTS hd_media_clear AFTER UPDATE ON messages
 WHEN new.deleted_at IS NOT NULL OR new.payload_purged_at IS NOT NULL OR new.revoked!=0 OR new.deleted_for_me!=0
 OR old.media_type IS NOT new.media_type
 BEGIN DELETE FROM hd_media_parents WHERE message_rowid=old.rowid; END;`)
	return err
}

func storeHDParent(tx *sql.Tx, p UpsertMessageParams) error {
	_, err := tx.Exec(`INSERT INTO hd_media_parents(message_rowid,parent_id,association_type)
 SELECT rowid,?,? FROM messages WHERE chat_jid=? AND msg_id=? AND media_type=?
 AND deleted_at IS NULL AND payload_purged_at IS NULL AND revoked=0 AND deleted_for_me=0
 AND max(ts,content_ts,edited_ts)<=?
 ON CONFLICT(message_rowid) DO UPDATE SET parent_id=excluded.parent_id,association_type=excluded.association_type`,
		p.ParentMsgID, p.AssociationType, p.ChatJID, p.MsgID, p.MediaType, p.Timestamp.Unix())
	return err
}

func attachMessageMetadata(db queryRows, messages []Message) error {
	if err := attachMessageDiagnostics(db, messages); err != nil {
		return err
	}
	if err := attachMessageLocations(db, messages); err != nil {
		return err
	}
	if err := attachMessageMentions(db, messages); err != nil {
		return err
	}
	if err := attachSentByAI(db, messages); err != nil {
		return err
	}
	var ids []string
	byID := make(map[int64]*Message)
	for i := range messages {
		m := &messages[i]
		switch m.MediaType {
		case "image", "video", "gif":
			byID[m.rowID] = m
			ids = append(ids, strconv.FormatInt(m.rowID, 10))
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='hd_media_parents')`).Scan(&exists); err != nil || !exists {
		return err
	}
	// Resolve on read so out-of-order uploads can link once the standard
	// copy arrives. Incoming media must have the same stored author.
	rows, err := db.Query(`SELECT hd.message_rowid,hd.parent_id,hd.association_type FROM hd_media_parents hd
 JOIN messages child ON child.rowid=hd.message_rowid
 JOIN messages parent ON parent.chat_jid=child.chat_jid AND parent.msg_id=hd.parent_id
 WHERE parent.from_me=child.from_me AND parent.media_type=child.media_type
 AND (child.from_me=1 OR (child.sender_jid=parent.sender_jid AND child.sender_jid!=''
      AND child.sender_jid NOT LIKE '%@g.us'))
 AND parent.deleted_at IS NULL AND parent.payload_purged_at IS NULL AND parent.revoked=0 AND parent.deleted_for_me=0
 AND hd.message_rowid IN (` + strings.Join(ids, ",") + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var parent, kind string
		if err := rows.Scan(&id, &parent, &kind); err != nil {
			return err
		}
		m := byID[id]
		m.ParentMsgID, m.AssociationType = parent, kind
	}
	return rows.Err()
}
