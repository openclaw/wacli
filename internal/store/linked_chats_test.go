package store

import (
	"testing"
	"time"
)

func TestLinkedChatSettingsAndLimit(t *testing.T) {
	db := openTestDB(t)
	const lid, phone, group = "777111@lid", "15550000001@s.whatsapp.net", "10@g.us"
	for i, jid := range []string{group, phone, lid} {
		if err := db.UpsertChat(jid, "dm", "name", time.Unix(int64(i+1), 0)); err != nil {
			t.Fatal(err)
		}
	}
	for _, jid := range []string{group, phone} {
		if err := db.SetChatArchived(jid, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetChatMutedUntil(lid, -1); err != nil {
		t.Fatal(err)
	}
	yes := true
	f := ChatListFilter{LinkedPhones: map[string]string{lid: phone}, Limit: 2, Archived: &yes}
	rows, err := db.ListChatsFiltered(f)
	if err != nil || len(rows) < 2 || rows[len(rows)-1].JID != group {
		t.Errorf("missing second conversation: %+v %v", rows, err)
	}
	f.Query = lid
	f.Muted = &yes
	rows, err = db.ListChatsFiltered(f)
	if err != nil || len(rows) != 1 || rows[0].MutedUntil != -1 {
		t.Errorf("lost linked mute: %+v %v", rows, err)
	}

	no := false
	unmuted, err := db.ListChatsFiltered(ChatListFilter{LinkedPhones: f.LinkedPhones, ExactJID: phone, Muted: &no})
	if err != nil || len(unmuted) != 1 || unmuted[0].MutedUntil != 0 {
		t.Fatalf("lost legacy phone unmute: %+v, %v", unmuted, err)
	}
	if err := db.UnmuteLinkedChat(phone, lid); err != nil {
		t.Fatal(err)
	}
	rows, err = db.ListChatsFiltered(f)
	if err != nil || len(rows) != 0 {
		t.Fatalf("unmute: %v, %v", rows, err)
	}
	if err := db.SetChatMutedUntil(lid, -1); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, phone); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(phone); err != nil || c.MutedUntil != 0 {
		t.Fatalf("merged mute = %+v, %v", c, err)
	}
}

func TestLinkedChatsWithoutArchiveSnapshot(t *testing.T) {
	db := openTestDB(t)
	if _, err := db.sql.Exec("ALTER TABLE chats DROP COLUMN archive_snapshot_ms"); err != nil {
		t.Fatal(err)
	}
	const lid, phone = "777111@lid", "15550000001@s.whatsapp.net"
	if err := db.SetChatArchived(phone, true); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertChat(lid, "dm", "Ana", time.Now()); err != nil {
		t.Fatal(err)
	}
	rows, err := db.ListChatsFiltered(ChatListFilter{LinkedPhones: map[string]string{lid: phone}, ExactJID: lid})
	if err != nil || len(rows) != 1 || !rows[0].Archived {
		t.Fatalf("legacy linked chat: %+v, %v", rows, err)
	}
}

func TestLinkedArchivePinAndExpiredPhoneMute(t *testing.T) {
	db := openTestDB(t)
	const phone, lid = "15550000001@s.whatsapp.net", "777111@lid"
	for _, jid := range []string{lid, phone} {
		if err := db.UpsertChat(jid, "dm", "Ana", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetChatMutedUntil(lid, -1); err != nil {
		t.Fatal(err)
	}
	if err := db.SetChatMutedUntil(phone, 12345); err != nil {
		t.Fatal(err)
	}
	if err := db.SetChatPinned(lid, true); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyChatArchive(phone, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	yes := true
	f := ChatListFilter{LinkedPhones: map[string]string{lid: phone}, Archived: &yes, Muted: &yes}
	rows, err := db.ListChatsFiltered(f)
	if err != nil || len(rows) != 1 || rows[0].JID != lid {
		t.Errorf("muted rows=%+v err=%v", rows, err)
	}
	f.Muted = nil
	f.Pinned = &yes
	rows, err = db.ListChatsFiltered(f)
	if err != nil || len(rows) != 0 {
		t.Errorf("stale pin=%+v err=%v", rows, err)
	}
	if err := db.SetChatPinned(phone, true); err != nil {
		t.Fatal(err)
	}
	f.Query = lid
	rows, err = db.ListChatsFiltered(f)
	if err != nil || len(rows) != 1 || !rows[0].Pinned {
		t.Errorf("new pin=%+v err=%v", rows, err)
	}
}

func TestLinkedPinDoesNotReturnOnIncoming(t *testing.T) {
	db := openTestDB(t)
	const phone, lid = "15550000001@s.whatsapp.net", "777111@lid"
	now := time.Now()
	if err := db.SetChatArchiveSetting(true, now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.SetChatPinned(lid, true); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyChatArchive(phone, true, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: phone, MsgID: "incoming", Timestamp: now, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReconcileChatArchiveIncoming(phone, "incoming", now); err != nil {
		t.Fatal(err)
	}
	rows, err := db.ListChatsFiltered(ChatListFilter{LinkedPhones: map[string]string{lid: phone}, ExactJID: lid})
	if err != nil || len(rows) != 1 || rows[0].Archived || rows[0].Pinned {
		t.Fatalf("after incoming: %+v %v", rows, err)
	}
}
