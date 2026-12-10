package app

import (
	"context"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"testing"
	"time"
)

func TestLabelEventsPersistThroughAppState(t *testing.T) {
	a := newTestApp(t)
	a.wa = newFakeWA()
	ctx := context.Background()
	for _, evt := range []any{
		&events.LabelEdit{LabelID: "1", Timestamp: time.Unix(100, 0), FromFullSync: true, Action: &waSyncAction.LabelEditAction{Name: proto.String("Clients")}},
		&events.LabelAssociationChat{LabelID: "1", JID: types.NewJID("123", types.DefaultUserServer), Timestamp: time.Unix(101, 0), Action: &waSyncAction.LabelAssociationAction{Labeled: proto.Bool(true)}},
		&events.LabelAssociationMessage{LabelID: "1", JID: types.NewJID("123", types.DefaultUserServer), MessageID: "m", Timestamp: time.Unix(101, 0), Action: &waSyncAction.LabelAssociationAction{Labeled: proto.Bool(true)}},
	} {
		if err := a.persistAppStateEvent(ctx, evt, nil); err != nil {
			t.Fatal(err)
		}
	}
	labels, err := a.db.ListLabels()
	if err != nil || len(labels) != 1 || labels[0].Name != "Clients" {
		t.Fatalf("labels=%+v %v", labels, err)
	}
	got, err := a.db.LabelAssociations("1")
	if err != nil || len(got) != 2 {
		t.Fatalf("associations=%+v %v", got, err)
	}
}
