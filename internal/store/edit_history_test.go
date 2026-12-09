package store

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestEditHistoryRetainsBoundedPreviousBodies(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "m", Text: "original", Timestamp: time.Unix(100, 0)}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		if err := d.UpdateMessageText(chat, "m", fmt.Sprintf("edit-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	revisions, err := d.MessageEditHistory(chat, "m")
	if err != nil || len(revisions) != 20 || revisions[0].Text != "edit-23" || revisions[19].Text != "edit-4" {
		t.Fatalf("revisions=%+v %v", revisions, err)
	}
	if err := d.UpdateMessageText(chat, "m", "edit-24"); err != nil {
		t.Fatal(err)
	}
	after, err := d.MessageEditHistory(chat, "m")
	if err != nil || len(after) != 20 || after[0].ID != revisions[0].ID {
		t.Fatalf("no-op created history: %+v %v", after, err)
	}
	if err := d.MarkMessageRevoked(chat, "m"); err != nil {
		t.Fatal(err)
	}
	after, err = d.MessageEditHistory(chat, "m")
	if err != nil || len(after) != 0 {
		t.Fatalf("deleted history retained: %+v %v", after, err)
	}
}

func TestEditHistoryIncomingOrderAndTruncation(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	p := UpsertMessageParams{ChatJID: chat, MsgID: "m", Text: strings.Repeat("é", 17000), Timestamp: time.Unix(100, 0)}
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.Text = "new"
	p.Edited = true
	p.Timestamp = time.Unix(200, 0)
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.Text = "stale"
	p.Timestamp = time.Unix(150, 0)
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	revisions, err := d.MessageEditHistory(chat, "m")
	if err != nil || len(revisions) != 1 || !revisions[0].Truncated || len([]rune(revisions[0].Text)) != 16384 || revisions[0].ReplacedAt != 200 {
		t.Fatalf("revisions=%+v %v", revisions, err)
	}
}

func TestEditHistoryMovesWithChatIdentity(t *testing.T) {
	d := openTestDB(t)
	lid := "123@lid"
	pn := "456@s.whatsapp.net"
	if err := d.UpsertChatMetadata(lid, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: "m", Text: "original", Timestamp: time.Unix(100, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateMessageText(lid, "m", "edited"); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	got, err := d.MessageEditHistory(pn, "m")
	if err != nil || len(got) != 1 || got[0].Text != "original" {
		t.Fatalf("migrated=%+v %v", got, err)
	}
}

func TestEditHistoryRetainsEmptyCaptionVersion(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	p := UpsertMessageParams{ChatJID: chat, MsgID: "m", MediaType: "image", MediaCaption: "caption", Timestamp: time.Unix(100, 0)}
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.Edited = true
	p.MediaCaption = ""
	p.Timestamp = time.Unix(200, 0)
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.MediaCaption = "new"
	p.Timestamp = time.Unix(300, 0)
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	got, err := d.MessageEditHistory(chat, "m")
	if err != nil || len(got) != 2 || got[0].MediaCaption != "" || got[1].MediaCaption != "caption" {
		t.Fatalf("history=%+v %v", got, err)
	}
}

func TestEditHistoryIdentityMergeHonorsPurgeWithoutDestinationRow(t *testing.T) {
	d := openTestDB(t)
	lid, pn := "123@lid", "456@s.whatsapp.net"
	if err := d.UpsertChatMetadata(lid, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: "m", Text: "private original", Timestamp: time.Unix(100, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateMessageText(lid, "m", "edited"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.sql.Exec(`INSERT INTO message_payload_purges(chat_jid,msg_id,purged_at,deleted_at,deletion_reason) VALUES(?,?,200,200,'test')`, pn, "m"); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	got, err := d.MessageEditHistory(pn, "m")
	if err != nil || len(got) != 0 {
		t.Fatalf("purged history retained: %+v %v", got, err)
	}
}
