package app

import (
	"context"
	"testing"
	"time"

	waE2E "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/openclaw/wacli/internal/wa"
)

// A group member deletes their own message for everyone. Their client writes
// the revoke key from its side: fromMe=true, with the member as participant.
// Whatever ingestion stores for that, the repair must leave the member's
// message incoming, and must not touch the owner's own revoked message.
func TestRepairDirectionAfterSenderRelativeGroupRevoke(t *testing.T) {
	ownPN := types.NewJID("15550100001", types.DefaultUserServer)
	ownLID := types.NewJID("200000000000001", types.HiddenUserServer)
	member := types.NewJID("15550100002", types.DefaultUserServer)
	group := types.NewJID("120363001234567890", types.GroupServer)

	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	f.groups[group] = &types.GroupInfo{JID: group, GroupName: types.GroupName{Name: "G"}}
	ctx := context.Background()
	t0 := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

	store := func(pm wa.ParsedMessage) {
		t.Helper()
		if err := a.storeParsedMessage(ctx, pm, messageStoreOptions{}); err != nil {
			t.Fatalf("store %s: %v", pm.ID, err)
		}
	}
	revoke := func(carrierID string, sender types.JID, fromMe bool, key *waE2E.MessageKey, at time.Time) wa.ParsedMessage {
		return wa.ParseLiveMessage(&events.Message{
			Info: types.MessageInfo{
				MessageSource: types.MessageSource{Chat: group, Sender: sender, IsFromMe: fromMe, IsGroup: true},
				ID:            types.MessageID(carrierID),
				Timestamp:     at,
			},
			Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
				Type: waE2E.ProtocolMessage_REVOKE.Enum(),
				Key:  key,
			}},
		})
	}

	store(wa.ParsedMessage{Chat: group, ID: "member-msg", SenderJID: member.String(), Timestamp: t0, Text: "photo"})
	store(revoke("carrier-1", member, false, &waE2E.MessageKey{
		ID: proto.String("member-msg"), FromMe: proto.Bool(true), RemoteJID: proto.String(group.String()), Participant: proto.String(member.String()),
	}, t0.Add(30*time.Second)))

	// The owner's own message, stored under the owner's LID, revoked by the owner.
	store(wa.ParsedMessage{Chat: group, ID: "own-msg", SenderJID: ownLID.String(), FromMe: true, Timestamp: t0, Text: "mine"})
	store(revoke("carrier-2", ownLID, true, &waE2E.MessageKey{
		ID: proto.String("own-msg"), FromMe: proto.Bool(true), RemoteJID: proto.String(group.String()),
	}, t0.Add(time.Minute)))

	found, err := a.db.FindMisattributedGroupMessages([]string{ownPN.String(), ownLID.String()})
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if _, err := a.db.RepairMisattributedGroupMessages(found); err != nil {
		t.Fatalf("Repair: %v", err)
	}

	m, err := a.db.GetMessage(group.String(), "member-msg")
	if err != nil {
		t.Fatalf("GetMessage member-msg: %v", err)
	}
	if !m.Revoked || m.FromMe || m.SenderJID != member.String() {
		t.Fatalf("member-msg after repair: revoked=%v from_me=%v sender=%s; want revoked, incoming, from %s", m.Revoked, m.FromMe, m.SenderJID, member)
	}
	own, err := a.db.GetMessage(group.String(), "own-msg")
	if err != nil {
		t.Fatalf("GetMessage own-msg: %v", err)
	}
	if !own.Revoked || !own.FromMe {
		t.Fatalf("own-msg after repair: revoked=%v from_me=%v; want the owner's revoked message to stay outgoing", own.Revoked, own.FromMe)
	}
}
