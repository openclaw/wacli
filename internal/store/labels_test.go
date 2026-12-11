package store

import (
	"path/filepath"
	"testing"
)

func TestLabelsOrderedReplayAndAssociations(t *testing.T) {
	d := openTestDB(t)
	for _, l := range []Label{{ID: "x", Name: "new", Type: "CUSTOM", UpdatedAt: 20}, {ID: "x", Name: "old", UpdatedAt: 10}} {
		if err := d.UpsertLabel(l); err != nil {
			t.Fatal(err)
		}
	}
	labels, err := d.ListLabels()
	if err != nil || len(labels) != 1 || labels[0].Name != "new" {
		t.Fatalf("labels=%+v err=%v", labels, err)
	}
	for _, v := range []struct {
		ts  int64
		set bool
	}{{20, true}, {30, false}, {10, true}} {
		if err := d.SetLabelAssociation("x", "a@s.whatsapp.net", "m", v.set, v.ts); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.LabelAssociations("x")
	if err != nil || len(got) != 0 {
		t.Fatalf("resurrected association: %+v %v", got, err)
	}
	if err := d.SetLabelAssociation("x", "a@s.whatsapp.net", "", true, 40); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertLabel(Label{ID: "x", Deleted: true, UpdatedAt: 50}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertLabel(Label{ID: "x", UpdatedAt: 40}); err != nil {
		t.Fatal(err)
	}
	labels, err = d.ListLabels()
	if err != nil || len(labels) != 0 {
		t.Fatalf("deleted labels=%+v %v", labels, err)
	}
	got, err = d.LabelAssociations("x")
	if err != nil || len(got) != 0 {
		t.Fatalf("deleted associations=%+v %v", got, err)
	}
}

func TestLabelsLegacyReadOnly(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.sql.Exec(`DROP TABLE labels; DROP TABLE label_associations`); err != nil {
		t.Fatal(err)
	}
	got, err := d.ListLabels()
	if err != nil || len(got) != 0 {
		t.Fatalf("legacy: %+v %v", got, err)
	}
}

func TestLabelAssociationsFollowIdentityReconciliation(t *testing.T) {
	d := openTestDB(t)
	if err := d.UpsertLabel(Label{ID: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetLabelAssociation("1", "123@lid", "m", true, 10); err != nil {
		t.Fatal(err)
	}
	if err := d.SetLabelAssociation("1", "456@s.whatsapp.net", "m", false, 20); err != nil {
		t.Fatal(err)
	}
	if err := d.SetLabelAssociation("1", "123@lid", "", true, 10); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN("123@lid", "456@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	got, err := d.LabelAssociations("1")
	if err != nil || len(got) != 1 || got[0].ChatJID != "456@s.whatsapp.net" || got[0].MessageID != "" {
		t.Fatalf("associations=%+v %v", got, err)
	}
}

// A store written by v0.28.0 has the labels table without edit_action.
// --read-only commands skip migrations, so they must read it as it is.
func TestLabelsOnUnmigratedStableStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wacli.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.sql.Exec(`ALTER TABLE labels DROP COLUMN edit_action;
 DELETE FROM schema_migrations WHERE version=47;
 INSERT INTO labels VALUES('1','Clientes',4,'CUSTOM',1,1,0,10);
 INSERT INTO label_associations VALUES('1','123@s.whatsapp.net','',1,10)`); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	labels, err := ro.ListLabels()
	if err != nil || len(labels) != 1 || labels[0].Name != "Clientes" || labels[0].Color != 4 {
		t.Fatalf("read-only list = %+v %v", labels, err)
	}
	if l, err := ro.ResolveLabel("clientes"); err != nil || l.ID != "1" {
		t.Fatalf("read-only resolve = %+v %v", l, err)
	}
	if got, err := ro.LabelAssociations("1"); err != nil || len(got) != 1 {
		t.Fatalf("read-only associations = %+v %v", got, err)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}

	rw, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if l, ok, err := rw.GetLabel("1"); err != nil || !ok || l.Name != "Clientes" {
		t.Fatalf("migrated label = %+v %v %v", l, ok, err)
	}
	if raw, err := rw.LabelEditAction("1"); err != nil || raw != nil {
		t.Fatalf("migrated row claims a definition: %x %v", raw, err)
	}
	if err := rw.UpsertLabel(Label{ID: "1", Name: "Clientes", UpdatedAt: 10, EditAction: []byte{0x0a, 0x01, 0x43}}); err != nil {
		t.Fatal(err)
	}
	if raw, err := rw.LabelEditAction("1"); err != nil || string(raw) != "\x0a\x01\x43" {
		t.Fatalf("definition after resync = %x %v", raw, err)
	}
	// An older event cannot replace the definition of a newer one.
	if err := rw.UpsertLabel(Label{ID: "1", Name: "Old", UpdatedAt: 5}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := rw.LabelEditAction("1"); raw == nil {
		t.Fatal("older event cleared the definition")
	}
}

func TestResolveLabel(t *testing.T) {
	d := openTestDB(t)
	for _, l := range []Label{
		{ID: "1", Name: "Novo cliente", Type: "PREDEFINED", OrderIndex: 1, UpdatedAt: 1},
		{ID: "12", Name: "Gone", Type: "CUSTOM", OrderIndex: 9, Deleted: true, UpdatedAt: 1},
		{ID: "abc", Name: "Odd", Type: "CUSTOM", OrderIndex: 2, UpdatedAt: 1},
	} {
		if err := d.UpsertLabel(l); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := d.ResolveLabel(" novo CLIENTE "); err != nil || l.ID != "1" {
		t.Fatalf("by name = %+v %v", l, err)
	}
	if l, err := d.ResolveLabel("abc"); err != nil || l.Name != "Odd" {
		t.Fatalf("by ID = %+v %v", l, err)
	}
	if err := d.UpsertLabel(Label{ID: "20", Name: "\u200eUnread", Type: "UNREAD", UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if l, err := d.ResolveLabel("unread"); err != nil || l.ID != "20" {
		t.Fatalf("name behind a direction mark = %+v %v", l, err)
	}
	if _, err := d.ResolveLabel("Gone"); err == nil {
		t.Fatal("deleted label resolved")
	}
}
