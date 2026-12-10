package store

import "testing"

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

func TestLabelEditFieldsMigrationUpgradesOldTable(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.sql.Exec(`DROP TABLE labels; CREATE TABLE labels (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, color INTEGER NOT NULL, type TEXT NOT NULL,
 order_index INTEGER NOT NULL, active INTEGER NOT NULL, deleted INTEGER NOT NULL, updated_at INTEGER NOT NULL);
 INSERT INTO labels VALUES('1','Old',0,'CUSTOM',0,1,0,1)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := migrateLabelEditFields(d); err != nil {
			t.Fatalf("migrate run %d: %v", i, err)
		}
	}
	l, ok, err := d.GetLabel("1")
	if err != nil || !ok || l.Name != "Old" || l.PredefinedID != 0 || l.Immutable {
		t.Fatalf("label = %+v %v %v", l, ok, err)
	}
}

func TestResolveLabelAndNextLabelID(t *testing.T) {
	d := openTestDB(t)
	if _, _, err := d.NextLabelID(); err == nil {
		t.Fatal("NextLabelID on an empty cache must fail")
	}
	for _, l := range []Label{
		{ID: "1", Name: "Novo cliente", Type: "PREDEFINED", OrderIndex: 1, UpdatedAt: 1},
		{ID: "12", Name: "Gone", Type: "CUSTOM", OrderIndex: 9, Deleted: true, UpdatedAt: 1},
		{ID: "abc", Name: "Odd", Type: "CUSTOM", OrderIndex: 2, UpdatedAt: 1},
	} {
		if err := d.UpsertLabel(l); err != nil {
			t.Fatal(err)
		}
	}
	id, order, err := d.NextLabelID()
	if err != nil || id != "13" || order != 10 {
		t.Fatalf("NextLabelID = %q %d %v", id, order, err)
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
