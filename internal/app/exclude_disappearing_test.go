package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// disappearingKinds builds the ways WhatsApp marks a message as disappearing or view-once.
func disappearingKinds() map[string]*waE2E.Message {
	timer := &waE2E.ContextInfo{Expiration: proto.Uint32(86400)}
	return map[string]*waE2E.Message{
		"ephemeral wrapper": {EphemeralMessage: &waE2E.FutureProofMessage{Message: textMessage("secret")}},
		"view once": {ViewOnceMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
			ImageMessage: &waE2E.ImageMessage{Caption: proto.String("secret"), Mimetype: proto.String("image/jpeg")}}}},
		"view once v2":        {ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: textMessage("secret")}},
		"chat timer on text":  {ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("secret"), ContextInfo: timer}},
		"chat timer on image": {ImageMessage: &waE2E.ImageMessage{Caption: proto.String("secret"), ContextInfo: timer}},
	}
}

func waParseLive(evt *events.Message) wa.ParsedMessage { return wa.ParseLiveMessage(evt) }

func historyData(chat types.JID, msgs ...*waHistorySync.HistorySyncMsg) *waHistorySync.HistorySync {
	return &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_FULL.Enum(),
		Conversations: []*waHistorySync.Conversation{{ID: proto.String(chat.String()), Messages: msgs}}}
}

func TestDisappearingMessagesAreMarkedByParsing(t *testing.T) {
	chat := types.JID{User: "5551230000", Server: types.DefaultUserServer}
	for name, m := range disappearingKinds() {
		evt := (&events.Message{Info: liveMessage(chat, "d-"+name, false, ownReadBase, nil).Info, RawMessage: m}).UnwrapRaw()
		if pm := waParseLive(evt); !pm.Disappearing {
			t.Fatalf("%s: not marked disappearing", name)
		}
	}
	plain := (&events.Message{Info: liveMessage(chat, "p", false, ownReadBase, nil).Info, RawMessage: textMessage("hello")}).UnwrapRaw()
	if waParseLive(plain).Disappearing {
		t.Fatal("an ordinary message was marked disappearing")
	}
}

func TestExcludeDisappearingStoresNothingLiveOrHistory(t *testing.T) {
	chat := types.JID{User: "5551230000", Server: types.DefaultUserServer}
	for name, m := range disappearingKinds() {
		for _, exclude := range []bool{true, false} {
			a := newTestApp(t)
			a.wa = newFakeWA()
			id := "x1"
			var stored atomic.Int64
			evt := (&events.Message{Info: liveMessage(chat, id, false, ownReadBase, nil).Info, RawMessage: m}).UnwrapRaw()
			a.handleLiveSyncMessage(context.Background(), SyncOptions{ExcludeDisappearing: exclude}, evt, &stored, func(string, string) {}, nil)
			_, err := a.db.GetMessage(chat.String(), id)
			if exclude && err == nil {
				t.Fatalf("%s: live message was stored despite --exclude-disappearing", name)
			}
			if !exclude && err != nil {
				t.Fatalf("%s: without the option the message must still be stored: %v", name, err)
			}
		}
	}
	a := newTestApp(t)
	a.wa = newFakeWA()
	hist := historyMessage(chat, "h1", false, ownReadBase, "secret")
	hist.Message.Message = disappearingKinds()["ephemeral wrapper"]
	keep := historyMessage(chat, "h2", false, ownReadBase, "ordinary")
	var stored, last atomic.Int64
	a.handleHistorySync(context.Background(), SyncOptions{ExcludeDisappearing: true}, &events.HistorySync{Data: historyData(chat, hist, keep)}, &stored, &last, func(string, string) {})
	if _, err := a.db.GetMessage(chat.String(), "h1"); err == nil {
		t.Fatal("history: disappearing message was stored")
	}
	if _, err := a.db.GetMessage(chat.String(), "h2"); err != nil {
		t.Fatalf("history: ordinary message must be stored: %v", err)
	}
}

func TestExcludeDisappearingDropsEditsAndRevokesOfUnstoredMessages(t *testing.T) {
	chat := types.JID{User: "5551230000", Server: types.DefaultUserServer}
	key := &waCommon.MessageKey{ID: proto.String("gone1"), RemoteJID: proto.String(chat.String())}
	edit := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: key,
		EditedMessage: textMessage("edited secret")}}
	revoke := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: key}}
	for name, m := range map[string]*waE2E.Message{"edit": edit, "revoke": revoke} {
		a := newTestApp(t)
		a.wa = newFakeWA()
		var stored atomic.Int64
		evt := (&events.Message{Info: liveMessage(chat, "mut-"+name, false, ownReadBase, nil).Info, RawMessage: m}).UnwrapRaw()
		a.handleLiveSyncMessage(context.Background(), SyncOptions{ExcludeDisappearing: true}, evt, &stored, func(string, string) {}, nil)
		if _, err := a.db.GetMessage(chat.String(), "gone1"); err == nil {
			t.Fatalf("%s of an unstored message was persisted", name)
		}
	}
	// A stored message can still be edited.
	a := newTestApp(t)
	a.wa = newFakeWA()
	feedLive(t, a, liveMessage(chat, "gone1", false, ownReadBase, textMessage("original")))
	var stored atomic.Int64
	evt := (&events.Message{Info: liveMessage(chat, "e2", false, ownReadBase, nil).Info, RawMessage: edit}).UnwrapRaw()
	a.handleLiveSyncMessage(context.Background(), SyncOptions{ExcludeDisappearing: true}, evt, &stored, func(string, string) {}, nil)
	m, err := a.db.GetMessage(chat.String(), "gone1")
	if err != nil || m.Text != "edited secret" {
		t.Fatalf("edit of a stored message lost: %v %+v", err, m)
	}
}

