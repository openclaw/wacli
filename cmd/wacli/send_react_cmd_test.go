package main

import (
	"database/sql"
	"io"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow"
	sqlstore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestReactionTargetDirect(t *testing.T) {
	chat, sender, err := reactionTarget("+15551234567", "")
	if err != nil {
		t.Fatalf("reactionTarget: %v", err)
	}
	if chat.String() != "15551234567@s.whatsapp.net" {
		t.Fatalf("chat = %q", chat.String())
	}
	if !sender.IsEmpty() {
		t.Fatalf("sender = %q, want empty", sender.String())
	}
}

func TestReactionTargetGroupRequiresSender(t *testing.T) {
	_, _, err := reactionTarget("12345@g.us", "")
	if err == nil || !strings.Contains(err.Error(), "--sender is required") {
		t.Fatalf("expected sender error, got %v", err)
	}
}

func TestReactionTargetGroupSender(t *testing.T) {
	chat, sender, err := reactionTarget("12345@g.us", "+15551234567")
	if err != nil {
		t.Fatalf("reactionTarget: %v", err)
	}
	if chat.Server != types.GroupServer {
		t.Fatalf("chat = %q, want group", chat.String())
	}
	if sender.String() != "15551234567@s.whatsapp.net" {
		t.Fatalf("sender = %q", sender.String())
	}
}

type fakeReactionStore map[string]store.Message

func (f fakeReactionStore) GetMessage(chatJID, msgID string) (store.Message, error) {
	if m, ok := f[chatJID+"/"+msgID]; ok {
		return m, nil
	}
	return store.Message{}, sql.ErrNoRows
}

// A reaction to the other person's message in a direct chat, sent without --sender, must not be
// keyed as the reactor's own message: WhatsApp accepts it, but no client can match it.
func TestDirectReactionSenderUsesStoredSender(t *testing.T) {
	chat := types.NewJID("15551234567", types.DefaultUserServer)
	db := fakeReactionStore{
		chat.String() + "/THEIRS": {ChatJID: chat.String(), MsgID: "THEIRS", SenderJID: chat.String()},
		chat.String() + "/MINE":   {ChatJID: chat.String(), MsgID: "MINE", FromMe: true},
	}
	var warn strings.Builder
	if got := directReactionSender(db, chat, types.EmptyJID, "THEIRS", &warn); got != chat {
		t.Fatalf("their message: sender = %q, want %q", got, chat)
	}
	if got := directReactionSender(db, chat, types.EmptyJID, "MINE", &warn); !got.IsEmpty() {
		t.Fatalf("own message: sender = %q, want empty", got)
	}
	if warn.Len() != 0 {
		t.Fatalf("unexpected warning: %q", warn.String())
	}
	if got := directReactionSender(db, chat, types.EmptyJID, "UNKNOWN", &warn); !got.IsEmpty() || !strings.Contains(warn.String(), "not in the local store") {
		t.Fatalf("unknown target: sender = %q, warning %q", got, warn.String())
	}
	explicit := types.NewJID("15550000000", types.DefaultUserServer)
	if got := directReactionSender(db, chat, explicit, "THEIRS", &warn); got != explicit {
		t.Fatalf("explicit sender overridden: %q", got)
	}
	group := types.NewJID("12345", types.GroupServer)
	if got := directReactionSender(db, group, types.EmptyJID, "THEIRS", &warn); !got.IsEmpty() {
		t.Fatalf("group: sender = %q, want empty", got)
	}
}

// The key whatsmeow builds from that sender marks the target as someone else's.
func TestDirectReactionKeyIsNotFromMe(t *testing.T) {
	chat := types.NewJID("15551234567", types.DefaultUserServer)
	db := fakeReactionStore{chat.String() + "/THEIRS": {ChatJID: chat.String(), MsgID: "THEIRS", SenderJID: chat.String()}}
	sender := directReactionSender(db, chat, types.EmptyJID, "THEIRS", io.Discard)
	own := types.NewJID("15559990000", types.DefaultUserServer)
	cli := whatsmeow.NewClient(&sqlstore.Device{ID: &own}, nil)
	key := cli.BuildReaction(chat, sender, "THEIRS", "✅").GetReactionMessage().GetKey()
	if key.GetFromMe() {
		t.Fatalf("reaction key FromMe = true for the other person's message")
	}
}
