package app

import (
	"context"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
	"testing"
	"time"
)

func TestHistoryMemberLabelsNormalizeIdentity(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	lid := types.NewJID("123", types.HiddenUserServer)
	pn := types.NewJID("456", types.DefaultUserServer)
	f.lids[lid] = pn
	group := "1@g.us"
	if err := a.db.UpsertGroup(group, "Team", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReplaceGroupParticipants(group, []store.GroupParticipant{{UserJID: pn.String()}}); err != nil {
		t.Fatal(err)
	}
	conv := &waHistorySync.Conversation{ID: proto.String(group), Participant: []*waHistorySync.GroupParticipant{{UserJID: proto.String(lid.String()), MemberLabel: &waE2E.MemberLabel{Label: proto.String("Coach"), LabelTimestamp: proto.Int64(20)}}}}
	if err := a.storeHistoryMemberLabels(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	// Missing labels and timestamps carry no evidence of a clear.
	for _, l := range []*waE2E.MemberLabel{nil, {Label: proto.String("unknown")}, {LabelTimestamp: proto.Int64(30)}} {
		if err := a.storeMemberLabel(context.Background(), types.NewJID("1", types.GroupServer), pn.String(), l); err != nil {
			t.Fatal(err)
		}
	}
	p, err := a.db.ListGroupParticipants(group)
	if err != nil || len(p) != 1 || p[0].Label == nil || *p[0].Label != "Coach" {
		t.Fatalf("participants=%+v %v", p, err)
	}
}
