package main

import (
	"context"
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
func TestResolveReactionTargetUsesStoredSender(t *testing.T) {
	ctx := context.Background()
	chat := types.NewJID("15551234567", types.DefaultUserServer)
	lid := types.NewJID("987654321", types.HiddenUserServer)
	resolver := outboundTextResolverStub{lid: lid, pn: chat}
	db := fakeReactionStore{
		chat.String() + "/THEIRS": {ChatJID: chat.String(), MsgID: "THEIRS", SenderJID: chat.String()},
		chat.String() + "/MINE":   {ChatJID: chat.String(), MsgID: "MINE", FromMe: true},
	}
	resolve := func(to, sender, id string, warn io.Writer) (types.JID, types.JID) {
		t.Helper()
		c, s, err := resolveReactionTarget(ctx, db, resolver, to, sender, id, warn)
		if err != nil {
			t.Fatalf("resolveReactionTarget(%s, %q, %s): %v", to, sender, id, err)
		}
		return c, s
	}
	var warn strings.Builder
	if _, got := resolve(chat.String(), "", "THEIRS", &warn); got != chat {
		t.Fatalf("their message: sender = %q, want %q", got, chat)
	}
	// The store keys direct chats by phone number; a LID --to still finds the target.
	if c, got := resolve(lid.String(), "", "THEIRS", &warn); got.IsEmpty() || c != lid {
		t.Fatalf("their message via LID: chat %q sender %q, want chat %q and a sender", c, got, lid)
	}
	if _, got := resolve(chat.String(), "", "MINE", &warn); !got.IsEmpty() {
		t.Fatalf("own message: sender = %q, want empty", got)
	}
	if warn.Len() != 0 {
		t.Fatalf("unexpected warning: %q", warn.String())
	}
	if _, got := resolve(chat.String(), "", "UNKNOWN", &warn); !got.IsEmpty() || !strings.Contains(warn.String(), "not in the local store") {
		t.Fatalf("unknown target: sender = %q, warning %q", got, warn.String())
	}
	if _, got := resolve(chat.String(), "+15550000000", "THEIRS", io.Discard); got.User != "15550000000" {
		t.Fatalf("explicit sender overridden: %q", got)
	}
	if _, _, err := resolveReactionTarget(ctx, db, resolver, "12345@g.us", "", "THEIRS", io.Discard); err == nil {
		t.Fatalf("group without --sender: want the existing error")
	}
}

// The key whatsmeow builds from the resolved sender marks the other person's message as theirs and
// keeps our own message as ours.
func TestResolvedReactionKeyOwnership(t *testing.T) {
	chat := types.NewJID("15551234567", types.DefaultUserServer)
	db := fakeReactionStore{
		chat.String() + "/THEIRS": {ChatJID: chat.String(), MsgID: "THEIRS", SenderJID: chat.String()},
		chat.String() + "/MINE":   {ChatJID: chat.String(), MsgID: "MINE", FromMe: true},
	}
	own := types.NewJID("15559990000", types.DefaultUserServer)
	cli := whatsmeow.NewClient(&sqlstore.Device{ID: &own}, nil)
	for id, wantFromMe := range map[string]bool{"THEIRS": false, "MINE": true} {
		c, sender, err := resolveReactionTarget(context.Background(), db, nil, chat.String(), "", id, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		key := cli.BuildReaction(c, sender, types.MessageID(id), "✅").GetReactionMessage().GetKey()
		if key.GetFromMe() != wantFromMe {
			t.Fatalf("%s: reaction key FromMe = %v, want %v", id, key.GetFromMe(), wantFromMe)
		}
	}
}
