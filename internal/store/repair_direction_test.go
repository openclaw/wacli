package store

import (
	"testing"
	"time"
)

func TestRepairMisattributedGroupMessages(t *testing.T) {
	db := openTestDB(t)
	const (
		group    = "120363001234567890@g.us"
		dm       = "15550100002@s.whatsapp.net"
		ownPN    = "15550100001@s.whatsapp.net"
		ownLID   = "200000000000001@lid"
		memberPN = "15550100002@s.whatsapp.net"
		memberLD = "200000000000002@lid"
	)
	t0 := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	if err := db.UpsertChat(group, "group", "Group", t0); err != nil {
		t.Fatalf("UpsertChat group: %v", err)
	}
	if err := db.UpsertChat(dm, "dm", "Member", t0); err != nil {
		t.Fatalf("UpsertChat dm: %v", err)
	}
	rows := []UpsertMessageParams{
		// Flipped by a member's own revoke or edit: repaired.
		{ChatJID: group, MsgID: "revoked-member", SenderJID: memberPN, FromMe: true, Revoked: true, Timestamp: t0},
		{ChatJID: group, MsgID: "edited-member-lid", SenderJID: memberLD, FromMe: true, Edited: true, Text: "edited", Timestamp: t0},
		// The owner's own messages, under either identity and with a device suffix: kept.
		{ChatJID: group, MsgID: "revoked-own-pn", SenderJID: "15550100001:7@s.whatsapp.net", FromMe: true, Revoked: true, Timestamp: t0},
		{ChatJID: group, MsgID: "revoked-own-lid", SenderJID: ownLID, FromMe: true, Revoked: true, Timestamp: t0},
		// Outgoing rows stored with the group or no sender: kept.
		{ChatJID: group, MsgID: "edited-group-sender", SenderJID: group, FromMe: true, Edited: true, Text: "x", Timestamp: t0},
		{ChatJID: group, MsgID: "revoked-no-sender", FromMe: true, Revoked: true, Timestamp: t0},
		// No revoke or edit touched it: out of scope.
		{ChatJID: group, MsgID: "plain-member", SenderJID: memberPN, FromMe: true, Text: "hi", Timestamp: t0},
		// 1:1 rows: out of scope.
		{ChatJID: dm, MsgID: "dm-revoked", SenderJID: memberPN, FromMe: true, Revoked: true, Timestamp: t0},
	}
	for _, r := range rows {
		if err := db.UpsertMessage(r); err != nil {
			t.Fatalf("UpsertMessage %s: %v", r.MsgID, err)
		}
	}

	if _, err := db.FindMisattributedGroupMessages(nil); err == nil {
		t.Fatal("expected an error without the owner's identity")
	}

	found, err := db.FindMisattributedGroupMessages([]string{ownPN, ownLID})
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	got := map[string]bool{}
	for _, m := range found {
		got[m.MsgID] = true
	}
	if len(found) != 2 || !got["revoked-member"] || !got["edited-member-lid"] {
		t.Fatalf("found %+v, want revoked-member and edited-member-lid", found)
	}

	n, err := db.RepairMisattributedGroupMessages(found)
	if err != nil || n != 2 {
		t.Fatalf("Repair = %d, %v", n, err)
	}
	for _, r := range rows {
		m, err := db.GetMessage(r.ChatJID, r.MsgID)
		if err != nil {
			t.Fatalf("GetMessage %s: %v", r.MsgID, err)
		}
		want := r.FromMe && !got[r.MsgID]
		if m.FromMe != want {
			t.Errorf("%s from_me = %v, want %v", r.MsgID, m.FromMe, want)
		}
		if m.Revoked != r.Revoked {
			t.Errorf("%s revoked = %v, want %v", r.MsgID, m.Revoked, r.Revoked)
		}
	}

	again, err := db.FindMisattributedGroupMessages([]string{ownPN, ownLID})
	if err != nil || len(again) != 0 {
		t.Fatalf("second Find = %+v, %v; want none", again, err)
	}
}
