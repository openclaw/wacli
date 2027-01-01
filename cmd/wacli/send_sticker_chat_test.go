package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types"
)

// The lookup before a send answers with the recipient's LID. A second chat
// under it would hide that the phone number's chat is archived.
func TestSendStickerKeepsTheRecipientsOneChat(t *testing.T) {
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
			if msg, err := db.GetMessage(tc.stored.String(), res.id); err != nil || msg.MediaType != "sticker" {
				t.Fatalf("stored sticker = %+v, err %v", msg, err)
			}
			chats, err := db.ListChats("", 10)
			if err != nil || len(chats) != 1 || chats[0].Name != "Test Chat" || chats[0].JID != tc.stored.String() || !chats[0].Archived {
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

	res, err := sendSticker(context.Background(), a, lid, minimalStickerWebP(t), sendStickerOptions{})
	if err != nil || res.storeWarning != nil {
		t.Fatalf("outcome = %+v, err %v", res, err)
	}
	chats, err := db.ListChats("Ana", 10)
	if err != nil || len(chats) != 1 || chats[0].JID != phone.String() {
		t.Fatalf("chats = %+v, err %v", chats, err)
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
				rows, err := db.ListChats("", 10)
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
			if _, err := db.GetMessage(tc.first.String(), res.id); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSendStickerAliasReads(t *testing.T) {
	dir := t.TempDir()
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	lid := types.NewJID("20001", types.HiddenUserServer)
	writeTestSessionLIDMap(t, filepath.Join(dir, "session.db"), lid.User, phone.User)
	db, err := store.Open(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	for i, j := range []string{lid.String(), "20002@lid", phone.String()} {
		if err := db.UpsertChat(j, "dm", "Test Chat", now.Add(time.Duration(i-3)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertMessage(store.UpsertMessageParams{ChatJID: lid.String(), MsgID: "Q", SenderJID: lid.String(), Text: "original line", Timestamp: now.Add(-3 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	a := &fakeSendFileApp{db: db, wa: &fakeSendFileWA{sentID: "S", mappedChat: phone}}
	file := minimalStickerWebP(t)
	res, err := sendSticker(t.Context(), a, lid, file, sendStickerOptions{replyTo: "Q"})
	if err != nil || res.storeWarning != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if err := db.MarkMediaDownloaded(phone.String(), res.id, file, now); err != nil {
		t.Fatal(err)
	}
	view, err := app.New(app.Options{StoreDir: dir, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	msg, err := db.GetMessage(phone.String(), res.id)
	if err != nil {
		t.Fatal(err)
	}
	if got := withQuotes(t.Context(), view, view.DB(), []store.Message{msg})[0].QuotedText; got != "original line" {
		t.Errorf("quote = %q", got)
	}
	target := filepath.Join(dir, "out.webp")
	result, err := downloadExactMedia(t.Context(), &rootFlags{storeDir: dir, readOnly: true}, lid.String(), res.id, target, false, 1<<20)
	if err != nil || result.Source != "cache" {
		t.Errorf("read-only download = %+v %v", result, err)
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != string(want) {
		t.Errorf("wrong sticker output: %v", err)
	}
	owner, err := app.New(app.Options{StoreDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	result, err = executeExactMediaDownload(t.Context(), owner, lid.String(), res.id, false, 1<<20)
	if err != nil || result.Chat != lid.String() || result.Source != "cache" {
		t.Errorf("owner download = %+v %v", result, err)
	}
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{"--store", dir, "--read-only", "--json", "chats", "list", "--query", "@lid", "--limit", "1"})
	if err != nil || !strings.Contains(stdout, phone.String()) || !strings.Contains(stdout, msg.Timestamp.UTC().Format(time.RFC3339)) {
		t.Errorf("chat search = %s %s %v", stdout, stderr, err)
	}
}
