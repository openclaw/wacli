package store

import (
	"testing"
	"time"
)

func TestPendingAnchorKeepsReceiptOrder(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	at := time.Unix(100, 0)
	if err := db.ClearChatUnreadThroughAt(jid, at, []string{"late"}, true, at); err != nil {
		t.Fatal(err)
	}
	if err := db.BeginHistoryDelivery("marker"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "late", Text: "read", Timestamp: at, IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyHistoryUnread(jid, nil, true, 100, "marker", 100); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || !c.Unread {
		t.Fatalf("pending read erased newer marker: %v %v", c.Unread, err)
	}
}

func TestDeferredHistoryAfterFullClear(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	for i, id := range []string{"first", "second"} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: id, Text: id, Timestamp: time.Unix(int64(100+i), 0), IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ClearChatUnreadThrough(jid, time.Unix(100, 0), []string{"first"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetChatUnreadCount(jid, 0); err != nil {
		t.Fatal(err)
	}
	count := uint32(2)
	if err := db.ApplyHistoryUnread(jid, &count, false, 101, "old", 110, "second"); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || c.Unread {
		t.Fatalf("partial boundary resurrected unread: %d %v", c.UnreadCount, err)
	}
}

func TestRepeatedReceiptKeepsFirstReadOrder(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	at := time.Unix(100, 0)
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "read", Text: "read", Timestamp: at, IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := db.ClearChatUnreadThroughAt(jid, at, []string{"read"}, true, at); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := db.BeginHistoryDelivery("after"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.ApplyHistoryUnread(jid, nil, true, 100, "after", 100); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || !c.Unread {
		t.Fatalf("retry overtook the pending marker: %v %v", c.Unread, err)
	}
}

func TestDelayedReadMovesAlreadyReadPosition(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	if err := db.UpsertChat(jid, "dm", "fixture", time.Unix(120, 0)); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		id         string
		ts, readAt int64
	}{{"a", 100, 140}, {"b", 120, 130}} {
		at := time.Unix(row.ts, 0)
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: row.id, Text: row.id, Timestamp: at}); err != nil {
			t.Fatal(err)
		}
		if err := db.ClearChatUnreadThroughAt(jid, at, []string{row.id}, true, time.Unix(row.readAt, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "late", Text: "late", Timestamp: time.Unix(110, 0), IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || c.Unread {
		t.Fatalf("forgot extended read position: %d %v", c.UnreadCount, err)
	}
}

func TestSameSecondReadAndNewerHistory(t *testing.T) {
	for _, count := range []uint32{0, 3} {
		db := openTestDB(t)
		const jid = "1@s.whatsapp.net"
		at := time.Unix(100, 0)
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "read", Text: "read", Timestamp: at, IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
		if err := db.ClearChatUnreadThroughAt(jid, at, []string{"read"}, true, at); err != nil {
			t.Fatal(err)
		}
		if err := db.ApplyHistoryUnread(jid, &count, count == 0, 0, "after", 100); err != nil {
			t.Fatal(err)
		}
		if c, err := db.GetChat(jid); err != nil || !c.Unread || c.UnreadCount != int(count) {
			t.Errorf("fresh snapshot lost: %v %d %v", c.Unread, c.UnreadCount, err)
		}
	}
}

func TestLiveAndSnapshotAtSameSecondWithoutIDs(t *testing.T) {
	const jid = "1@s.whatsapp.net"
	for _, snapshotFirst := range []bool{false, true} {
		db := openTestDB(t)
		count := uint32(1)
		for _, snapshot := range []bool{snapshotFirst, !snapshotFirst} {
			if snapshot {
				if err := db.ApplyHistoryUnread(jid, &count, false, 100, "snapshot", 110); err != nil {
					t.Fatal(err)
				}
			} else if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "live", Text: "live", Timestamp: time.Unix(100, 0), IncrementUnread: true}); err != nil {
				t.Fatal(err)
			}
		}
		if c, err := db.GetChat(jid); err != nil || c.UnreadCount != 1 {
			t.Fatalf("snapshot first=%v: count=%d %v", snapshotFirst, c.UnreadCount, err)
		}
	}
}

func TestDelayedReadBeyondSnapshot(t *testing.T) {
	for _, tc := range []struct {
		covered uint64
		count   uint32
		marker  bool
	}{{0, 0, false}, {0, 1, false}, {90, 0, true}} {
		db := openTestDB(t)
		const jid = "1@s.whatsapp.net"
		if err := db.ApplyHistoryUnread(jid, &tc.count, false, tc.covered, "count", 120); err != nil {
			t.Fatal(err)
		}
		if tc.marker {
			if err := db.ApplyHistoryUnread(jid, nil, true, 90, "marker", 120); err != nil {
				t.Fatal(err)
			}
		}
		at := time.Unix(100, 0)
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "late", Text: "late", Timestamp: at, IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
		if err := db.ClearChatUnreadThroughAt(jid, at, []string{"late"}, true, time.Unix(110, 0)); err != nil {
			t.Fatal(err)
		}
		if c, err := db.GetChat(jid); err != nil || c.UnreadCount != int(tc.count) || c.Unread != (tc.count > 0 || tc.marker) {
			t.Errorf("snapshot %+v: unread=%v count=%d err=%v", tc, c.Unread, c.UnreadCount, err)
		}
	}
}

func TestDeferredCountAfterHistoryMarker(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	if err := db.BeginHistoryDelivery("old"); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyHistoryUnread(jid, nil, true, 110, "new", 110); err != nil {
		t.Fatal(err)
	}
	count := uint32(3)
	if err := db.ApplyHistoryUnread(jid, &count, false, 100, "old", 100); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || !c.Unread || c.UnreadCount != 3 {
		t.Fatalf("marker blocked older count: %v %d %v", c.Unread, c.UnreadCount, err)
	}
	count = 0
	if err := db.ApplyHistoryUnread(jid, &count, false, 105, "clear", 105); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || !c.Unread || c.UnreadCount != 0 {
		t.Fatalf("count update overwrote marker: %v %d %v", c.Unread, c.UnreadCount, err)
	}
}

func TestSameSecondMarkerBeforePendingRead(t *testing.T) {
	for _, manual := range []bool{true, false} {
		db := openTestDB(t)
		const jid = "1@s.whatsapp.net"
		at := time.Unix(100, 0)
		if manual {
			if err := db.MarkChatUnreadAt(jid, at); err != nil {
				t.Fatal(err)
			}
		} else if err := db.ApplyHistoryUnread(jid, nil, true, 100, "marker", 100); err != nil {
			t.Fatal(err)
		}
		if err := db.ClearChatUnreadThroughAt(jid, at, []string{"missing"}, true, at); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "missing", Text: "read", Timestamp: at, IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
		if c, err := db.GetChat(jid); err != nil || c.Unread {
			t.Errorf("manual=%v: old marker retained: %v %v", manual, c.Unread, err)
		}
	}
}

func TestRecoveredReceiptAfterEmptySnapshot(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	at := time.Unix(100, 0)
	if err := db.ClearChatUnreadThroughAt(jid, at, []string{"anchor"}, true, at); err != nil {
		t.Fatal(err)
	}
	count := uint32(0)
	if err := db.ApplyHistoryUnread(jid, &count, false, 0, "fresh", 120); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"earlier", "anchor"} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: id, Text: id, Timestamp: time.Unix(int64(99+i), 0), IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := db.GetChat(jid); err != nil || c.Unread {
		t.Fatalf("recovered receipt did not cover earlier message: %d %v", c.UnreadCount, err)
	}
}

func TestPendingReadBeforeSameSecondCount(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	at := time.Unix(100, 0)
	if err := db.ClearChatUnreadThroughAt(jid, at, []string{"missing"}, true, at); err != nil {
		t.Fatal(err)
	}
	count := uint32(2)
	if err := db.ApplyHistoryUnread(jid, &count, false, 0, "count", 100); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "missing", Text: "seen", Timestamp: at, IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || c.UnreadCount != 2 {
		t.Fatalf("pending receipt cleared newer count: %d %v", c.UnreadCount, err)
	}
}

func TestPendingReceiptBeforeSameSecondMarker(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	at := time.Unix(100, 0)
	if err := db.ClearChatUnreadThroughAt(jid, at, []string{"missing"}, true, at); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyHistoryUnread(jid, nil, true, 100, "marker", 100); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "missing", Text: "seen", Timestamp: at, IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || !c.Unread || c.UnreadCount != 0 {
		t.Fatalf("pending read cleared newer marker: %v %d %v", c.Unread, c.UnreadCount, err)
	}
}

func TestDelayedReadOutsideSameSecondSnapshot(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	at := time.Unix(100, 0)
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "live", Text: "live", Timestamp: at, IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	empty := uint32(0)
	if err := db.ApplyHistoryUnread(jid, &empty, false, 100, "chunk", 120, "covered"); err != nil {
		t.Fatal(err)
	}
	if err := db.ClearChatUnreadThroughAt(jid, at, []string{"live"}, true, time.Unix(110, 0)); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || c.Unread {
		t.Fatalf("delayed read ignored: %d %v", c.UnreadCount, err)
	}
}

func TestOlderLiveAfterFreshEmptySnapshot(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	count := uint32(0)
	if err := db.ApplyHistoryUnread(jid, &count, false, 100, "old", 110); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyHistoryUnread(jid, &count, false, 0, "fresh", 120); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"older", "same-second"} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: id, Text: "read", Timestamp: time.Unix(int64(90+10*i), 0), IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := db.GetChat(jid); err != nil || c.Unread {
		t.Fatalf("older redelivery changed the unread count: %v %v", c.UnreadCount, err)
	}
}

