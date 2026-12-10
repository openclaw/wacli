package store

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestReceivedMentionsPreserveOrderAndFreshness(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	original := []string{"456@lid", "789@s.whatsapp.net", "456@lid"}
	p := UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Unix(100, 0), Text: "hello", MentionedJIDs: original}
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMessage(chat, "m")
	if err != nil || !reflect.DeepEqual(m.MentionedJIDs, original) {
		t.Fatalf("mentions=%v err=%v", m.MentionedJIDs, err)
	}
	p.Timestamp = time.Unix(200, 0)
	p.Edited = true
	p.Text = "edited"
	p.MentionedJIDs = []string{}
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.Timestamp = time.Unix(100, 0)
	p.Edited = false
	p.Text = "hello"
	p.MentionedJIDs = original
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	m, err = d.GetMessage(chat, "m")
	if err != nil || m.MentionedJIDs == nil || len(m.MentionedJIDs) != 0 {
		t.Fatalf("stale metadata restored: %+v %v", m, err)
	}
	if err := d.MarkMessageRevoked(chat, "m"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	m, err = d.GetMessage(chat, "m")
	if err != nil || m.MentionedJIDs != nil {
		t.Fatalf("tombstone metadata restored: %+v %v", m, err)
	}
}

func TestMentionsUnknownAndIdentityMerge(t *testing.T) {
	d := openTestDB(t)
	for _, chat := range []string{"123@lid", "456@s.whatsapp.net"} {
		if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: "123@lid", MsgID: "m", Timestamp: time.Unix(100, 0), Text: "hello", MentionedJIDs: []string{"789@lid"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: "456@s.whatsapp.net", MsgID: "unknown", Timestamp: time.Unix(100, 0), Text: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN("123@lid", "456@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMessage("456@s.whatsapp.net", "m")
	if err != nil || !reflect.DeepEqual(m.MentionedJIDs, []string{"789@lid"}) {
		t.Fatalf("merge=%+v %v", m, err)
	}
	m, err = d.GetMessage("456@s.whatsapp.net", "unknown")
	if err != nil || m.MentionedJIDs != nil {
		t.Fatalf("unknown=%+v %v", m, err)
	}
}

func TestLocalSameTextEditClearsMentionMetadata(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Unix(100, 0), Text: "hello", MentionedJIDs: []string{"789@lid"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateMessageText(chat, "m", "hello"); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMessage(chat, "m")
	if err != nil || m.MentionedJIDs != nil {
		t.Fatalf("local edit=%+v %v", m, err)
	}
}

func TestUnknownSameBodyEditClearsPreviousMentions(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	p := UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Unix(100, 0), Text: "hello", MentionedJIDs: []string{"789@lid"}}
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.Edited = true
	p.Timestamp = time.Unix(200, 0)
	p.MentionedJIDs = nil
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMessage(chat, "m")
	if err != nil || m.MentionedJIDs != nil {
		t.Fatalf("unknown edit=%+v %v", m, err)
	}
}

func TestMentionIdentitySelectsEditedVersion(t *testing.T) {
	for _, sourceNewer := range []bool{false, true} {
		t.Run(fmt.Sprint(sourceNewer), func(t *testing.T) {
			d := openTestDB(t)
			lid, pn := "123@lid", "456@s.whatsapp.net"
			for _, chat := range []string{lid, pn} {
				if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
					t.Fatal(err)
				}
				if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Unix(100, 0), Text: "same", MentionedJIDs: []string{"old@lid"}}); err != nil {
					t.Fatal(err)
				}
			}
			newer := pn
			if sourceNewer {
				newer = lid
			}
			if err := d.UpsertMessage(UpsertMessageParams{ChatJID: newer, MsgID: "m", Timestamp: time.Unix(200, 0), Text: "same", Edited: true}); err != nil {
				t.Fatal(err)
			}
			if err := d.MigrateLIDToPN(lid, pn); err != nil {
				t.Fatal(err)
			}
			m, err := d.GetMessage(pn, "m")
			if err != nil || m.MentionedJIDs != nil {
				t.Fatalf("stale mentions restored: %+v %v", m, err)
			}
		})
	}
}
