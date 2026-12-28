package main

import (
	"context"
	"testing"
	"time"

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