func TestPendingReadBeforeNewerUnknownCount(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	previous := uint32(0)
	if err := db.ApplyHistoryUnread(jid, &previous, false, 80, "previous", 90); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(100, 0)
	if err := db.ClearChatUnreadThroughAt(jid, at, []string{"missing"}, true, at); err != nil {
		t.Fatal(err)
	}
	count := uint32(1)
	if err := db.ApplyHistoryUnread(jid, &count, false, 0, "new", 120); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "missing", Text: "read", Timestamp: at, IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || c.UnreadCount != 1 {
		t.Fatalf("old position cleared the newer count: %v %v", c.UnreadCount, err)
	}
}

func TestEditOnlyDoesNotBlockOtherReceipt(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	for _, msg := range []UpsertMessageParams{
		{ChatJID: jid, MsgID: "live", Text: "live", Timestamp: time.Unix(100, 0), IncrementUnread: true},
		{ChatJID: jid, MsgID: "edit", Text: "updated", Timestamp: time.Unix(200, 0), Edited: true, IncrementUnread: true},
	} {
		if err := db.UpsertMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := db.ReadReceiptCandidates(jid, 10); err != nil || len(rows) != 1 || rows[0].MsgID != "live" {
		t.Fatalf("edit blocked eligible receipt: %v %v", rows, err)
	}
}

func TestReceiptWaitsForEditOriginal(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	msg := UpsertMessageParams{ChatJID: jid, MsgID: "edited", Text: "updated", Timestamp: time.Unix(200, 0), Edited: true, IncrementUnread: true}
	if err := db.UpsertMessage(msg); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.ReadReceiptCandidates(jid, 10); err != nil || len(rows) != 0 {
		t.Fatalf("edit alone supplied a receipt position: %v %v", rows, err)
	}
	if err := db.ClearChatUnreadMarker(jid); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || c.Unread {
		t.Fatalf("empty receipt batch did not clear the marker: %v %v", c.Unread, err)
	}
	if err := db.SetChatUnread(jid, true); err != nil {
		t.Fatal(err)
	}
	msg.Edited, msg.ResolvePendingRead, msg.Timestamp = false, true, time.Unix(100, 0)
	if err := db.UpsertMessage(msg); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.ReadReceiptCandidates(jid, 10); err != nil || len(rows) != 1 {
		t.Fatalf("missing receipt after original arrived: %v %v", rows, err)
	}
}

func TestHistoryMarkerClearsWithinSameSecond(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	if err := db.ApplyHistoryUnread(jid, nil, true, 100, "marked", 110); err != nil {
		t.Fatal(err)
	}
	count := uint32(0)
	if err := db.ApplyHistoryUnread(jid, &count, false, 100, "cleared", 110); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || c.Unread {
		t.Fatalf("marker persisted after explicit clear: %v %v", c.Unread, err)
	}
}

func TestLegacyUnreadBeyondCoverage(t *testing.T) {
	db := openTestDB(t)
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	if err := db.SetChatUnreadCount(lid, 1); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: "later", Text: "live", Timestamp: time.Unix(120, 0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec("ALTER TABLE messages DROP COLUMN counted_live"); err != nil {
		t.Fatal(err)
	}
	if err := migrateDeliveryState(db); err != nil {
		t.Fatal(err)
	}
	empty := uint32(0)
	if err := db.ApplyHistoryUnread(pn, &empty, false, 100, "snapshot", 110); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || c.UnreadCount != 1 {
		t.Fatalf("lost legacy unread: %v %v", c.UnreadCount, err)
	}
}

func TestHistoryMarkerAfterOlderReceipt(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	count := uint32(2)
	if err := db.ApplyHistoryUnread(jid, &count, false, 100, "count", 100); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(100, 0)
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "last", Text: "read", Timestamp: at}); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyHistoryUnread(jid, nil, true, 100, "marker", 120); err != nil {
		t.Fatal(err)
	}
	if err := db.ClearChatUnreadThroughAt(jid, at, []string{"last"}, true, time.Unix(110, 0)); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || !c.Unread || c.UnreadCount != 0 {
		t.Fatalf("expected a marker with no count: %v %d %v", c.Unread, c.UnreadCount, err)
	}
}

