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
