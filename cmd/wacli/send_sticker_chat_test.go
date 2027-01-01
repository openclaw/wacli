package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types"
)

// The lookup before a send answers with the recipient's LID. The displayed chat
// must stay archived while the delivery key still identifies the sticker.
func TestSendStickerKeepsArchiveAndDeliveryKey(t *testing.T) {
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	for _, tc := range []struct {
		name           string
		mapped, stored types.JID
		unnamed        bool
	}{
		{name: "known phone number", mapped: phone, stored: phone},
		{name: "known phone number without a contact name", mapped: phone, stored: phone, unnamed: true},
		{name: "unknown phone number", stored: lid},
		{name: "phone number learned after the chat was stored", mapped: phone, stored: lid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, db, _ := newSendFileFixture(t)
			fake := a.wa.(*fakeSendFileWA)
			fake.mappedChat = tc.mapped
			fake.unnamed = tc.unnamed
			if err := db.UpsertChat(tc.stored.String(), "dm", "Test Chat", time.Now().Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			if err := db.SetChatArchived(tc.stored.String(), true); err != nil {
				t.Fatal(err)
			}

			res, err := sendSticker(context.Background(), a, lid, minimalStickerWebP(t), sendStickerOptions{})
			if err != nil || res.storeWarning != nil {
				t.Fatalf("outcome = %+v, err %v", res, err)
			}
			if fake.wireTarget != lid {
				t.Fatalf("wire target = %s, want %s", fake.wireTarget, lid)
			}
			if msg, err := db.GetMessage(lid.String(), res.id); err != nil || msg.MediaType != "sticker" {
				t.Fatalf("stored sticker = %+v, err %v", msg, err)
			}
			if _, err := db.GetMediaDownloadInfo(lid.String(), res.id); err != nil {
				t.Fatal(err)
			}
			var phones map[string]string
			if !tc.mapped.IsEmpty() {
				phones = map[string]string{lid.String(): phone.String()}
			}
			rows, err := db.ListChatsFiltered(store.ChatListFilter{Query: lid.String(), Limit: 1, LinkedPhones: phones})
			if err != nil || len(rows) != 1 || !rows[0].Archived || rows[0].Name != "Test Chat" {
				t.Fatalf("delivery chat = %+v, err %v", rows, err)
			}
			rows, err = db.ListChatsFiltered(store.ChatListFilter{LinkedPhones: phones})
			chats := resolveStoredChatsWith(t.Context(), fake, rows)
			if err != nil || len(chats) != 1 || chats[0].Name != "Test Chat" || !chats[0].Archived {
				t.Fatalf("chats = %+v, err %v", chats, err)
			}
		})
	}
}