func TestHistoryOnlyRowDoesNotAddUnread(t *testing.T) {
	db := openTestDB(t)
	const jid = "1@s.whatsapp.net"
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "live", Text: "live", Timestamp: time.Unix(100, 0), IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "history", Text: "history", Timestamp: time.Unix(110, 0)}); err != nil {
		t.Fatal(err)
	}
	count := uint32(1)
	if err := db.ApplyHistoryUnread(jid, &count, false, 100, "count", 100, "live"); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(jid); err != nil || c.UnreadCount != 1 {
		t.Fatalf("history added unread: %d %v", c.UnreadCount, err)
	}
}

func TestUpsertChatNameAndLastMessageTS(t *testing.T) {
	db := openTestDB(t)

	t1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)

	if err := db.UpsertChat("123@s.whatsapp.net", "dm", "Alice", t1); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	// Empty name should not clobber.
	if err := db.UpsertChat("123@s.whatsapp.net", "dm", "", t2); err != nil {
		t.Fatalf("UpsertChat empty name: %v", err)
	}
	c, err := db.GetChat("123@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if c.Name != "Alice" {
		t.Fatalf("expected name to stay Alice, got %q", c.Name)
	}
	if !c.LastMessageTS.Equal(t2) {
		t.Fatalf("expected LastMessageTS=%s, got %s", t2, c.LastMessageTS)
	}

	// Older timestamp should not override.
	if err := db.UpsertChat("123@s.whatsapp.net", "dm", "Alice2", t1); err != nil {
		t.Fatalf("UpsertChat older ts: %v", err)
	}
	c, err = db.GetChat("123@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if !c.LastMessageTS.Equal(t2) {
		t.Fatalf("expected LastMessageTS to remain %s, got %s", t2, c.LastMessageTS)
	}
}