func ephemeralWrap(m *waE2E.Message) *waE2E.Message {
	return &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: m}}
}

// A live encrypted edit that arrived in an ephemeral envelope must not be applied even though its target is stored: the
// decrypted replacement event no longer carries the envelope flag.
func TestExcludeDisappearingLiveEncryptedEditKeepsEnvelopeVerdict(t *testing.T) {
	chat := types.JID{User: "123", Server: types.DefaultUserServer}
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	feedLive(t, a, liveMessage(chat, "orig", false, ownReadBase, textMessage("original body")))
	f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("secret edit"), nil }
	evt := (&events.Message{Info: liveMessage(chat, "edit-evt", false, ownReadBase, nil).Info, RawMessage: ephemeralWrap(secretEditEnvelope(chat, "orig"))}).UnwrapRaw()
	var stored atomic.Int64
	a.handleLiveSyncMessage(context.Background(), SyncOptions{}, evt, &stored, func(string, string) {}, nil)
	if m, err := a.db.GetMessage(chat.String(), "orig"); err != nil || m.Text != "secret edit" {
		t.Fatalf("control: without the option the edit must apply (otherwise this test proves nothing): %v %+v", err, m)
	}
	a = newTestApp(t)
	f = newFakeWA()
	a.wa = f
	f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("secret edit"), nil }
	feedLive(t, a, liveMessage(chat, "orig", false, ownReadBase, textMessage("original body")))
	a.handleLiveSyncMessage(context.Background(), SyncOptions{ExcludeDisappearing: true}, evt, &stored, func(string, string) {}, nil)
	m, err := a.db.GetMessage(chat.String(), "orig")
	if err != nil || m.Text != "original body" || m.Edited {
		t.Fatalf("ephemeral encrypted edit was applied: %v %+v", err, m)
	}
}

// A history encrypted edit is only recognisable after decryption, so the decision must be made on the decrypted message, and the
// envelope's own verdict must survive the replacement.
func TestExcludeDisappearingHistoryEncryptedEdits(t *testing.T) {
	chat := types.JID{User: "123", Server: types.DefaultUserServer}
	for name, env := range map[string]*waE2E.Message{"ordinary envelope, target not stored": secretEditEnvelope(chat, "never-stored"),
		"ephemeral envelope, target stored": ephemeralWrap(secretEditEnvelope(chat, "orig"))} {
		a := newTestApp(t)
		f := newFakeWA()
		a.wa = f
		feedLive(t, a, liveMessage(chat, "orig", false, ownReadBase, textMessage("original body")))
		f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("secret edit"), nil }
		hist := historyMessage(chat, "edit-evt", false, ownReadBase.Add(time.Minute), "")
		hist.Message.Message = env
		var stored, last atomic.Int64
		a.handleHistorySync(context.Background(), SyncOptions{ExcludeDisappearing: true}, &events.HistorySync{Data: historyData(chat, hist)}, &stored, &last, func(string, string) {})
		if m, err := a.db.GetMessage(chat.String(), "orig"); err != nil || m.Text != "original body" {
			t.Fatalf("%s: edit was persisted: %v %+v", name, err, m)
		}
		if _, err := a.db.GetMessage(chat.String(), "never-stored"); err == nil {
			t.Fatalf("%s: orphan row created", name)
		}
	}
}

// Expiration on content reached through a supported wrapper (not the outermost message) still marks the message.
func TestExcludeDisappearingFindsExpirationInsideWrappers(t *testing.T) {
	chat := types.JID{User: "5551230000", Server: types.DefaultUserServer}
	timer := &waE2E.ContextInfo{Expiration: proto.Uint32(86400)}
	inner := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("secret"), ContextInfo: timer}}
	wrapped := map[string]*waE2E.Message{
		"associated child": {AssociatedChildMessage: &waE2E.FutureProofMessage{Message: inner}},
		"edited message":   {EditedMessage: &waE2E.FutureProofMessage{Message: inner}},
		"device sent":      {DeviceSentMessage: &waE2E.DeviceSentMessage{DestinationJID: proto.String(chat.String()), Message: inner}},
		"protocol edit": {ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key: &waCommon.MessageKey{ID: proto.String("t")}, EditedMessage: inner}},
	}
	for name, m := range wrapped {
		evt := (&events.Message{Info: liveMessage(chat, "w", false, ownReadBase, nil).Info, RawMessage: m}).UnwrapRaw()
		if !waParseLive(evt).Disappearing {
			t.Fatalf("%s: expiration inside the wrapper was missed", name)
		}
	}
}
