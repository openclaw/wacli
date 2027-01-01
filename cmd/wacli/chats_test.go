package main

import (
	"context"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types"
)

type fakeChatResolver struct {
	lidToPN map[types.JID]types.JID
	names   map[types.JID]string
}

func (f fakeChatResolver) ResolveChatName(ctx context.Context, chat types.JID, pushName string) string {
	if name, ok := f.names[chat.ToNonAD()]; ok {
		return name
	}
	return chat.String()
}

func (f fakeChatResolver) ResolveLIDToPN(ctx context.Context, jid types.JID) types.JID {
	if pn, ok := f.lidToPN[jid.ToNonAD()]; ok {
		pn.Device = jid.Device
		return pn
	}
	return jid
}

func (f fakeChatResolver) ResolvePNToLID(ctx context.Context, jid types.JID) types.JID {
	for lid, pn := range f.lidToPN {
		if pn == jid.ToNonAD() {
			lid.Device = jid.Device
			return lid
		}
	}
	return jid
}

func TestResolveStoredChatsMapsLIDRows(t *testing.T) {
	lid := mustParseJID(t, "999123456789@lid")
	pn := mustParseJID(t, "15551234567@s.whatsapp.net")
	resolver := fakeChatResolver{
		lidToPN: map[types.JID]types.JID{lid: pn},
		names:   map[types.JID]string{pn: "Alice"},
	}

	got := resolveStoredChatsWith(context.Background(), resolver, []store.Chat{{
		JID:           lid.String(),
		Kind:          "unknown",
		Name:          lid.String(),
		LastMessageTS: time.Unix(10, 0),
	}})
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1: %+v", len(got), got)
	}
	if got[0].JID != pn.String() || got[0].Kind != "dm" || got[0].Name != "Alice" {
		t.Fatalf("resolved chat = %+v", got[0])
	}
}

func TestResolveStoredChatsMergesMappedDuplicates(t *testing.T) {
	lid := mustParseJID(t, "999123456789@lid")
	pn := mustParseJID(t, "15551234567@s.whatsapp.net")
	resolver := fakeChatResolver{
		lidToPN: map[types.JID]types.JID{lid: pn},
		names:   map[types.JID]string{pn: "Alice"},
	}
	old := time.Unix(10, 0)
	newer := time.Unix(20, 0)

	got := resolveStoredChatsWith(context.Background(), resolver, []store.Chat{
		{JID: lid.String(), Kind: "unknown", Name: lid.String(), LastMessageTS: newer, Unread: true, UnreadCount: 2},
		{JID: pn.String(), Kind: "dm", Name: "", LastMessageTS: old, Unread: true, UnreadCount: 1},
	})
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1: %+v", len(got), got)
	}
	if got[0].JID != pn.String() || got[0].Name != "Alice" || !got[0].LastMessageTS.Equal(newer) || !got[0].Unread || got[0].UnreadCount != 3 {
		t.Fatalf("merged chat = %+v", got[0])
	}
}

func TestResolveStoredChatsKeepsPinnedFirst(t *testing.T) {
	lid := mustParseJID(t, "900000001@lid")
	pn := mustParseJID(t, "12025550101@s.whatsapp.net")
	resolver := fakeChatResolver{lidToPN: map[types.JID]types.JID{lid: pn}}
	const pinned = "120363000000001@g.us"

	got := resolveStoredChatsWith(context.Background(), resolver, []store.Chat{
		{JID: pinned, Pinned: true, LastMessageTS: time.Unix(10, 0)},
		{JID: lid.String(), LastMessageTS: time.Unix(20, 0)},
	})
	if len(got) != 2 || got[0].JID != pinned || got[1].JID != pn.String() {
		t.Fatalf("want pinned chat first, then resolved chat; got %+v", got)
	}
}

func TestChatFlagsString(t *testing.T) {
	got := chatFlagsString(store.Chat{Pinned: true, Archived: true, MutedUntil: -1, Unread: true})
	if got != "pinned,archived,muted,unread" {
		t.Fatalf("flags = %q", got)
	}
	got = chatFlagsString(store.Chat{Unread: true, UnreadCount: 1})
	if got != "unread:1" {
		t.Fatalf("flags = %q", got)
	}
	got = chatFlagsString(store.Chat{Unread: true, UnreadCount: 3})
	if got != "unread:3" {
		t.Fatalf("flags = %q", got)
	}
	if err := validateBoolFilter("archived", true, true); err == nil {
		t.Fatal("expected mutually exclusive filter error")
	}
	if err := validateBoolFilter("archived", true, false); err != nil {
		t.Fatalf("unexpected filter error: %v", err)
	}
}

func TestSelectedDevicePairFoldsWithoutSDKMapping(t *testing.T) {
	const phone, lid = "15550000000@s.whatsapp.net", "777111@lid"
	resolver := selectedChatResolver{fakeChatResolver{}, map[string]string{lid: phone}}
	got := resolveStoredChatsWith(t.Context(), resolver, []store.Chat{{JID: lid, Name: "Me"}, {JID: phone, Name: "Me"}})
	if len(got) != 1 || got[0].JID != phone {
		t.Fatalf("self chat=%+v", got)
	}
}
