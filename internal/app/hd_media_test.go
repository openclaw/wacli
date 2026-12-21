package app

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestHDParentUsesLocalChatIdentity(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	chat := types.NewJID("15550001111", types.DefaultUserServer)
	f.lids[types.NewJID("111", types.HiddenUserServer)] = chat
	if err := a.db.UpsertChatMetadata(chat.String(), "dm", "Synthetic"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "standard", MediaType: "image", Timestamp: time.Unix(1699999999, 0), SenderJID: chat.String()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, remote, want string }{
		{"alias", "111@lid", "standard"},
		{"sender-relative", f.LinkedJID(), "standard"},
		{"unrelated", "444@s.whatsapp.net", ""},
	} {
		evt := &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: tc.id, Timestamp: time.Unix(1700000000, 0)},
			Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}, MessageContextInfo: &waE2E.MessageContextInfo{
				MessageAssociation: &waE2E.MessageAssociation{AssociationType: waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD.Enum(),
					ParentMessageKey: &waCommon.MessageKey{ID: proto.String("standard"), RemoteJID: proto.String(tc.remote), FromMe: proto.Bool(true)}},
			}},
		}
		var webhook string
		a.handleLiveSyncMessage(t.Context(), SyncOptions{}, evt, &atomic.Int64{}, func(string, string) {}, func(pm wa.ParsedMessage) { webhook = a.newSyncWebhookPayload(t.Context(), pm).ParentMsgID })
		if webhook != tc.want {
			t.Errorf("%s initial webhook parent %q", tc.id, webhook)
		}
		evt.Message.MessageContextInfo = nil
		webhook = "missing webhook"
		a.handleLiveSyncMessage(t.Context(), SyncOptions{}, evt, &atomic.Int64{}, func(string, string) {}, func(pm wa.ParsedMessage) { webhook = a.newSyncWebhookPayload(t.Context(), pm).ParentMsgID })
		row, err := a.db.GetMessage(chat.String(), tc.id)
		if err != nil || row.ParentMsgID != tc.want || webhook != tc.want {
			t.Errorf("%s stored parent %q, webhook %q, err %v", tc.id, row.ParentMsgID, webhook, err)
		}
	}
}

func TestHDParentRequiresMatchingGroupParticipant(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	sender := types.NewJID("15550001111", types.DefaultUserServer)
	f.lids[types.NewJID("111", types.HiddenUserServer)] = sender
	for _, tc := range []struct {
		participant string
		fromMe      bool
		want        string
	}{
		{"111@lid", false, "standard"},
		{"444@s.whatsapp.net", false, ""},
		{f.LinkedJID(), true, "standard"},
		{"111@lid", true, ""},
	} {
		pm := wa.ParsedMessage{Chat: types.NewJID("123", types.GroupServer), FromMe: tc.fromMe, SenderJID: sender.String(), ParentMsgID: "standard", AssociationType: "HD_IMAGE_DUAL_UPLOAD", HDParentKey: &waCommon.MessageKey{Participant: proto.String(tc.participant)}}
		a.validateHDParent(t.Context(), &pm)
		if pm.ParentMsgID != tc.want || (pm.AssociationType == "") != (tc.want == "") {
			t.Errorf("participant %s, own %t: parent %q", tc.participant, tc.fromMe, pm.ParentMsgID)
		}
	}
}
