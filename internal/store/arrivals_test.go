package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestArrivalsOnlyFirstInsertAndLocalProvenance(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	chats := []string{chat}
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	base, err := d.NextMessageArrival(chats, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.RecordLocalSendIntent(context.Background(), chat, "local"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"local", "phone"} {
		if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: id, Timestamp: time.Now(), FromMe: true, Text: id}); err != nil {
			t.Fatal(err)
		}
	}
	next, err := d.NextMessageArrival(chats, base.NextCheckpoint, true)
	if err != nil || next.Message == nil || next.Message.MsgID != "phone" || next.LocalSend {
		t.Fatalf("next=%+v %v", next, err)
	}
	if err := d.UpdateMessageText(chat, "phone", "edited"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "phone", Timestamp: time.Now(), Text: "duplicate"}); err != nil {
		t.Fatal(err)
	}
	none, err := d.NextMessageArrival(chats, next.NextCheckpoint, true)
	if err != nil || none.Message != nil {
		t.Fatalf("update emitted=%+v %v", none, err)
	}
	readOnly, err := OpenReadOnly(d.path)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	if _, err := readOnly.NextMessageArrival(chats, none.NextCheckpoint, true); err != nil {
		t.Fatal(err)
	}
}

func TestArrivalCheckpointValidationAndRetention(t *testing.T) {
	d := openTestDB(t)
	chats := []string{"123@s.whatsapp.net"}
	base, err := d.NextMessageArrival(chats, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.NextMessageArrival([]string{"other@s.whatsapp.net"}, base.NextCheckpoint, false); err == nil {
		t.Fatal("accepted changed filter")
	}
	if err := d.UpsertChatMetadata(chats[0], "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chats[0], MsgID: "m", Timestamp: time.Now(), Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.sql.Exec(`DELETE FROM message_arrivals`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.NextMessageArrival(chats, base.NextCheckpoint, false); err == nil {
		t.Fatal("accepted expired cursor")
	}
}

func TestArrivalIdentityMergeDeduplicatesAndPreservesProvenance(t *testing.T) {
	for _, local := range []bool{false, true} {
		t.Run(fmt.Sprint(local), func(t *testing.T) {
			d := openTestDB(t)
			lid, pn := "123@lid", "456@s.whatsapp.net"
			base, err := d.NextMessageArrival([]string{pn}, "", local)
			if err != nil {
				t.Fatal(err)
			}
			for _, chat := range []string{lid, pn} {
				if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
					t.Fatal(err)
				}
				if local && chat == pn {
					if err := d.RecordLocalSendIntent(context.Background(), pn, "m"); err != nil {
						t.Fatal(err)
					}
				}
				if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Now(), FromMe: true, Text: "hello"}); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.MigrateLIDToPN(lid, pn); err != nil {
				t.Fatal(err)
			}
			next, err := d.NextMessageArrival([]string{pn}, base.NextCheckpoint, local)
			if err != nil {
				t.Fatal(err)
			}
			if local {
				if next.Message != nil {
					t.Fatalf("local echo escaped filter: %+v", next)
				}
				return
			}
			if next.Message == nil {
				t.Fatal("arrival lost")
			}
			next, err = d.NextMessageArrival([]string{pn}, next.NextCheckpoint, false)
			if err != nil || next.Message != nil {
				t.Fatalf("duplicate arrival: %+v %v", next, err)
			}
		})
	}
}

func TestArrivalLateAliasMappingAndIncomingCollision(t *testing.T) {
	d := openTestDB(t)
	lid, pn := "123@lid", "456@s.whatsapp.net"
	if err := d.RecordLocalSendIntent(context.Background(), lid, "m"); err != nil {
		t.Fatal(err)
	}
	if err := d.ReconcileLocalSendIntent(context.Background(), lid, pn, "m"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertChatMetadata(pn, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	base, err := d.NextMessageArrival([]string{pn}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "m", Timestamp: time.Now(), FromMe: true, Text: "echo"}); err != nil {
		t.Fatal(err)
	}
	next, err := d.NextMessageArrival([]string{pn}, base.NextCheckpoint, true)
	if err != nil || next.Message != nil {
		t.Fatalf("mapped echo escaped: %+v %v", next, err)
	}
	if err := d.RecordLocalSendIntent(context.Background(), pn, "collision"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "collision", Timestamp: time.Now(), Text: "received"}); err != nil {
		t.Fatal(err)
	}
	next, err = d.NextMessageArrival([]string{pn}, next.NextCheckpoint, true)
	if err != nil || next.Message == nil || next.Message.MsgID != "collision" {
		t.Fatalf("incoming collision excluded: %+v %v", next, err)
	}
}