func TestUpsertChatMetadataPreservesLastMessageTimestamp(t *testing.T) {
	db := openTestDB(t)

	messageTS := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := db.UpsertChat("existing@g.us", "group", "Old Name", messageTS); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	if err := db.UpsertChatMetadata("existing@g.us", "group", "New Name"); err != nil {
		t.Fatalf("UpsertChatMetadata existing: %v", err)
	}
	existing, err := db.GetChat("existing@g.us")
	if err != nil {
		t.Fatalf("GetChat existing: %v", err)
	}
	if existing.Name != "New Name" {
		t.Fatalf("expected refreshed name, got %q", existing.Name)
	}
	if !existing.LastMessageTS.Equal(messageTS) {
		t.Fatalf("expected LastMessageTS=%s, got %s", messageTS, existing.LastMessageTS)
	}

	if err := db.UpsertChatMetadata("new@g.us", "group", "New Group"); err != nil {
		t.Fatalf("UpsertChatMetadata new: %v", err)
	}
	created, err := db.GetChat("new@g.us")
	if err != nil {
		t.Fatalf("GetChat new: %v", err)
	}
	if !created.LastMessageTS.IsZero() {
		t.Fatalf("expected new metadata-only chat to have unknown activity, got %s", created.LastMessageTS)
	}
}