// WhatsApp can keep a contact's name under the LID only.
func TestSendStickerUsesTheContactNameKeptUnderTheLID(t *testing.T) {
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	a, db, _ := newSendFileFixture(t)
	fake := a.wa.(*fakeSendFileWA)
	fake.mappedChat = phone
	fake.unnamed = true
	fake.lidName = "Ana"
	fake.phoneName = "+1***4567"
	if err := db.UpsertChat(phone.String(), "dm", "Old Name", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	res, err := sendSticker(context.Background(), a, lid, minimalStickerWebP(t), sendStickerOptions{})
	if err != nil || res.storeWarning != nil {
		t.Fatalf("outcome = %+v, err %v", res, err)
	}
	if err := db.MigrateLIDToPN(lid.String(), phone.String()); err != nil {
		t.Fatal(err)
	}
	chats, err := db.ListChats("Ana", 10)
	if err != nil || len(chats) != 1 || chats[0].JID != phone.String() {
		t.Fatalf("chats = %+v, err %v", chats, err)
	}
}

func TestSendStickerPrefersSavedNameOverProfileName(t *testing.T) {
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	a, db, _ := newSendFileFixture(t)
	fake := a.wa.(*fakeSendFileWA)
	fake.mappedChat, fake.lidName, fake.phonePush = phone, "Ana Saved", "profile"
	if err := db.UpsertChat(phone.String(), "dm", "Old Name", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	res, err := sendSticker(context.Background(), a, lid, minimalStickerWebP(t), sendStickerOptions{})
	if err != nil || res.storeWarning != nil {
		t.Fatalf("outcome = %+v, err %v", res, err)
	}
	for _, jid := range []types.JID{phone, lid} {
		if c, err := db.GetChat(jid.String()); err != nil || c.Name != "Ana Saved" {
			t.Fatalf("%s = %+v, err %v", jid, c, err)
		}
	}
}

func TestSendStickerPreservesArchiveWithBothAliases(t *testing.T) {
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	for _, tc := range []struct {
		name          string
		first, second types.JID
		pinned, tied  bool
	}{
		{"equal timestamps", lid, phone, false, true},
		{"newer LID", lid, phone, false, false},
		{"newer phone", phone, lid, false, false},
		{"older pinned LID", lid, phone, true, false},
		{"older pinned phone", phone, lid, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, db, _ := newSendFileFixture(t)
			fake := a.wa.(*fakeSendFileWA)
			fake.mappedChat = phone
			now := time.Now()
			firstTS := now.Add(-time.Hour)
			if tc.tied {
				firstTS = now.Add(-2 * time.Hour)
			}
			if tc.pinned {
				firstTS = now.Add(-3 * time.Hour)
			}
			if err := db.UpsertChat(tc.first.String(), "dm", "Test Chat", firstTS); err != nil {
				t.Fatal(err)
			}
			if err := db.UpsertChat(tc.second.String(), "dm", "Test Chat", now.Add(-2*time.Hour)); err != nil {
				t.Fatal(err)
			}
			if err := db.SetChatArchived(tc.first.String(), true); err != nil {
				t.Fatal(err)
			}
			if err := db.SetChatPinned(tc.first.String(), tc.pinned); err != nil {
				t.Fatal(err)
			}
			check := func() {
				t.Helper()
				rows, err := db.ListChatsFiltered(store.ChatListFilter{LinkedPhones: map[string]string{lid.String(): phone.String()}})
				if err != nil {
					t.Fatal(err)
				}
				chats := resolveStoredChatsWith(t.Context(), fake, rows)
				if len(chats) != 1 || !chats[0].Archived || chats[0].Pinned != tc.pinned {
					t.Fatalf("displayed chats = %+v", chats)
				}
			}
			check()
			res, err := sendSticker(t.Context(), a, lid, minimalStickerWebP(t), sendStickerOptions{})
			if err != nil || res.storeWarning != nil {
				t.Fatalf("outcome = %+v, err %v", res, err)
			}
			check()
			if _, err := db.GetMessage(lid.String(), res.id); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A newer phone row must not move the reply away from its quoted message.
func TestSendStickerKeepsReplyContextOnDeliveryChat(t *testing.T) {
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	a, db, _ := newSendFileFixture(t)
	a.wa.(*fakeSendFileWA).mappedChat = phone
	now := time.Now()
	for i, jid := range []types.JID{lid, phone} {
		if err := db.UpsertChat(jid.String(), "dm", "Test Chat", now.Add(time.Duration(i-2)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertMessage(store.UpsertMessageParams{ChatJID: lid.String(), MsgID: "Q", SenderJID: lid.String(), Text: "original line", Timestamp: now.Add(-2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	res, err := sendSticker(t.Context(), a, lid, minimalStickerWebP(t), sendStickerOptions{replyTo: "Q"})
	if err != nil || res.storeWarning != nil {
		t.Fatalf("outcome = %+v, err %v", res, err)
	}
	msgs, err := db.MessageContext(lid.String(), res.id, 1, 0)
	if err != nil || len(msgs) != 2 || msgs[0].MsgID != "Q" || msgs[1].QuotedMsgID != "Q" {
		t.Fatalf("context = %+v, err %v", msgs, err)
	}
}

func TestSendStickerDoesNotRewriteArchiveAction(t *testing.T) {
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	a, db, _ := newSendFileFixture(t)
	a.wa.(*fakeSendFileWA).mappedChat = phone
	now := time.Now()
	for i, jid := range []types.JID{lid, phone} {
		if err := db.UpsertChat(jid.String(), "dm", "Test Chat", now.Add(time.Duration(i-2)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ApplyChatArchive(phone.String(), true, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyChatArchive(lid.String(), false, now); err != nil {
		t.Fatal(err)
	}
	res, err := sendSticker(t.Context(), a, lid, minimalStickerWebP(t), sendStickerOptions{})
	if err != nil || res.storeWarning != nil {
		t.Fatalf("outcome = %+v, err %v", res, err)
	}
	yes := true
	rows, err := db.ListChatsFiltered(store.ChatListFilter{LinkedPhones: map[string]string{lid.String(): phone.String()}, Archived: &yes})
	if err != nil || len(rows) != 0 {
		t.Errorf("archived rows = %+v, err %v", rows, err)
	}
	if err := db.MigrateLIDToPN(lid.String(), phone.String()); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(phone.String()); err != nil || c.Archived {
		t.Fatalf("merged chat = %+v, err %v", c, err)
	}
}

func TestStickerListReflectsLaterPhoneArchive(t *testing.T) {
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &fakeSendFileApp{db: db, wa: &fakeSendFileWA{sentID: "S"}}
	writeTestSessionLIDMap(t, filepath.Join(dir, "session.db"), lid.User, phone.User)
	a.wa.(*fakeSendFileWA).mappedChat = phone
	now := time.Now()
	if err := db.UpsertChat(phone.String(), "dm", "Test Chat", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyChatArchive(phone.String(), true, now); err != nil {
		t.Fatal(err)
	}
	res, err := sendSticker(t.Context(), a, lid, minimalStickerWebP(t), sendStickerOptions{})
	if err != nil || res.storeWarning != nil {
		t.Fatalf("outcome = %+v, err %v", res, err)
	}
	check := func(want bool, flags ...string) {
		t.Helper()
		args := []string{"--store", dir, "--read-only", "--json", "chats", "list", "--query", lid.String(), "--limit", "1"}
		out, stderr, err := runPresenceDelegateHelper(t, append(args, flags...))
		if err != nil || strings.Contains(out, phone.String()) != want {
			t.Fatalf("flags %v: %s %s %v", flags, out, stderr, err)
		}
	}
	check(true, "--archived")
	if err := db.ApplyChatArchive(phone.String(), false, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	check(true, "--no-archived")
	check(false, "--archived")
}

func TestSendStickerRetainsNumericGroupName(t *testing.T) {
	a, db, _ := newSendFileFixture(t)
	a.wa.(*fakeSendFileWA).groupName = "2026*"
	group := types.NewJID("123456", types.GroupServer)
	if err := db.UpsertChat(group.String(), "group", "Old Name", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	res, err := sendSticker(t.Context(), a, group, minimalStickerWebP(t), sendStickerOptions{})
	if err != nil || res.storeWarning != nil {
		t.Fatalf("%+v %v", res, err)
	}
	rows, err := db.ListChats("2026*", 1)
	if err != nil || len(rows) != 1 || rows[0].Name != "2026*" {
		t.Fatalf("group search=%+v err=%v", rows, err)
	}
	t.Logf("send to %s: search=%q", group, rows[0].Name)
}
