package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	var warn strings.Builder
	resolve := func(to, sender, id string) (types.JID, types.JID) {
		t.Helper()
		c, s, w, err := resolveReactionTarget(ctx, db, resolver, to, sender, id)
		if err != nil {
			t.Fatalf("resolveReactionTarget(%s, %q, %s): %v", to, sender, id, err)
		}
		warn.WriteString(w)
		return c, s
	}
	if _, got := resolve(chat.String(), "", "THEIRS"); got != chat {
		t.Fatalf("their message: sender = %q, want %q", got, chat)
	}
	// The store keys direct chats by phone number; a LID --to still finds the target.
	if c, got := resolve(lid.String(), "", "THEIRS"); got.IsEmpty() || c != lid {
		t.Fatalf("their message via LID: chat %q sender %q, want chat %q and a sender", c, got, lid)
	}
	if _, got := resolve(chat.String(), "", "MINE"); !got.IsEmpty() {
		t.Fatalf("own message: sender = %q, want empty", got)
	}
	if warn.Len() != 0 {
		t.Fatalf("unexpected warning: %q", warn.String())
	}
	if _, got := resolve(chat.String(), "", "UNKNOWN"); !got.IsEmpty() || !strings.Contains(warn.String(), "not in the local store") {
		t.Fatalf("unknown target: sender = %q, warning %q", got, warn.String())
	}
	if _, got := resolve(chat.String(), "+15550000000", "THEIRS"); got.User != "15550000000" {
		t.Fatalf("explicit sender overridden: %q", got)
	}
	if _, _, _, err := resolveReactionTarget(ctx, db, resolver, "12345@g.us", "", "THEIRS"); err == nil {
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
		c, sender, _, err := resolveReactionTarget(context.Background(), db, nil, chat.String(), "", id)
		if err != nil {
			t.Fatal(err)
		}
		key := cli.BuildReaction(c, sender, types.MessageID(id), "✅").GetReactionMessage().GetKey()
		if key.GetFromMe() != wantFromMe {
			t.Fatalf("%s: reaction key FromMe = %v, want %v", id, key.GetFromMe(), wantFromMe)
		}
	}
}

// With sync --follow running, the reaction is built in the sync process. A target missing from the
// store must still warn the person who ran the command, not the sync's log.
func TestDelegatedReactionOwnershipWarningRendersInCaller(t *testing.T) {
	_, _, warning, err := resolveReactionTarget(context.Background(), fakeReactionStore{}, nil, "15551234567@s.whatsapp.net", "", "UNKNOWN")
	if err != nil || warning == "" {
		t.Fatalf("want a warning for an unknown target, got %q, %v", warning, err)
	}
	raw, err := json.Marshal(sendDelegateResponse{OK: true, Sent: true, To: "chat", ID: "id1", Target: "UNKNOWN", Reaction: "✅", ReactWarning: warning})
	if err != nil {
		t.Fatal(err)
	}
	var resp sendDelegateResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ReactWarning == "" {
		t.Fatalf("reaction_warning lost across the delegate socket: %s", raw)
	}
	stderr := captureRootStderr(t, func() {
		captureRootStdout(t, func() {
			if err := writeDelegatedSendOutput(&rootFlags{asJSON: true}, "react", resp); err != nil {
				t.Errorf("writeDelegatedSendOutput: %v", err)
			}
		})
	})
	if !strings.Contains(stderr, "warning: reaction target UNKNOWN is not in the local store") || !strings.Contains(stderr, "--sender") {
		t.Fatalf("caller stderr = %q", stderr)
	}
}

type failingReactionStore struct{ err error }

func (f failingReactionStore) GetMessage(string, string) (store.Message, error) {
	return store.Message{}, f.err
}

func TestResolveReactionTargetRejectsLookupFailures(t *testing.T) {
	failure := errors.New("database is locked")
	_, _, warning, err := resolveReactionTarget(context.Background(), failingReactionStore{failure}, nil, "15551234567@s.whatsapp.net", "", "THEIRS")
	if !errors.Is(err, failure) || warning != "" {
		t.Fatalf("lookup failure became a fallback: warning=%q err=%v", warning, err)
	}
}
