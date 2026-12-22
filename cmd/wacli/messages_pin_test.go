package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

func TestPinSecondsAcceptsWhatsAppDurationsOnly(t *testing.T) {
	for in, want := range map[string]uint32{"24h": 86400, "7d": 604800, "30d": 2592000} {
		got, err := pinSeconds(in, false)
		if err != nil || got != want {
			t.Fatalf("pinSeconds(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := pinSeconds("1h", false); err == nil {
		t.Fatal("pinSeconds accepted a duration WhatsApp does not offer")
	}
	if got, err := pinSeconds("bogus", true); err != nil || got != 0 {
		t.Fatalf("unpin should ignore --for, got %d, %v", got, err)
	}
}

func TestBuildPinMessageForOwnGroupMessage(t *testing.T) {
	chat := types.NewJID("120363000000000000", types.GroupServer)
	now := time.UnixMilli(1797469962000)
	msg, err := buildPinMessage(store.Message{MsgID: "3EB0OWN", FromMe: true, SenderJID: "15550000001@s.whatsapp.net"}, chat, false, 604800, now)
	if err != nil {
		t.Fatal(err)
	}
	pin := msg.GetPinInChatMessage()
	if pin.GetType() != waE2E.PinInChatMessage_PIN_FOR_ALL {
		t.Fatalf("type = %v", pin.GetType())
	}
	key := pin.GetKey()
	if key.GetRemoteJID() != chat.String() || key.GetID() != "3EB0OWN" || !key.GetFromMe() || key.Participant != nil {
		t.Fatalf("key = %+v", key)
	}
	if pin.GetSenderTimestampMS() != now.UnixMilli() {
		t.Fatalf("timestamp = %d", pin.GetSenderTimestampMS())
	}
	if msg.GetMessageContextInfo().GetMessageAddOnDurationInSecs() != 604800 {
		t.Fatalf("duration = %d", msg.GetMessageContextInfo().GetMessageAddOnDurationInSecs())
	}
}

func TestBuildPinMessageNamesOtherAuthorInGroup(t *testing.T) {
	chat := types.NewJID("120363000000000000", types.GroupServer)
	msg, err := buildPinMessage(store.Message{MsgID: "ABC", SenderJID: "15550000002:3@s.whatsapp.net"}, chat, false, 86400, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key := msg.GetPinInChatMessage().GetKey()
	if key.GetFromMe() || key.GetParticipant() != "15550000002@s.whatsapp.net" {
		t.Fatalf("key = %+v", key)
	}
}

func TestBuildUnpinMessageHasNoDuration(t *testing.T) {
	chat := types.NewJID("15550000002", types.DefaultUserServer)
	msg, err := buildPinMessage(store.Message{MsgID: "ABC", SenderJID: "15550000002@s.whatsapp.net"}, chat, true, 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pin := msg.GetPinInChatMessage()
	if pin.GetType() != waE2E.PinInChatMessage_UNPIN_FOR_ALL || msg.MessageContextInfo != nil {
		t.Fatalf("unpin = %+v", msg)
	}
	if pin.GetKey().Participant != nil {
		t.Fatalf("direct chat key must not name a participant: %+v", pin.GetKey())
	}
}

func TestPinDelegateErrorExplainsOldSync(t *testing.T) {
	err := explainPinDelegateError(errors.New(`unsupported send kind "pin_message"`))
	if err == nil || !strings.Contains(err.Error(), "restart `wacli sync`") {
		t.Fatalf("err = %v", err)
	}
}

func TestPinRejectsUnknownSenderOrDuration(t *testing.T) {
	chat := types.NewJID("123", types.GroupServer)
	for _, sender := range []string{"", "malformed", chat.String()} {
		if _, err := buildPinMessage(store.Message{MsgID: "id", SenderJID: sender}, chat, false, 86400, time.Now()); err == nil {
			t.Errorf("accepted sender %q", sender)
		}
	}
	if validPinDuration(false, 1) || validPinDuration(true, 86400) || !validPinDuration(true, 0) || !validPinDuration(false, 604800) {
		t.Fatal("delegate accepted an invalid pin or refused a valid one")
	}
}
