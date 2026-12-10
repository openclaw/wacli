package store

import (
	"database/sql"
	"fmt"
)

// Labels are an observed cache, not a complete snapshot of the phone's filters.
type Label struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Color      int32  `json:"color"`
	Type       string `json:"type"`
	OrderIndex int32  `json:"order_index"`
	Active     bool   `json:"active"`
	Deleted    bool   `json:"deleted"`
	UpdatedAt  int64  `json:"updated_at_ms"`
}

type LabelAssociation struct {
	ChatJID   string `json:"chat_jid"`
	MessageID string `json:"message_id,omitempty"`
	UpdatedAt int64  `json:"updated_at_ms"`
}

func migrateLabels(d *DB) error {
	_, err := d.sql.Exec(`CREATE TABLE IF NOT EXISTS labels (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, color INTEGER NOT NULL, type TEXT NOT NULL,
 order_index INTEGER NOT NULL, active INTEGER NOT NULL, deleted INTEGER NOT NULL, updated_at INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS label_associations (
 label_id TEXT NOT NULL, chat_jid TEXT NOT NULL, msg_id TEXT NOT NULL DEFAULT '',
 labeled INTEGER NOT NULL, updated_at INTEGER NOT NULL,
 PRIMARY KEY(label_id,chat_jid,msg_id));`)
	return err
}

func (d *DB) UpsertLabel(l Label) error {
	if l.ID == "" {
		return fmt.Errorf("label ID is required")
	}
	_, err := d.sql.Exec(`INSERT INTO labels VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
 name=excluded.name,color=excluded.color,type=excluded.type,order_index=excluded.order_index,
 active=excluded.active,deleted=excluded.deleted,updated_at=excluded.updated_at WHERE excluded.updated_at>=labels.updated_at`,
		l.ID, l.Name, l.Color, l.Type, l.OrderIndex, l.Active, l.Deleted, l.UpdatedAt)
	return err
}

func (d *DB) SetLabelAssociation(id, chat, msg string, labeled bool, timestamp int64) error {
	if id == "" || chat == "" {
		return fmt.Errorf("label ID and chat JID are required")
	}
	_, err := d.sql.Exec(`INSERT INTO label_associations VALUES(?,?,?,?,?) ON CONFLICT(label_id,chat_jid,msg_id)
 DO UPDATE SET labeled=excluded.labeled,updated_at=excluded.updated_at
 WHERE excluded.updated_at>=label_associations.updated_at`, id, chat, msg, labeled, timestamp)
	return err
}

func (d *DB) ListLabels() ([]Label, error) {
	result := []Label{}
	exists, err := d.tableExists("labels")
	if err != nil || !exists {
		return result, err
	}
	rows, err := d.sql.Query(`SELECT id,name,color,type,order_index,active,deleted,updated_at FROM labels WHERE deleted=0 ORDER BY order_index,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var l Label
		if err := rows.Scan(&l.ID, &l.Name, &l.Color, &l.Type, &l.OrderIndex, &l.Active, &l.Deleted, &l.UpdatedAt); err != nil {
			return nil, err
		}
		result = append(result, l)
	}
	return result, rows.Err()
}

func (d *DB) LabelAssociations(id string) ([]LabelAssociation, error) {
	result := []LabelAssociation{}
	exists, err := d.tableExists("labels")
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("no observed Lists; run sync with this version first")
	}
	var deleted bool
	if err := d.sql.QueryRow(`SELECT deleted FROM labels WHERE id=?`, id).Scan(&deleted); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("unknown label ID %q", id)
		}
		return nil, err
	}
	if deleted {
		return result, nil
	}
	rows, err := d.sql.Query(`SELECT chat_jid,msg_id,updated_at FROM label_associations WHERE label_id=? AND labeled=1 ORDER BY chat_jid,msg_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a LabelAssociation
		if err := rows.Scan(&a.ChatJID, &a.MessageID, &a.UpdatedAt); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}
