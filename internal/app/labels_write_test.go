package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// observed is a label as sync stores it from a LabelEdit event.
func observed(id, name string, typ waSyncAction.LabelEditAction_ListType, more func(*waSyncAction.LabelEditAction)) store.Label {
	act := &waSyncAction.LabelEditAction{Name: proto.String(name), Type: typ.Enum()}
	if more != nil {
		more(act)
	}
	return labelFromAction(id, act, 1)
}

const custom = waSyncAction.LabelEditAction_CUSTOM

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
	a, f := newLabelTestApp(t, observed("3", "Clientes", custom, nil))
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

func TestLabelChatRejectsComputedImmutableAndUnobservedLabels(t *testing.T) {
	a, f := newLabelTestApp(t,
		observed("1", "\u200eUnread", waSyncAction.LabelEditAction_UNREAD, nil),
		observed("2", "Fixed", custom, func(act *waSyncAction.LabelEditAction) { act.IsImmutable = proto.Bool(true) }),
		observed("4", "Dup", custom, nil),
		observed("5", "dup", custom, nil),
		// Cached by v0.28.0, which kept no full definition.
		store.Label{ID: "6", Name: "Legacy", Type: "CUSTOM", UpdatedAt: 1},
	)
	chat := types.NewJID("123", types.DefaultUserServer)
	for ref, want := range map[string]string{
		"Unread": "fills by itself",
		"Fixed":  "immutable",
		"Legacy": "older wacli",
		"nope":   "no observed label",
		"DUP":    "pass the exact ID",
	} {
		for _, labeled := range []bool{true, false} {
			if _, err := a.LabelChat(context.Background(), chat, ref, labeled); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%s labeled=%v: err = %v, want %q", ref, labeled, err, want)
			}
		}
	}
	if n := len(sentLabelPatches(f)); n != 0 {
		t.Fatalf("sent %d patches for rejected writes", n)
	}
}

func TestLabelChatSendErrorLeavesNoAssociation(t *testing.T) {
	a, f := newLabelTestApp(t, observed("3", "Clientes", custom, nil))
	f.appStatePatchErr = errors.New("boom")
	if _, err := a.LabelChat(context.Background(), types.NewJID("123", types.DefaultUserServer), "3", true); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := a.db.LabelAssociations("3"); len(got) != 0 {
		t.Fatalf("associations = %+v", got)
	}
}