func TestChatStateColumnsAndFilters(t *testing.T) {
	db := openTestDB(t)
	now := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)

	for _, row := range []struct {
		jid  string
		name string
		ts   time.Time
	}{
		{"a@s.whatsapp.net", "Alice", now.Add(-2 * time.Hour)},
		{"b@g.us", "Team", now.Add(-1 * time.Hour)},
		{"c@s.whatsapp.net", "Carol", now},
	} {
		if err := db.UpsertChat(row.jid, "dm", row.name, row.ts); err != nil {
			t.Fatalf("UpsertChat %s: %v", row.jid, err)
		}
	}
	if err := db.SetChatArchived("a@s.whatsapp.net", true); err != nil {
		t.Fatalf("SetChatArchived: %v", err)
	}
	if err := db.SetChatPinned("c@s.whatsapp.net", true); err != nil {
		t.Fatalf("SetChatPinned: %v", err)
	}
	if err := db.SetChatMutedUntil("b@g.us", -1); err != nil {
		t.Fatalf("SetChatMutedUntil: %v", err)
	}
	if err := db.SetChatUnread("b@g.us", true); err != nil {
		t.Fatalf("SetChatUnread: %v", err)
	}
	if err := db.SetChatUnreadCount("b@g.us", 4); err != nil {
		t.Fatalf("SetChatUnreadCount: %v", err)
	}

	yes := true
	no := false
	cases := []struct {
		name   string
		filter ChatListFilter
		want   string
	}{
		{"archived", ChatListFilter{Archived: &yes}, "a@s.whatsapp.net"},
		{"not archived", ChatListFilter{Archived: &no}, "c@s.whatsapp.net"},
		{"pinned", ChatListFilter{Pinned: &yes}, "c@s.whatsapp.net"},
		{"muted", ChatListFilter{Muted: &yes}, "b@g.us"},
		{"unread", ChatListFilter{Unread: &yes}, "b@g.us"},
		{"not unread", ChatListFilter{Unread: &no}, "c@s.whatsapp.net"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chats, err := db.ListChatsFiltered(tc.filter)
			if err != nil {
				t.Fatalf("ListChatsFiltered: %v", err)
			}
			if len(chats) == 0 || chats[0].JID != tc.want {
				t.Fatalf("first chat = %+v, want %s", chats, tc.want)
			}
		})
	}

	chats, err := db.ListChats("", 10)
	if err != nil {
		t.Fatalf("ListChats: %v", err)
	}
	if len(chats) != 3 || chats[0].JID != "c@s.whatsapp.net" {
		t.Fatalf("expected pinned chat first, got %+v", chats)
	}
	if !chats[1].Muted() || !chats[1].Unread || chats[1].UnreadCount != 4 {
		t.Fatalf("expected muted/unread state on second chat, got %+v", chats[1])
	}
	if _, err := incrementChatUnread(db.sql, "b@g.us", nowUTC()); err != nil {
		t.Fatalf("IncrementChatUnread: %v", err)
	}
	c, err := db.GetChat("b@g.us")
	if err != nil {
		t.Fatalf("GetChat incremented unread: %v", err)
	}
	if !c.Unread || c.UnreadCount != 5 {
		t.Fatalf("incremented unread = %+v, want count 5", c)
	}
	if err := db.SetChatUnread("b@g.us", true); err != nil {
		t.Fatalf("SetChatUnread true on counted chat: %v", err)
	}
	c, err = db.GetChat("b@g.us")
	if err != nil {
		t.Fatalf("GetChat preserved unread: %v", err)
	}
	if !c.Unread || c.UnreadCount != 5 {
		t.Fatalf("mark-unread changed counted unread = %+v, want count 5", c)
	}
	if err := db.SetChatUnread("b@g.us", false); err != nil {
		t.Fatalf("SetChatUnread false: %v", err)
	}
	c, err = db.GetChat("b@g.us")
	if err != nil {
		t.Fatalf("GetChat read: %v", err)
	}
	if c.Unread || c.UnreadCount != 0 {
		t.Fatalf("mark-read unread = %+v, want count 0", c)
	}
}

