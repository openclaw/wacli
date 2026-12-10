package store

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"unicode"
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
	// PredefinedID and Immutable are kept so a rename or recolor can send the
	// whole label back: an app-state SET replaces every field of the label.
	PredefinedID int32 `json:"predefined_id,omitempty"`
	Immutable    bool  `json:"immutable,omitempty"`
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

// Rows observed before this migration keep zero/false until the label syncs again.
func migrateLabelEditFields(d *DB) error {
	exists, err := d.tableExists("labels")
	if err != nil || !exists {
		return err
	}
	for _, col := range []struct{ name, ddl string }{
		{"predefined_id", `ALTER TABLE labels ADD COLUMN predefined_id INTEGER NOT NULL DEFAULT 0`},
		{"immutable", `ALTER TABLE labels ADD COLUMN immutable INTEGER NOT NULL DEFAULT 0`},
	} {
		has, err := d.tableHasColumn("labels", col.name)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := d.sql.Exec(col.ddl); err != nil {
			return fmt.Errorf("add labels.%s column: %w", col.name, err)
		}
	}
	return nil
}

func (d *DB) UpsertLabel(l Label) error {
	if l.ID == "" {
		return fmt.Errorf("label ID is required")
	}
	_, err := d.sql.Exec(`INSERT INTO labels(id,name,color,type,order_index,active,deleted,updated_at,predefined_id,immutable)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
 name=excluded.name,color=excluded.color,type=excluded.type,order_index=excluded.order_index,
 active=excluded.active,deleted=excluded.deleted,updated_at=excluded.updated_at,
 predefined_id=excluded.predefined_id,immutable=excluded.immutable WHERE excluded.updated_at>=labels.updated_at`,
		l.ID, l.Name, l.Color, l.Type, l.OrderIndex, l.Active, l.Deleted, l.UpdatedAt, l.PredefinedID, l.Immutable)
	return err
}

const labelColumns = `id,name,color,type,order_index,active,deleted,updated_at,predefined_id,immutable`

func scanLabel(row interface{ Scan(...any) error }) (Label, error) {
	var l Label
	err := row.Scan(&l.ID, &l.Name, &l.Color, &l.Type, &l.OrderIndex, &l.Active, &l.Deleted, &l.UpdatedAt, &l.PredefinedID, &l.Immutable)
	return l, err
}

// GetLabel returns an observed label, deleted or not.
func (d *DB) GetLabel(id string) (Label, bool, error) {
	l, err := scanLabel(d.sql.QueryRow(`SELECT `+labelColumns+` FROM labels WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return Label{}, false, nil
	}
	return l, err == nil, err
}

// LabelNameKey is how names are compared: WhatsApp prefixes the built-in
// Lists' names with invisible direction marks (U+200E "Unread"), so format
// characters are dropped, then spaces trimmed and case folded.
func LabelNameKey(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	return strings.ToLower(strings.TrimSpace(name))
}

// ResolveLabel finds a non-deleted observed label by exact ID, then by
// case-insensitive name. Several labels with that name are an error.
func (d *DB) ResolveLabel(ref string) (Label, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Label{}, fmt.Errorf("label ID or name is required")
	}
	labels, err := d.ListLabels()
	if err != nil {
		return Label{}, err
	}
	for _, l := range labels {
		if l.ID == ref {
			return l, nil
		}
	}
	var matches []Label
	for _, l := range labels {
		if LabelNameKey(l.Name) == LabelNameKey(ref) {
			matches = append(matches, l)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return Label{}, fmt.Errorf("no observed label with ID or name %q; run `wacli labels list` (labels appear after sync)", ref)
	default:
		ids := make([]string, len(matches))
		for i, l := range matches {
			ids[i] = l.ID
		}
		return Label{}, fmt.Errorf("label name %q matches IDs %s; pass the exact ID", ref, strings.Join(ids, ", "))
	}
}

// NextLabelID returns one past the highest numeric ID ever observed, deleted
// labels included, and the next order index. With no observed label it fails:
// an empty cache gives no safe lower bound for a new ID.
func (d *DB) NextLabelID() (string, int32, error) {
	exists, err := d.tableExists("labels")
	if err != nil {
		return "", 0, err
	}
	if !exists {
		return "", 0, fmt.Errorf("no observed labels; run sync with this version first")
	}
	rows, err := d.sql.Query(`SELECT id,order_index FROM labels`)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	var maxID int64
	var maxOrder int32
	seen := false
	for rows.Next() {
		var id string
		var order int32
		if err := rows.Scan(&id, &order); err != nil {
			return "", 0, err
		}
		seen = true
		if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > maxID {
			maxID = n
		}
		if order > maxOrder {
			maxOrder = order
		}
	}
	if err := rows.Err(); err != nil {
		return "", 0, err
	}
	if !seen {
		return "", 0, fmt.Errorf("no observed labels yet; run `wacli sync` until labels appear in `wacli labels list` before creating one")
	}
	return strconv.FormatInt(maxID+1, 10), maxOrder + 1, nil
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
	rows, err := d.sql.Query(`SELECT ` + labelColumns + ` FROM labels WHERE deleted=0 ORDER BY order_index,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		l, err := scanLabel(rows)
		if err != nil {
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