// A label cached before the upgrade becomes writable once sync sees it again,
// as the full app-state sync at every sync start does.
func TestUpgradedLabelIsWritableAfterSyncObservesIt(t *testing.T) {
	a, f := newLabelTestApp(t, store.Label{ID: "2", Name: "Pago", Type: "PREDEFINED", UpdatedAt: 10})
	ctx := context.Background()
	if _, err := a.EditLabel(ctx, LabelEdit{ID: "2", Name: proto.String("Pagou")}); err == nil || !strings.Contains(err.Error(), "older wacli") {
		t.Fatalf("edit before resync: err = %v", err)
	}
	err := a.handleLabelEvent(ctx, &events.LabelEdit{
		LabelID:   "2",
		Timestamp: time.UnixMilli(10),
		Action: &waSyncAction.LabelEditAction{
			Name: proto.String("Pago"), Type: waSyncAction.LabelEditAction_PREDEFINED.Enum(),
			PredefinedID: proto.Int32(4), MuteEndTimeMS: proto.Int64(-1),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.EditLabel(ctx, LabelEdit{ID: "2", Name: proto.String("Pagou")}); err != nil {
		t.Fatalf("edit after resync: %v", err)
	}
	act := sentLabelPatches(f)[0].Mutations[0].Value.GetLabelEditAction()
	if act.GetPredefinedID() != 4 || act.GetMuteEndTimeMS() != -1 {
		t.Fatalf("edit lost resynced fields: %v", act)
	}
}

func TestEditLabelSendsBackEveryObservedField(t *testing.T) {
	// Field 99 stands for one a later WhatsApp version adds.
	unknown := protowire.AppendVarint(protowire.AppendTag(nil, 99, protowire.VarintType), 7)
	pago := observed("2", "Pago", waSyncAction.LabelEditAction_PREDEFINED, func(act *waSyncAction.LabelEditAction) {
		act.Color = proto.Int32(3)
		act.OrderIndex = proto.Int32(2)
		act.IsActive = proto.Bool(true)
		act.PredefinedID = proto.Int32(4)
		act.MuteEndTimeMS = proto.Int64(1767225600000)
		act.ProtoReflect().SetUnknown(unknown)
	})
	noColor := observed("3", "Sem cor", custom, nil)
	a, f := newLabelTestApp(t, pago, noColor)
	ctx := context.Background()

	label, err := a.EditLabel(ctx, LabelEdit{ID: "2", Name: proto.String(" Pagou ")})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if label.Name != "Pagou" || label.Color != 3 {
		t.Fatalf("edited = %+v", label)
	}
	m := sentLabelPatches(f)[0].Mutations[0]
	act := m.Value.GetLabelEditAction()
	if strings.Join(m.Index, "|") != "label_edit|2" || m.Version != 3 {
		t.Fatalf("mutation = %v v%d", m.Index, m.Version)
	}
	if act.GetName() != "Pagou" || act.GetColor() != 3 || act.GetOrderIndex() != 2 || !act.GetIsActive() ||
		act.GetType() != waSyncAction.LabelEditAction_PREDEFINED || act.GetPredefinedID() != 4 ||
		act.GetMuteEndTimeMS() != 1767225600000 || act.Deleted != nil {
		t.Fatalf("edit action dropped fields: %v", act)
	}
	if got := act.ProtoReflect().GetUnknown(); string(got) != string(unknown) {
		t.Fatalf("unknown field = %x, want %x", got, unknown)
	}

	if _, err := a.EditLabel(ctx, LabelEdit{ID: "3", Name: proto.String("Ainda sem cor")}); err != nil {
		t.Fatalf("edit without color: %v", err)
	}
	if act := sentLabelPatches(f)[1].Mutations[0].Value.GetLabelEditAction(); act.Color != nil {
		t.Fatalf("rename added a color: %v", act)
	}

	if _, err := a.EditLabel(ctx, LabelEdit{ID: "2", Delete: true}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	act = sentLabelPatches(f)[2].Mutations[0].Value.GetLabelEditAction()
	if !act.GetDeleted() || act.GetName() != "Pagou" || act.GetMuteEndTimeMS() != 1767225600000 {
		t.Fatalf("delete action = %v", act)
	}
	if labels, _ := a.db.ListLabels(); len(labels) != 1 || labels[0].ID != "3" {
		t.Fatalf("labels after delete = %+v", labels)
	}
	raw, err := a.db.LabelEditAction("2")
	stored := &waSyncAction.LabelEditAction{}
	if err != nil || proto.Unmarshal(raw, stored) != nil || !stored.GetDeleted() || stored.GetPredefinedID() != 4 {
		t.Fatalf("stored definition = %v %v", stored, err)
	}
}

func TestEditLabelRejectsManagedUnobservedAndInvalid(t *testing.T) {
	a, f := newLabelTestApp(t,
		observed("1", "Unread", waSyncAction.LabelEditAction_UNREAD, nil),
		observed("2", "Fixed", custom, func(act *waSyncAction.LabelEditAction) { act.IsImmutable = proto.Bool(true) }),
		observed("3", "Free", custom, nil),
		observed("5", "Taken", custom, nil),
		store.Label{ID: "6", Name: "Legacy", Type: "CUSTOM", UpdatedAt: 1},
	)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		edit LabelEdit
		want string
	}{
		"computed":  {LabelEdit{ID: "1", Name: proto.String("x")}, "fills by itself"},
		"immutable": {LabelEdit{ID: "2", Delete: true}, "immutable"},
		"legacy":    {LabelEdit{ID: "6", Color: proto.Int32(1)}, "older wacli"},
		"unknown":   {LabelEdit{ID: "9", Name: proto.String("x")}, "no observed label"},
		"no ID":     {LabelEdit{Name: proto.String("New")}, "label ID is required"},
		"nothing":   {LabelEdit{ID: "3"}, "nothing to change"},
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
