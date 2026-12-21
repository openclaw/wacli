package store

import (
	"testing"
	"time"
)

func TestHDMediaParentLifecycle(t *testing.T) {
	d := openTestDB(t)
	const lid, pn = "10001@lid", "15550000001@s.whatsapp.net"
	p := UpsertMessageParams{ChatJID: lid, SenderJID: lid, MsgID: "child", Timestamp: time.Unix(100, 0), MediaType: "image", ParentMsgID: "standard", AssociationType: "HD_IMAGE_DUAL_UPLOAD"}
	if err := d.UpsertChatMetadata(lid, "dm", "Synthetic"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	if row, err := d.GetMessage(lid, p.MsgID); err != nil || row.ParentMsgID != "" {
		t.Fatalf("unresolved parent %q: %v", row.ParentMsgID, err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: lid, SenderJID: lid, MsgID: "standard", Timestamp: time.Unix(99, 0), MediaType: "image"}); err != nil {
		t.Fatal(err)
	}
	// Replaying the same upload without the outer wrapper must not erase its link.
	replay := p
	replay.ParentMsgID, replay.AssociationType = "", ""
	if err := d.UpsertMessage(replay); err != nil {
		t.Fatal(err)
	}
	rows, err := d.ListMessages(ListMessagesParams{ChatJID: lid, Limit: 1})
	if err != nil || len(rows) != 1 || rows[0].ParentMsgID != p.ParentMsgID || rows[0].AssociationType != p.AssociationType {
		t.Fatalf("listed %+v, %v", rows, err)
	}
	if err := d.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMessage(pn, p.MsgID)
	if err != nil || m.ParentMsgID != p.ParentMsgID {
		t.Fatalf("migrated parent = %q, %v", m.ParentMsgID, err)
	}
	if err := d.MarkMessageRevoked(pn, p.MsgID); err != nil {
		t.Fatal(err)
	}
	p.ChatJID, p.SenderJID = pn, pn
	if err := d.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	m, err = d.GetMessage(pn, p.MsgID)
	if err != nil || m.ParentMsgID != "" || m.AssociationType != "" {
		t.Fatalf("revoked link = %q, %v", m.ParentMsgID, err)
	}
}

func TestHDParentMustBelongToSameGroupAuthor(t *testing.T) {
	d := openTestDB(t)
	const chat = "123@g.us"
	if err := d.UpsertChatMetadata(chat, "group", "Group"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []UpsertMessageParams{
		{ChatJID: chat, MsgID: "standard", MediaType: "image", SenderJID: "111@s.whatsapp.net", Timestamp: time.Unix(98, 0)},
		{ChatJID: chat, MsgID: "child", MediaType: "image", SenderJID: "222@s.whatsapp.net", Timestamp: time.Unix(99, 0), ParentMsgID: "standard", AssociationType: "HD_IMAGE_DUAL_UPLOAD"},
	} {
		if err := d.UpsertMessage(p); err != nil {
			t.Fatal(err)
		}
	}
	m, err := d.GetMessage(chat, "child")
	if err != nil || m.ParentMsgID != "" || m.AssociationType != "" {
		t.Fatalf("wrong-author link %q: %v", m.ParentMsgID, err)
	}
}