func TestMarkerOnlyUnreadHasNoUnreadCount(t *testing.T) {
	db := openTestDB(t)

	if err := db.UpsertChat("marker@s.whatsapp.net", "dm", "Marker", time.Now()); err != nil {
		t.Fatalf("UpsertChat marker: %v", err)
	}
	if err := db.UpsertChat("read@s.whatsapp.net", "dm", "Read", time.Now()); err != nil {
		t.Fatalf("UpsertChat read: %v", err)
	}
	if err := db.SetChatUnread("marker@s.whatsapp.net", true); err != nil {
		t.Fatalf("SetChatUnread marker: %v", err)
	}

	c, err := db.GetChat("marker@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GetChat marker: %v", err)
	}
	if !c.Unread || c.UnreadCount != 0 {
		t.Fatalf("marker unread = %+v, want unread true count 0", c)
	}

	yes := true
	chats, err := db.ListChatsFiltered(ChatListFilter{Unread: &yes, Limit: 10})
	if err != nil {
		t.Fatalf("ListChatsFiltered unread: %v", err)
	}
	if len(chats) != 1 || chats[0].JID != "marker@s.whatsapp.net" || !chats[0].Unread || chats[0].UnreadCount != 0 {
		t.Fatalf("unread filter chats = %+v, want marker-only unread", chats)
	}

	no := false
	chats, err = db.ListChatsFiltered(ChatListFilter{Unread: &no, Limit: 10})
	if err != nil {
		t.Fatalf("ListChatsFiltered no-unread: %v", err)
	}
	if len(chats) != 1 || chats[0].JID != "read@s.whatsapp.net" {
		t.Fatalf("no-unread filter chats = %+v, want only read chat", chats)
	}

	if _, err := incrementChatUnread(db.sql, "marker@s.whatsapp.net", nowUTC()); err != nil {
		t.Fatalf("IncrementChatUnread marker: %v", err)
	}
	c, err = db.GetChat("marker@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GetChat incremented marker: %v", err)
	}
	if !c.Unread || c.UnreadCount != 1 {
		t.Fatalf("incremented marker unread = %+v, want count 1", c)
	}
}

func TestChatStateSettersCreateMissingChat(t *testing.T) {
	db := openTestDB(t)

	if err := db.SetChatMutedUntil("missing@s.whatsapp.net", -1); err != nil {
		t.Fatalf("SetChatMutedUntil: %v", err)
	}
	c, err := db.GetChat("missing@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if c.Kind != "unknown" || !c.Muted() {
		t.Fatalf("created chat = %+v", c)
	}
}
