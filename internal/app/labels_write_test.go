package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func newLabelTestApp(t *testing.T, labels ...store.Label) (*App, *fakeWA) {
	t.Helper()
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	for _, l := range labels {
		if err := a.db.UpsertLabel(l); err != nil {
			t.Fatal(err)
		}
	}
	return a, f
}

func sentLabelPatches(f *fakeWA) []appstate.PatchInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appstate.PatchInfo(nil), f.appStatePatches...)
}

func TestLabelChatSendsAssociationAndStoresIt(t *testing.T) {
	a, f := newLabelTestApp(t, store.Label{ID: "3", Name: "Clientes", Type: "CUSTOM", UpdatedAt: 1})
	chat := types.NewJID("5511999990000", types.DefaultUserServer)
	ctx := context.Background()

	label, err := a.LabelChat(ctx, chat, "clientes", true)
	if err != nil {
		t.Fatalf("LabelChat: %v", err)
	}
	if label.ID != "3" {
		t.Fatalf("resolved label = %+v", label)
	}
	patches := sentLabelPatches(f)
	if len(patches) != 1 || patches[0].Type != appstate.WAPatchRegular {
		t.Fatalf("patches = %+v", patches)
	}
	m := patches[0].Mutations[0]
	if strings.Join(m.Index, "|") != "label_jid|3|"+chat.String() || !m.Value.GetLabelAssociationAction().GetLabeled() {
		t.Fatalf("mutation = %v %v", m.Index, m.Value)
	}
	got, err := a.db.LabelAssociations("3")
	if err != nil || len(got) != 1 || got[0].ChatJID != chat.String() {
		t.Fatalf("associations = %+v %v", got, err)
	}

	if _, err := a.LabelChat(ctx, chat, "3", false); err != nil {
		t.Fatalf("unlabel: %v", err)
	}
	patches = sentLabelPatches(f)
	if len(patches) != 2 || patches[1].Mutations[0].Value.GetLabelAssociationAction().GetLabeled() {
		t.Fatalf("unlabel patch = %+v", patches)
	}
	got, err = a.db.LabelAssociations("3")
	if err != nil || len(got) != 0 {
		t.Fatalf("associations after unlabel = %+v %v", got, err)
	}
}

func TestLabelChatRejectsUnknownAndComputedLists(t *testing.T) {
	a, f := newLabelTestApp(t,
		store.Label{ID: "1", Name: "Unread", Type: "UNREAD", UpdatedAt: 1},
		store.Label{ID: "2", Name: "Dup", Type: "CUSTOM", UpdatedAt: 1},
		store.Label{ID: "4", Name: "dup", Type: "CUSTOM", UpdatedAt: 1},
	)
	chat := types.NewJID("123", types.DefaultUserServer)
	for ref, want := range map[string]string{"Unread": "fills by itself", "nope": "no observed label", "DUP": "pass the exact ID"} {
		if _, err := a.LabelChat(context.Background(), chat, ref, true); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: err = %v, want %q", ref, err, want)
		}
	}
	if n := len(sentLabelPatches(f)); n != 0 {
		t.Fatalf("sent %d patches for rejected writes", n)
	}
}

func TestLabelChatSendErrorLeavesNoAssociation(t *testing.T) {
	a, f := newLabelTestApp(t, store.Label{ID: "3", Name: "Clientes", Type: "CUSTOM", UpdatedAt: 1})
	f.appStatePatchErr = errors.New("boom")
	if _, err := a.LabelChat(context.Background(), types.NewJID("123", types.DefaultUserServer), "3", true); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := a.db.LabelAssociations("3"); len(got) != 0 {
		t.Fatalf("associations = %+v", got)
	}
}

func TestCreateLabelTakesNextObservedID(t *testing.T) {
	a, f := newLabelTestApp(t,
		store.Label{ID: "2", Name: "Pago", Type: "PREDEFINED", OrderIndex: 2, Active: true, UpdatedAt: 1},
		store.Label{ID: "7", Name: "Old", Type: "CUSTOM", OrderIndex: 5, Deleted: true, UpdatedAt: 1},
	)
	label, err := a.EditLabel(context.Background(), LabelEdit{Name: proto.String("  Donos "), Color: proto.Int32(4)})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if label.ID != "8" || label.Name != "Donos" || label.Color != 4 || label.OrderIndex != 6 || !label.Active || label.Type != "CUSTOM" {
		t.Fatalf("created = %+v", label)
	}
	patches := sentLabelPatches(f)
	if len(patches) != 1 {
		t.Fatalf("patches = %d", len(patches))
	}
	m := patches[0].Mutations[0]
	act := m.Value.GetLabelEditAction()
	if strings.Join(m.Index, "|") != "label_edit|8" || act.GetName() != "Donos" || act.GetType() != waSyncAction.LabelEditAction_CUSTOM || act.GetDeleted() {
		t.Fatalf("mutation = %v %v", m.Index, act)
	}
	if stored, ok, err := a.db.GetLabel("8"); err != nil || !ok || stored.Name != "Donos" {
		t.Fatalf("stored = %+v %v %v", stored, ok, err)
	}
	if _, err := a.EditLabel(context.Background(), LabelEdit{Name: proto.String("pago")}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate create err = %v", err)
	}
}

