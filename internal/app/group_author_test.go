package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestGroupQuoteAuthorSurvivesIdentityNormalization(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	group := types.NewJID("120363001", types.GroupServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	phone := ackTestChat()
	f.lids[lid] = phone
	live := ackTestMessage("live")
	cacheOnly := ackTestMessage("phone")
	cacheOnly.Info.IsGroup, cacheOnly.Info.Chat, cacheOnly.Info.SenderAlt = true, group, lid
	if !f.emitForAck(cacheOnly) {
		t.Fatal("phone message refused")
	}
	phoneOnly, err := a.db.GetMessage(group.String(), "phone")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GroupAuthorLID(phoneOnly); err != nil || got != "" {
		t.Fatalf("cache trusted: %q err=%v", got, err)
	}
	live.Info.IsGroup, live.Info.Chat, live.Info.Sender = true, group, lid
	if !f.emitForAck(live) {
		t.Fatal("live message refused")
	}
	h := historySyncWithTextMessages(group, live.Info.Timestamp, "history")
	h.Data.Conversations[0].Messages[0].Message.Participant = proto.String(lid.String())
	if !f.emitForAck(h) {
		t.Fatal("history refused")
	}
	for _, id := range []string{"live", "history"} {
		msg, err := a.db.GetMessage(group.String(), id)
		if err != nil || msg.SenderJID != phone.String() {
			t.Fatalf("sender=%s err=%v", msg.SenderJID, err)
		}
		if got, err := a.db.GroupAuthorLID(msg); err != nil || got != lid.String() {
			t.Fatalf("identity=%s err=%v", got, err)
		}
	}
	live.Info.Sender = types.NewJID("30001", types.HiddenUserServer)
	if !f.emitForAck(live) {
		t.Fatal("redelivery refused")
	}
	msg, err := a.db.GetMessage(group.String(), "live")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GroupAuthorLID(msg); err != nil || got != "" {
		t.Fatalf("conflicting identity=%s err=%v", got, err)
	}
}

type privateHistoryWA struct {
	*fakeWA
	verified  types.JID
	lookupErr error
}

func (w *privateHistoryWA) GetUserInfo(_ context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
	return map[types.JID]types.UserInfo{jids[0]: {LID: w.verified}}, w.lookupErr
}

func TestGroupQuoteAuthorPrivateEchoBeforeLocalSave(t *testing.T) {
	lid := types.NewJID("20001", types.HiddenUserServer)
	phone := ackTestChat()
	stale := types.NewJID("15559999999", types.DefaultUserServer)
	for _, chat := range []types.JID{lid, phone} {
		a := newTestApp(t)
		w := newFakeWA()
		a.wa = w
		w.lids[lid] = stale
		start, err := a.db.NextMessageArrival([]string{chat.String()}, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.RecordSendIntent(WithPrivateReplyChat(t.Context(), chat), lid, "early"); err != nil {
			t.Fatal(err)
		}
		pm := wa.ParsedMessage{Chat: lid, ID: "early", Timestamp: time.Now(), FromMe: true, Text: "private", ReplyToID: "source"}
		if err := a.storeParsedMessage(t.Context(), pm, messageStoreOptions{}); err != nil {
			t.Fatal(err)
		}
		if saved, err := a.db.GetMessage(chat.String(), pm.ID); err != nil || saved.QuotedSenderJID != lid.String() {
			t.Fatalf("early echo in %s: author=%s err=%v", chat, saved.QuotedSenderJID, err)
		}
		if _, err := a.db.GetMessage(stale.String(), pm.ID); err == nil {
			t.Fatal("early echo followed stale mapping")
		}
		arrival, err := a.db.NextMessageArrival([]string{chat.String()}, start.NextCheckpoint, false)
		if err != nil || !arrival.LocalSend {
			t.Fatalf("local echo classified as external: %+v err=%v", arrival, err)
		}
		if chat == phone {
			if err := a.db.MigrateLIDToPN(lid.String(), stale.String()); err != nil {
				t.Fatal(err)
			}
			// Replaying a previously verified send cannot create a new
			// copy in the phone chat suggested by a later mapping.
			if err := a.storeParsedMessage(t.Context(), pm, messageStoreOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.GetMessage(stale.String(), pm.ID); err == nil {
				t.Fatal("resent an archived quote to a new local chat")
			}
			if saved, err := a.db.GetMessage(phone.String(), pm.ID); err != nil || saved.QuotedSenderJID != lid.String() {
				t.Errorf("migration changed author to %s err=%v", saved.QuotedSenderJID, err)
			}
		}
		if err := a.handleStarEvent(t.Context(), &events.Star{ChatJID: lid, MessageID: pm.ID, IsFromMe: true, Timestamp: time.Now(), Action: &waSyncAction.StarAction{Starred: proto.Bool(true)}}); err != nil {
			t.Fatal(err)
		}
		if err := a.handleDeleteForMeEvent(t.Context(), &events.DeleteForMe{ChatJID: lid, MessageID: pm.ID, IsFromMe: true, Timestamp: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if saved, err := a.db.GetMessage(chat.String(), pm.ID); err != nil || !saved.DeletedForMe || !saved.Starred {
			t.Errorf("starred=%v deleted=%v err=%v", saved.Starred, saved.DeletedForMe, err)
		}
	}
}

func TestGroupQuoteAuthorReassignedHistoryUnread(t *testing.T) {
	lid := types.NewJID("20001", types.HiddenUserServer)
	phone := ackTestChat()
	a := newTestApp(t)
	w := &privateHistoryWA{fakeWA: newFakeWA(), verified: types.NewJID("20002", types.HiddenUserServer)}
	a.wa = w
	w.connected, w.lids[lid] = true, phone
	if err := a.RecordSendIntent(WithPrivateReplyChat(t.Context(), phone), lid, "reply"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.UpsertChat(phone.String(), "dm", "Fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetChatUnreadCount(phone.String(), 2); err != nil {
		t.Fatal(err)
	}
	h := historySyncWithTextMessages(lid, time.Now(), "incoming", "reply")
	conv := h.Data.Conversations[0]
	conv.UnreadCount = proto.Uint32(1)
	conv.Messages[1].Message.Key.FromMe = proto.Bool(true)
	if !a.handleHistorySync(t.Context(), SyncOptions{}, h, new(atomic.Int64), new(atomic.Int64), nil) {
		t.Fatal("history replay refused")
	}
	if dm, err := a.db.GetChat(phone.String()); err != nil || dm.UnreadCount != 2 {
		t.Fatalf("snapshot changed other chat unread=%d err=%v", dm.UnreadCount, err)
	}
	if dm, err := a.db.GetChat(lid.String()); err != nil || dm.UnreadCount != 1 {
		t.Errorf("stale alias hid exact LID snapshot unread=%d err=%v", dm.UnreadCount, err)
	}
	if msg, err := a.db.GetMessage(lid.String(), "incoming"); err != nil || msg.SenderJID != lid.String() {
		t.Errorf("misfiled incoming row sender=%s err=%v", msg.SenderJID, err)
	}
	if _, err := a.db.GetMessage(phone.String(), "incoming"); err == nil {
		t.Error("copied incoming message to reassigned phone")
	}
	delete(w.lids, lid)
	h = historySyncWithTextMessages(lid, time.Now().Add(time.Minute), "reply")
	conv = h.Data.Conversations[0]
	conv.Messages[0].Message.Key.FromMe = proto.Bool(true)
	conv.UnreadCount = proto.Uint32(3)
	if !a.handleHistorySync(t.Context(), SyncOptions{}, h, new(atomic.Int64), new(atomic.Int64), nil) {
		t.Fatal("LID history replay refused")
	}
	if dm, err := a.db.GetChat(lid.String()); err != nil || dm.UnreadCount != 3 {
		t.Fatalf("lost exact LID snapshot unread=%d err=%v", dm.UnreadCount, err)
	}
}

func TestGroupQuoteAuthorVerifiedHistoryUnread(t *testing.T) {
	lid := types.NewJID("20001", types.HiddenUserServer)
	phone := ackTestChat()
	a := newTestApp(t)
	w := &privateHistoryWA{fakeWA: newFakeWA(), verified: lid}
	a.wa = w
	w.connected, w.lids[lid] = true, phone
	if err := a.RecordSendIntent(WithPrivateReplyChat(t.Context(), lid), lid, "reply"); err != nil {
		t.Fatal(err)
	}
	h := historySyncWithTextMessages(lid, time.Now(), "reply", "incoming")
	conv := h.Data.Conversations[0]
	conv.UnreadCount = proto.Uint32(1)
	conv.Messages[0].Message.Key.FromMe = proto.Bool(true)
	w.lookupErr = context.DeadlineExceeded
	if a.handleHistorySync(t.Context(), SyncOptions{}, h, new(atomic.Int64), new(atomic.Int64), nil) {
		t.Fatal("acknowledged snapshot after transient alias lookup failure")
	}
	w.lookupErr = nil
	if !a.handleHistorySync(t.Context(), SyncOptions{}, h, new(atomic.Int64), new(atomic.Int64), nil) {
		t.Fatal("history replay refused")
	}
	if dm, err := a.db.GetChat(phone.String()); err != nil || dm.UnreadCount != 1 {
		t.Fatalf("verified chat lost snapshot unread=%d err=%v", dm.UnreadCount, err)
	}
}

func TestGroupQuoteAuthorProtectsPrivateHistoryMigration(t *testing.T) {
	a := newTestApp(t)
	w := &privateHistoryWA{fakeWA: newFakeWA(), verified: types.NewJID("20002", types.HiddenUserServer)}
	w.connected = true
	a.wa = w
	lid := types.NewJID("20001", types.HiddenUserServer)
	phone := ackTestChat()
	w.lids[lid] = phone
	if err := a.db.UpsertChat(lid.String(), "dm", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordSendIntent(WithPrivateReplyChat(t.Context(), lid), lid, "reply"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: lid.String(), MsgID: "reply", FromMe: true, QuotedMsgID: "group-original", QuotedSenderJID: lid.String(), Timestamp: time.Now(), Text: "private"}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.UpsertChat(phone.String(), "dm", "Other", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetChatUnreadCount(phone.String(), 2); err != nil {
		t.Fatal(err)
	}
	for _, chat := range []types.JID{lid, phone} {
		pm := wa.ParsedMessage{Chat: chat, FromMe: true, ID: "reply", Text: "private", Timestamp: time.Now(), ReplyToID: "group-original", ReplyToSenderJID: lid.String()}
		for _, history := range []bool{true, false} {
			if err := a.storeParsedMessage(t.Context(), pm, messageStoreOptions{historySync: history, skipOwnReadMark: history}); err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.GetMessage(phone.String(), "reply"); err == nil {
				t.Fatal("replayed quote in unverified chat")
			}
			if saved, err := a.db.GetMessage(lid.String(), "reply"); err != nil || saved.QuotedSenderJID != lid.String() {
				t.Fatalf("wrong quote author=%s err=%v", saved.QuotedSenderJID, err)
			}
			if dm, err := a.db.GetChat(phone.String()); err != nil || dm.UnreadCount != 2 {
				t.Fatalf("other chat unread=%d err=%v", dm.UnreadCount, err)
			}
		}
		h := historySyncWithTextMessages(chat, time.Now(), "reply")
		conv := h.Data.Conversations[0]
		conv.UnreadCount = proto.Uint32(0)
		conv.Messages[0].Message.Key.FromMe = proto.Bool(true)
		if !a.handleHistorySync(t.Context(), SyncOptions{}, h, new(atomic.Int64), new(atomic.Int64), nil) {
			t.Fatal("history replay refused")
		}
		if dm, err := a.db.GetChat(phone.String()); err != nil || dm.UnreadCount != 2 {
			t.Fatalf("snapshot changed other chat unread=%d err=%v", dm.UnreadCount, err)
		}
	}
	for _, pm := range []wa.ParsedMessage{
		{Chat: lid, FromMe: true, ID: "other"},
		{Chat: phone, FromMe: false, ID: "reply"},
	} {
		if got, author, err := a.storedMessageChat(t.Context(), pm.Chat, pm.FromMe, pm.ID); err != nil || author != "" || got != phone {
			t.Fatalf("unrelated message redirected to %v err=%v", got, err)
		}
	}
	// A replay with no quoted participant must still match the original
	// outgoing message when the cache now names another account.
	delete(w.lids, lid)
	w.lids[types.NewJID("20002", types.HiddenUserServer)] = phone
	echo := wa.ParsedMessage{Chat: phone, FromMe: true, ID: "reply", Timestamp: time.Now(), Text: "private"}
	if err := a.storeParsedMessage(t.Context(), echo, messageStoreOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.GetMessage(phone.String(), "reply"); err == nil {
		t.Error("quote-less echo followed a reassigned number")
	}
	delete(w.lids, types.NewJID("20002", types.HiddenUserServer))
	w.lids[lid] = phone
	if err := a.db.MarkMessageRevoked(lid.String(), "reply"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.PurgeMessage(lid.String(), "reply"); err != nil {
		t.Fatal(err)
	}
	echo.Chat = lid
	if err := a.storeParsedMessage(t.Context(), echo, messageStoreOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.GetMessage(phone.String(), "reply"); err == nil {
		t.Error("purged private reply reappeared in phone chat")
	}
	for _, tc := range []struct {
		connected      bool
		verified, chat types.JID
	}{
		{false, lid, lid},
		{true, types.NewJID("20002", types.HiddenUserServer), lid},
		{true, lid, phone},
	} {
		w.connected, w.verified = tc.connected, tc.verified
		if err := a.migrateHistoricalLIDs(t.Context()); err != nil {
			t.Fatal(err)
		}
		if saved, err := a.db.GetMessage(tc.chat.String(), "reply"); err != nil || saved.Text != "" {
			t.Fatalf("purged reply in %s: %q err=%v", tc.chat, saved.Text, err)
		}
		if chat, author, err := a.db.PrivateReplyDestination("reply"); err != nil || chat != tc.chat.String() || author != lid.String() {
			t.Fatalf("private destination %s / %s err=%v", chat, author, err)
		}
	}
}