func TestCreateLabelNeedsObservedLabels(t *testing.T) {
	a, f := newLabelTestApp(t)
	if _, err := a.EditLabel(context.Background(), LabelEdit{Name: proto.String("Donos")}); err == nil || !strings.Contains(err.Error(), "no observed labels") {
		t.Fatalf("err = %v", err)
	}
	if n := len(sentLabelPatches(f)); n != 0 {
		t.Fatalf("sent %d patches", n)
	}
}

func TestEditLabelKeepsUnchangedFields(t *testing.T) {
	a, f := newLabelTestApp(t, store.Label{ID: "2", Name: "Pago", Color: 3, Type: "PREDEFINED", OrderIndex: 2, Active: true, PredefinedID: 4, UpdatedAt: 1})
	label, err := a.EditLabel(context.Background(), LabelEdit{ID: "2", Name: proto.String("Pagou")})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if label.Name != "Pagou" || label.Color != 3 {
		t.Fatalf("edited = %+v", label)
	}
	act := sentLabelPatches(f)[0].Mutations[0].Value.GetLabelEditAction()
	if act.GetName() != "Pagou" || act.GetColor() != 3 || act.GetOrderIndex() != 2 || !act.GetIsActive() ||
		act.GetType() != waSyncAction.LabelEditAction_PREDEFINED || act.GetPredefinedID() != 4 || act.GetDeleted() {
		t.Fatalf("edit action dropped fields: %v", act)
	}

	if _, err := a.EditLabel(context.Background(), LabelEdit{ID: "2", Delete: true}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if act := sentLabelPatches(f)[1].Mutations[0].Value.GetLabelEditAction(); !act.GetDeleted() || act.GetName() != "Pagou" {
		t.Fatalf("delete action = %v", act)
	}
	if labels, _ := a.db.ListLabels(); len(labels) != 0 {
		t.Fatalf("deleted label still listed: %+v", labels)
	}
}

func TestEditLabelRejectsManagedAndInvalid(t *testing.T) {
	a, f := newLabelTestApp(t,
		store.Label{ID: "1", Name: "Unread", Type: "UNREAD", UpdatedAt: 1},
		store.Label{ID: "2", Name: "Fixed", Type: "CUSTOM", Immutable: true, UpdatedAt: 1},
		store.Label{ID: "3", Name: "Free", Type: "CUSTOM", UpdatedAt: 1},
		store.Label{ID: "5", Name: "Taken", Type: "CUSTOM", UpdatedAt: 1},
	)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		edit LabelEdit
		want string
	}{
		"computed":  {LabelEdit{ID: "1", Name: proto.String("x")}, "managed by WhatsApp"},
		"immutable": {LabelEdit{ID: "2", Delete: true}, "managed by WhatsApp"},
		"unknown":   {LabelEdit{ID: "9", Name: proto.String("x")}, "no observed label"},
		"blank":     {LabelEdit{ID: "3", Name: proto.String("  ")}, "cannot be empty"},
		"color":     {LabelEdit{ID: "3", Color: proto.Int32(20)}, "between 0 and 19"},
		"taken":     {LabelEdit{ID: "3", Name: proto.String("taken")}, "already exists"},
	} {
		if _, err := a.EditLabel(ctx, tc.edit); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	if n := len(sentLabelPatches(f)); n != 0 {
		t.Fatalf("sent %d patches for rejected edits", n)
	}
}

func TestLabelEditEventKeepsPredefinedFields(t *testing.T) {
	a, _ := newLabelTestApp(t)
	l := labelFromAction("2", &waSyncAction.LabelEditAction{Name: proto.String("Pago"), PredefinedID: proto.Int32(4), IsImmutable: proto.Bool(true)}, 1)
	if err := a.db.UpsertLabel(l); err != nil {
		t.Fatal(err)
	}
	got, ok, err := a.db.GetLabel("2")
	if err != nil || !ok || got.PredefinedID != 4 || !got.Immutable {
		t.Fatalf("got = %+v %v %v", got, ok, err)
	}
}
