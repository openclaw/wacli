package store

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestHistoricalLIDJIDsFindsChatAndMessageColumns(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	group := "120363000000@g.us"
	for _, jid := range []string{pn, lid, group} {
		if err := db.UpsertChat(jid, "dm", jid, base); err != nil {
			t.Fatalf("UpsertChat %s: %v", jid, err)
		}
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:   lid,
		MsgID:     "lid-chat",
		SenderJID: lid,
		Timestamp: base,
		Text:      "lid chat",
	}); err != nil {
		t.Fatalf("UpsertMessage lid chat: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:         group,
		MsgID:           "group-sender",
		SenderJID:       lid,
		Timestamp:       base,
		Text:            "group sender",
		QuotedMsgID:     "quoted",
		QuotedSenderJID: lid,
	}); err != nil {
		t.Fatalf("UpsertMessage group sender: %v", err)
	}
	if err := db.UpsertPoll(Poll{
		ChatJID:   lid,
		MsgID:     "lid-poll",
		SenderJID: lid,
		Question:  "LID?",
		Options:   []string{"yes", "no"},
		CreatedAt: base,
	}); err != nil {
		t.Fatalf("UpsertPoll lid: %v", err)
	}
	if err := db.UpsertPollVote(PollVote{
		ChatJID:   group,
		PollMsgID: "group-poll",
		VoterJID:  lid,
		VoteMsgID: "lid-vote",
		Selected:  []string{"yes"},
		VotedAt:   base,
	}); err != nil {
		t.Fatalf("UpsertPollVote lid: %v", err)
	}

	got, err := db.HistoricalLIDJIDs()
	if err != nil {
		t.Fatalf("HistoricalLIDJIDs: %v", err)
	}
	if want := []string{lid}; !reflect.DeepEqual(got, want) {
		t.Fatalf("HistoricalLIDJIDs = %#v, want %#v", got, want)
	}
}

func TestHistoricalLIDJIDsFindsGroupIdentities(t *testing.T) {
	db := openTestDB(t)
	lid := "999123456789@lid"
	group := "120363000000@g.us"
	if err := db.UpsertGroup(group, "Project", lid, time.Time{}); err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}
	if err := db.ReplaceGroupParticipants(group, []GroupParticipant{{
		GroupJID: group,
		UserJID:  lid,
		Role:     "admin",
	}}); err != nil {
		t.Fatalf("ReplaceGroupParticipants: %v", err)
	}

	got, err := db.HistoricalLIDJIDs()
	if err != nil {
		t.Fatalf("HistoricalLIDJIDs: %v", err)
	}
	if want := []string{lid}; !reflect.DeepEqual(got, want) {
		t.Fatalf("HistoricalLIDJIDs = %#v, want %#v", got, want)
	}
}

func TestHistoricalLIDJIDsFindsPurgeLedgerOnlyIdentity(t *testing.T) {
	db := openTestDB(t)
	lid := "888123456789@lid"
	if _, err := db.sql.Exec(`
		INSERT INTO message_payload_purges(chat_jid, msg_id, purged_at, deleted_at, deletion_reason)
		VALUES(?, 'mid', 3, 2, 'whatsapp-revoke')
	`, lid); err != nil {
		t.Fatal(err)
	}
	got, err := db.HistoricalLIDJIDs()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{lid}; !reflect.DeepEqual(got, want) {
		t.Fatalf("HistoricalLIDJIDs = %#v, want %#v", got, want)
	}
}

// A group member who only ever reported on our messages, never sending one,
// leaves an identity that no other table holds.
func TestHistoricalLIDJIDsFindsReceiptOnlyIdentity(t *testing.T) {
	db := openTestDB(t)
	group := "123456789@g.us"
	lid := "777123456789@lid"
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := db.UpsertChat(group, "group", "Friends", base); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID: group, MsgID: "g1", Timestamp: base, FromMe: true, Text: "hello",
	}); err != nil {
		t.Fatalf("UpsertMessage: %v", err)
	}
	if err := db.UpsertMessageReceipt(group, "g1", lid, "read", base); err != nil {
		t.Fatalf("UpsertMessageReceipt: %v", err)
	}

	got, err := db.HistoricalLIDJIDs()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{lid}; !reflect.DeepEqual(got, want) {
		t.Fatalf("HistoricalLIDJIDs = %#v, want %#v", got, want)
	}
}

func TestMigrateLIDReplayUndatedMarker(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	if _, err := db.sql.Exec("INSERT INTO chats(jid,kind,unread,unread_count) VALUES(?,'dm',1,0)", lid); err != nil {
		t.Fatal(err)
	}
	empty := uint32(0)
	if err := db.ApplyHistoryUnread(pn, &empty, false, 100, "deferred", 110); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || !c.Unread || c.UnreadCount != 0 {
		t.Fatalf("lost legacy marker: %v %d %v", c.Unread, c.UnreadCount, err)
	}
}

func TestMigrateLIDReplayMarkerAfterPartialRead(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	empty := uint32(0)
	if err := db.ApplyHistoryUnread(pn, &empty, false, 90, "old", 90); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkChatUnreadAt(lid, time.Unix(120, 0)); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"first", "second"} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: id, Text: id, Timestamp: time.Unix(int64(100+i), 0)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ClearChatUnreadThroughAt(lid, time.Unix(100, 0), []string{"first"}, true, time.Unix(130, 0)); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || !c.Unread || c.UnreadCount != 0 {
		t.Fatalf("partial read lost the manual marker: %v %d %v", c.Unread, c.UnreadCount, err)
	}
}

func TestMigrateLIDReplayHistoryCopy(t *testing.T) {
	db := openTestDB(t)
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	empty := uint32(0)
	if err := db.ApplyHistoryUnread(pn, &empty, false, 100, "snapshot", 110, "covered"); err != nil {
		t.Fatal(err)
	}
	for _, jid := range []string{lid, pn} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "new", Timestamp: time.Unix(120, 0), Text: "live", IncrementUnread: jid == lid}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || c.UnreadCount != 1 {
		t.Fatalf("history copy suppressed unread: %d %v", c.UnreadCount, err)
	}
}

func TestMigrateLIDReplaySameSecondClear(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	for _, first := range []string{lid, pn} {
		db := openTestDB(t)
		second := pn
		if first == pn {
			second = lid
		}
		count := uint32(1)
		if err := db.ApplyHistoryUnread(first, &count, false, 100, "old", 110); err != nil {
			t.Fatal(err)
		}
		count = 0
		if err := db.ApplyHistoryUnread(second, &count, false, 100, "new", 110); err != nil {
			t.Fatal(err)
		}
		if err := db.MigrateLIDToPN(lid, pn); err != nil {
			t.Fatal(err)
		}
		if c, err := db.GetChat(pn); err != nil || c.Unread {
			t.Fatalf("lost later clear: %d %v", c.UnreadCount, err)
		}
	}
}

func TestMigrateLIDReplayPendingBeforeMarker(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(100, 0)
	if err := db.ClearChatUnreadThroughAt(lid, at, []string{"read"}, true, at); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyHistoryUnread(lid, nil, true, 100, "marker", 100); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "read", Timestamp: at, Text: "read", IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || c.UnreadCount != 0 || !c.Unread {
		t.Fatalf("lost later marker while resolving read: %d %v %v", c.UnreadCount, c.Unread, err)
	}
}

func TestMigrateLIDReplayNewerMarker(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	count := uint32(1)
	if err := db.ApplyHistoryUnread(lid, &count, false, 100, "count", 110); err != nil {
		t.Fatal(err)
	}
	if err := db.ClearChatUnreadThroughAt(pn, time.Unix(100, 0), nil, true, time.Unix(120, 0)); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyHistoryUnread(lid, nil, true, 100, "marker", 130); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || c.UnreadCount != 0 || !c.Unread {
		t.Fatalf("expected only a marker: %d %v %v", c.UnreadCount, c.Unread, err)
	}
}

func TestMigrateLIDReplayLegacyPartialHistory(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	if err := db.SetChatUnreadCount(lid, 5); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: "later", Text: "unread", Timestamp: time.Unix(200, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := db.ClearChatUnreadThrough(pn, time.Unix(100, 0), nil); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || c.UnreadCount != 5 {
		t.Fatalf("partial local history replaced legacy count: %d %v", c.UnreadCount, err)
	}
}

func TestMigrateLIDReplayUnknownRemainder(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	count := uint32(5)
	if err := db.ApplyHistoryUnread(lid, &count, false, 200, "snapshot", 210); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: id, Text: "old", Timestamp: time.Unix(80, 0)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ClearChatUnreadThrough(pn, time.Unix(100, 0), nil); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || c.UnreadCount != 5 {
		t.Fatalf("partial read cleared unseen remainder: %d %v", c.UnreadCount, err)
	}
}

func TestMigrateLIDReplayPendingOtherAlias(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(100, 0)
	if err := db.ClearChatUnreadThroughAt(lid, at, []string{"read"}, true, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "read"} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: id, Timestamp: at, Text: "read", IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if c, err := db.GetChat(pn); err != nil || c.UnreadCount != 0 || c.Unread {
		t.Fatalf("unresolved read after identity merge: %d %v", c.UnreadCount, err)
	}
}

func TestMigrateLIDReplayState(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	for _, split := range []bool{false, true} {
		db := openTestDB(t)
		at := time.Unix(100, 0)
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		if split {
			must(db.ClearChatUnreadThroughAt(pn, at, []string{"pending-pn"}, true, time.Unix(200, 0)))
		}
		must(db.UpsertChat(lid, "dm", "Alice", at))
		must(db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: "anchor", Timestamp: at, Text: "first"}))
		must(db.ClearChatUnreadThroughAt(lid, at, []string{"anchor", "pending"}, true, time.Unix(200, 0)))
		if claimed, err := db.ClaimPollRetry(lid, "anchor", RetryMissingPoll); err != nil || !claimed {
			t.Fatalf("initial retry: %v %v", claimed, err)
		}
		must(db.MigrateLIDToPN(lid, pn))
		must(db.MigrateLIDToPN(lid, pn))
		must(db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "earlier", Timestamp: at.Add(-time.Second), Text: "old", IncrementUnread: true}))
		must(db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "pending", Timestamp: at.Add(time.Second), Text: "read", IncrementUnread: true}))
		if split {
			must(db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "pending-pn", Timestamp: at.Add(2 * time.Second), Text: "read", IncrementUnread: true}))
		}
		if chat, err := db.GetChat(pn); err != nil || chat.Unread || chat.UnreadCount != 0 {
			t.Fatalf("split=%v: read messages counted after migration: %d, %v", split, chat.UnreadCount, err)
		}
		if claimed, err := db.ClaimPollRetry(pn, "anchor", RetryMissingPoll); err != nil || claimed {
			t.Fatalf("repeated retry: %v %v", claimed, err)
		}
	}
}

func TestDeferredHistoryOrderingAcrossAliases(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	for _, mode := range []string{"timestamp", "lid-first", "pn-first"} {
		db := openTestDB(t)
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		at := time.Unix(100, 0)
		anchor, later := lid, pn
		if mode == "pn-first" {
			anchor, later = pn, lid
		}
		must(db.UpsertChat(lid, "dm", "Alice", at))
		must(db.UpsertChat(pn, "dm", "Alice", at))
		var ids []string
		if mode != "timestamp" {
			must(db.UpsertMessage(UpsertMessageParams{ChatJID: anchor, MsgID: "first", Timestamp: at, Text: "read"}))
			ids = []string{"first"}
		}
		must(db.BeginHistoryDelivery("snapshot"))
		must(db.ClearChatUnreadThroughAt(anchor, at, ids, true, at))
		must(db.UpsertMessage(UpsertMessageParams{ChatJID: later, MsgID: "later", Timestamp: at, Text: "unread"}))
		must(db.MigrateLIDToPN(lid, pn))
		count := uint32(2)
		must(db.ApplyHistoryUnread(pn, &count, false, 100, "snapshot", 100))
		if chat, err := db.GetChat(pn); err != nil || !chat.Unread || chat.UnreadCount != 1 {
			t.Errorf("%s: unread count=%d, want 1: %v", mode, chat.UnreadCount, err)
		}
	}
}

func TestMigrateLIDReplayDuplicateRead(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(100, 0)
	for _, item := range []struct{ chat, id string }{{lid, "first"}, {lid, "second"}, {pn, "first"}} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: item.chat, MsgID: item.id, Timestamp: at, Text: item.id, IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ClearChatUnreadThrough(pn, at, []string{"first"}); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if chat, err := db.GetChat(pn); err != nil || chat.UnreadCount != 1 {
		t.Fatalf("expected just the second message: %d %v", chat.UnreadCount, err)
	}
}

func TestMigrateLIDReplayUncoveredArrival(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	for _, tc := range []struct {
		covered uint64
		ids     []string
		want    int
	}{{0, nil, 1}, {100, []string{"different"}, 1}, {100, nil, 0}} {
		db := openTestDB(t)
		count := uint32(0)
		if err := db.ApplyHistoryUnread(pn, &count, false, tc.covered, "snapshot", 110, tc.ids...); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: "late", Timestamp: time.Unix(100, 0), Text: "new", IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
		if err := db.MigrateLIDToPN(lid, pn); err != nil {
			t.Fatal(err)
		}
		if chat, err := db.GetChat(pn); err != nil || chat.UnreadCount != tc.want {
			t.Errorf("snapshot=%+v: unread=%d: %v", tc, chat.UnreadCount, err)
		}
	}
}

func TestReplayReceiptAfterNewerCount(t *testing.T) {
	const chat = "2@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(100, 0)
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "read", Timestamp: at, Text: "read", IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := db.ClearChatUnreadThroughAt(chat, at, []string{"read"}, true, at); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			count := uint32(1)
			if err := db.ApplyHistoryUnread(chat, &count, false, 0, "snapshot", 110); err != nil {
				t.Fatal(err)
			}
		}
	}
	if c, err := db.GetChat(chat); err != nil || c.UnreadCount != 1 {
		t.Fatalf("replayed receipt superseded fresh count: %d %v", c.UnreadCount, err)
	}
}

func TestMigrateLIDReplayMarkerOnly(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	if err := db.SetChatUnreadCount(lid, 2); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyHistoryUnread(pn, nil, true, 0, "marker", 110); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if chat, err := db.GetChat(pn); err != nil || !chat.Unread || chat.UnreadCount != 2 {
		t.Fatalf("marker overwrote unread count: %v %d %v", chat.Unread, chat.UnreadCount, err)
	}
}

func TestMigrateLIDReplayNewerSnapshot(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	for _, newest := range []string{lid, pn} {
		db := openTestDB(t)
		old := pn
		if newest == pn {
			old = lid
		}
		count := uint32(1)
		if err := db.ApplyHistoryUnread(old, &count, false, 100, "old", 100); err != nil {
			t.Fatal(err)
		}
		count = 0
		if err := db.ApplyHistoryUnread(newest, &count, false, 100, "new", 110); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: old, MsgID: "later", Timestamp: time.Unix(120, 0), Text: "new", IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
		if err := db.MigrateLIDToPN(lid, pn); err != nil {
			t.Fatal(err)
		}
		if chat, err := db.GetChat(pn); err != nil || chat.UnreadCount != 1 {
			t.Fatalf("expected just the later arrival: %d %v", chat.UnreadCount, err)
		}
	}
}

func TestMigrateLIDReplayCoveredUnread(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	at := time.Unix(100, 0)
	for _, id := range []string{"older", "newer"} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: id, Timestamp: at, Text: id, IncrementUnread: true}); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute)
	}
	through := time.Unix(130, 0)
	if err := db.UpsertChat(pn, "dm", "Alice", through); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "anchor", Timestamp: through, Text: "read"}); err != nil {
		t.Fatal(err)
	}
	if err := db.ClearChatUnreadThrough(pn, through, []string{"anchor"}); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	if chat, err := db.GetChat(pn); err != nil || !chat.Unread || chat.UnreadCount != 1 {
		t.Fatalf("expected just the newer message: %v %d %v", chat.Unread, chat.UnreadCount, err)
	}
}

func TestMigrateLIDReplaySnapshots(t *testing.T) {
	const lid, pn = "1@lid", "2@s.whatsapp.net"
	db := openTestDB(t)
	empty, stale := uint32(0), uint32(4)
	for _, chat := range []string{lid, pn} {
		if err := db.ApplyHistoryUnread(chat, &empty, false, 100, chat, 110); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MarkChatUnreadAt(lid, time.Unix(120, 0)); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{lid, pn} {
		if err := db.ApplyHistoryUnread(pn, &stale, false, 100, id, 110); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ApplyHistoryUnread(pn, &empty, false, 100, "older-than-marker", 115); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "old", Timestamp: time.Unix(90, 0), Text: "old", IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if chat, err := db.GetChat(pn); err != nil || !chat.Unread || chat.UnreadCount != 0 {
		t.Fatalf("expected only the manual marker after replay: %v %d %v", chat.Unread, chat.UnreadCount, err)
	}
}

func TestMigrateLIDToPNMergesChatsAndMessages(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	group := "120363000000@g.us"
	if err := db.UpsertChat(pn, "dm", "Alice", base); err != nil {
		t.Fatalf("UpsertChat pn: %v", err)
	}
	if err := db.UpsertChat(lid, "unknown", lid, base.Add(10*time.Second)); err != nil {
		t.Fatalf("UpsertChat lid: %v", err)
	}
	if err := db.SetChatUnreadCount(pn, 2); err != nil {
		t.Fatalf("SetChatUnreadCount pn: %v", err)
	}
	if err := db.SetChatUnreadCount(lid, 3); err != nil {
		t.Fatalf("SetChatUnreadCount lid: %v", err)
	}
	if err := db.UpsertChat(group, "group", "Project", base); err != nil {
		t.Fatalf("UpsertChat group: %v", err)
	}

	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:   pn,
		MsgID:     "dupe",
		SenderJID: "",
		Timestamp: base,
	}); err != nil {
		t.Fatalf("UpsertMessage pn dupe: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:    lid,
		ChatName:   "Alice LID",
		MsgID:      "dupe",
		SenderJID:  lid,
		SenderName: "Alice",
		Timestamp:  base.Add(5 * time.Second),
		Text:       "from lid",
	}); err != nil {
		t.Fatalf("UpsertMessage lid dupe: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:         lid,
		ChatName:        "Alice LID",
		MsgID:           "lid-only",
		SenderJID:       lid,
		SenderName:      "Alice",
		Timestamp:       base.Add(6 * time.Second),
		Text:            "only on lid",
		QuotedMsgID:     "quoted-lid-only",
		QuotedSenderJID: lid,
	}); err != nil {
		t.Fatalf("UpsertMessage lid only: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:         group,
		MsgID:           "group",
		SenderJID:       lid,
		Timestamp:       base.Add(7 * time.Second),
		Text:            "group message",
		QuotedMsgID:     "quoted-group",
		QuotedSenderJID: lid,
	}); err != nil {
		t.Fatalf("UpsertMessage group: %v", err)
	}
	if err := db.UpsertPoll(Poll{
		ChatJID:         lid,
		MsgID:           "poll",
		SenderJID:       lid,
		Question:        "Dinner?",
		Options:         []string{"yes", "no"},
		SelectableCount: 1,
		CreatedAt:       base.Add(8 * time.Second),
	}); err != nil {
		t.Fatalf("UpsertPoll lid: %v", err)
	}
	if err := db.UpsertPoll(Poll{
		ChatJID:         pn,
		MsgID:           "poll",
		SenderJID:       pn,
		Question:        "Dinner?",
		Options:         []string{"yes", "no", "maybe"},
		SelectableCount: 1,
		CreatedAt:       base.Add(9 * time.Second),
	}); err != nil {
		t.Fatalf("UpsertPoll pn: %v", err)
	}
	if err := db.UpsertPoll(Poll{
		ChatJID:         group,
		MsgID:           "group-poll",
		SenderJID:       lid,
		Question:        "Group?",
		Options:         []string{"yes", "no"},
		SelectableCount: 1,
		CreatedAt:       base.Add(8 * time.Second),
	}); err != nil {
		t.Fatalf("UpsertPoll group: %v", err)
	}
	if err := db.UpsertPollVote(PollVote{
		ChatJID:   lid,
		PollMsgID: "poll",
		VoterJID:  lid,
		VoteMsgID: "older-vote",
		Selected:  []string{"yes"},
		VotedAt:   base.Add(8 * time.Second),
	}); err != nil {
		t.Fatalf("UpsertPollVote lid: %v", err)
	}
	if err := db.UpsertPollVote(PollVote{
		ChatJID:   pn,
		PollMsgID: "poll",
		VoterJID:  pn,
		VoteMsgID: "newer-vote",
		Selected:  []string{"no"},
		VotedAt:   base.Add(9 * time.Second),
	}); err != nil {
		t.Fatalf("UpsertPollVote pn: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN idempotent: %v", err)
	}

	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM chats WHERE jid = ?", lid); got != 0 {
		t.Fatalf("lid chat rows = %d, want 0", got)
	}
	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM messages WHERE chat_jid = ?", lid); got != 0 {
		t.Fatalf("lid chat message rows = %d, want 0", got)
	}
	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM messages WHERE sender_jid = ?", lid); got != 0 {
		t.Fatalf("lid sender rows = %d, want 0", got)
	}
	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM messages WHERE quoted_sender_jid = ?", lid); got != 0 {
		t.Fatalf("lid quoted sender rows = %d, want 0", got)
	}
	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM polls WHERE chat_jid = ? OR (sender_jid = ? AND chat_jid NOT GLOB '*@g.us')", lid, lid); got != 0 {
		t.Fatalf("lid poll rows = %d, want 0", got)
	}
	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM poll_votes WHERE chat_jid = ? OR voter_jid = ?", lid, lid); got != 0 {
		t.Fatalf("lid poll vote rows = %d, want 0", got)
	}
	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM messages WHERE chat_jid = ?", pn); got != 2 {
		t.Fatalf("pn message rows = %d, want 2", got)
	}

	chat, err := db.GetChat(pn)
	if err != nil {
		t.Fatalf("GetChat pn: %v", err)
	}
	if chat.Name != "Alice" {
		t.Fatalf("merged chat name = %q, want Alice", chat.Name)
	}
	if !chat.LastMessageTS.Equal(base.Add(10 * time.Second)) {
		t.Fatalf("merged chat timestamp = %s, want %s", chat.LastMessageTS, base.Add(10*time.Second))
	}
	if !chat.Unread || chat.UnreadCount != 5 {
		t.Fatalf("merged chat unread state = %+v, want unread count 5", chat)
	}

	dupe, err := db.GetMessage(pn, "dupe")
	if err != nil {
		t.Fatalf("GetMessage dupe: %v", err)
	}
	if dupe.Text != "from lid" {
		t.Fatalf("merged duplicate text = %q, want from lid", dupe.Text)
	}
	if dupe.SenderJID != pn {
		t.Fatalf("merged duplicate sender = %q, want %q", dupe.SenderJID, pn)
	}
	if !dupe.Timestamp.Equal(base.Add(5 * time.Second)) {
		t.Fatalf("merged duplicate timestamp = %s, want %s", dupe.Timestamp, base.Add(5*time.Second))
	}
	lidOnly, err := db.GetMessage(pn, "lid-only")
	if err != nil {
		t.Fatalf("GetMessage lid-only: %v", err)
	}
	if lidOnly.QuotedMsgID != "quoted-lid-only" || lidOnly.QuotedSenderJID != pn {
		t.Fatalf("lid-only quoted metadata = id %q sender %q", lidOnly.QuotedMsgID, lidOnly.QuotedSenderJID)
	}

	groupMsg, err := db.GetMessage(group, "group")
	if err != nil {
		t.Fatalf("GetMessage group: %v", err)
	}
	if groupMsg.SenderJID != pn {
		t.Fatalf("group sender = %q, want %q", groupMsg.SenderJID, pn)
	}
	if groupMsg.QuotedMsgID != "quoted-group" || groupMsg.QuotedSenderJID != pn {
		t.Fatalf("group quoted metadata = id %q sender %q", groupMsg.QuotedMsgID, groupMsg.QuotedSenderJID)
	}

	poll, err := db.GetPoll(pn, "poll")
	if err != nil {
		t.Fatalf("GetPoll migrated: %v", err)
	}
	if poll.SenderJID != pn {
		t.Fatalf("migrated poll sender = %q, want %q", poll.SenderJID, pn)
	}
	if !reflect.DeepEqual(poll.Options, []string{"yes", "no", "maybe"}) {
		t.Fatalf("migrated poll options = %#v, want yes/no/maybe", poll.Options)
	}
	groupPoll, err := db.GetPoll(group, "group-poll")
	if err != nil {
		t.Fatalf("GetPoll group: %v", err)
	}
	if groupPoll.SenderJID != lid {
		t.Fatalf("group poll sender = %q, want %q", groupPoll.SenderJID, lid)
	}
	votes, err := db.ListPollVotes(pn, "poll")
	if err != nil {
		t.Fatalf("ListPollVotes migrated: %v", err)
	}
	if len(votes) != 1 || votes[0].VoterJID != pn || votes[0].VoteMsgID != "newer-vote" || !reflect.DeepEqual(votes[0].Selected, []string{"no"}) {
		t.Fatalf("migrated votes = %+v", votes)
	}

	lids, err := db.HistoricalLIDJIDs()
	if err != nil {
		t.Fatalf("HistoricalLIDJIDs after migrate: %v", err)
	}
	if len(lids) != 0 {
		t.Fatalf("HistoricalLIDJIDs after migrate = %#v, want none", lids)
	}
}

func TestMigrateLIDToPNMergesGroupIdentities(t *testing.T) {
	db := openTestDB(t)
	lid := "999123456789@lid"
	pn := "15551234567@s.whatsapp.net"
	group := "120363000000@g.us"
	if err := db.UpsertGroup(group, "Project", lid, time.Time{}); err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}
	if _, err := db.sql.Exec(`
		INSERT INTO group_participants(group_jid, user_jid, role, updated_at)
		VALUES (?, ?, 'member', 1), (?, ?, 'admin', 2)
	`, group, pn, group, lid); err != nil {
		t.Fatalf("insert participants: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN idempotent: %v", err)
	}

	groups, err := db.ListGroups("Project", 1)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 1 || groups[0].OwnerJID != pn {
		t.Fatalf("groups = %+v, want owner %q", groups, pn)
	}
	if got := countRows(t, db.sql, "SELECT COUNT(*) FROM group_participants WHERE group_jid = ?", group); got != 1 {
		t.Fatalf("participant rows = %d, want 1", got)
	}
	var userJID, role string
	var updatedAt int64
	if err := db.sql.QueryRow(`
		SELECT user_jid, role, updated_at
		FROM group_participants
		WHERE group_jid = ?
	`, group).Scan(&userJID, &role, &updatedAt); err != nil {
		t.Fatalf("query participant: %v", err)
	}
	if userJID != pn || role != "admin" || updatedAt != 2 {
		t.Fatalf("participant = (%q, %q, %d), want (%q, admin, 2)", userJID, role, updatedAt, pn)
	}
}

func TestMigrateLIDToPNPreservesButtons(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	if err := db.UpsertChat(lid, "dm", "Alice", base); err != nil {
		t.Fatalf("UpsertChat lid: %v", err)
	}

	want := []Button{
		{Type: "url", DisplayText: "Buy flights", URL: "https://example.com/flights"},
		{Type: "quick_reply", DisplayText: "No thanks", ID: "no"},
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:   lid,
		MsgID:     "tmpl1",
		SenderJID: lid,
		Timestamp: base,
		Text:      "Check our deals",
		Buttons:   want,
	}); err != nil {
		t.Fatalf("UpsertMessage: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}

	msg, err := db.GetMessage(pn, "tmpl1")
	if err != nil {
		t.Fatalf("GetMessage after migration: %v", err)
	}
	if len(msg.Buttons) != len(want) {
		t.Fatalf("expected %d buttons after migration, got %d: %+v", len(want), len(msg.Buttons), msg.Buttons)
	}
	for i, b := range want {
		got := msg.Buttons[i]
		if got.Type != b.Type || got.DisplayText != b.DisplayText || got.ID != b.ID || got.URL != b.URL {
			t.Fatalf("button[%d]: got %+v, want %+v", i, got, b)
		}
	}
}

func TestMigrateLIDToPNPreservesMessageReceipts(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	if err := db.UpsertChat(lid, "dm", "Alice", base); err != nil {
		t.Fatalf("UpsertChat lid: %v", err)
	}
	for _, id := range []string{"m1", "m2"} {
		if err := db.UpsertMessage(UpsertMessageParams{
			ChatJID: lid, MsgID: id, Timestamp: base, FromMe: true, Text: "hello",
		}); err != nil {
			t.Fatalf("UpsertMessage %s: %v", id, err)
		}
	}
	if err := db.UpsertMessageReceipt(lid, "m1", lid, "read", base.Add(time.Minute)); err != nil {
		t.Fatalf("UpsertMessageReceipt read: %v", err)
	}
	if err := db.UpsertMessageReceipt(lid, "m2", lid, "delivered", base.Add(time.Minute)); err != nil {
		t.Fatalf("UpsertMessageReceipt delivered: %v", err)
	}
	// The phone identity already knows less about the same message.
	if err := db.UpsertChat(pn, "dm", "Alice", base); err != nil {
		t.Fatalf("UpsertChat pn: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID: pn, MsgID: "m1", Timestamp: base, FromMe: true, Text: "hello",
	}); err != nil {
		t.Fatalf("UpsertMessage pn: %v", err)
	}
	if err := db.UpsertMessageReceipt(pn, "m1", pn, "delivered", base); err != nil {
		t.Fatalf("UpsertMessageReceipt pn: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}

	read, err := db.MessageReceipts(pn, "m1")
	if err != nil {
		t.Fatalf("MessageReceipts m1: %v", err)
	}
	// One recipient under two identities is still one recipient, at the furthest
	// state either identity reached.
	if read.Delivered != 1 || read.Read != 1 {
		t.Fatalf("m1 = %+v, want one recipient counted as having read it", read)
	}
	delivered, err := db.MessageReceipts(pn, "m2")
	if err != nil {
		t.Fatalf("MessageReceipts m2: %v", err)
	}
	if delivered.Delivered != 1 || delivered.Read != 0 {
		t.Fatalf("m2 = %+v, want the delivery carried across", delivered)
	}
	if left := countRows(t, db.sql, `SELECT COUNT(*) FROM message_receipts WHERE chat_jid = ? OR recipient_jid = ?`, lid, lid); left != 0 {
		t.Fatalf("%d receipts left behind under the lid identity", left)
	}
}

// The upgrade path end to end: a store that already holds a receipt whose
// recipient is only known by LID must surface that identity, reconcile it, and
// then count the same member once when they report again under their number.
func TestExistingStoreReconcilesAReceiptOnlyGroupRecipient(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	group := "123456789@g.us"
	pn := "15551234567@s.whatsapp.net"
	lid := "777123456789@lid"

	if err := db.UpsertChat(group, "group", "Friends", base); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID: group, MsgID: "g1", Timestamp: base, FromMe: true, Text: "hello",
	}); err != nil {
		t.Fatalf("UpsertMessage: %v", err)
	}
	if err := db.UpsertMessageReceipt(group, "g1", lid, "delivered", base); err != nil {
		t.Fatalf("UpsertMessageReceipt lid: %v", err)
	}

	found, err := db.HistoricalLIDJIDs()
	if err != nil {
		t.Fatalf("HistoricalLIDJIDs: %v", err)
	}
	if !slices.Contains(found, lid) {
		t.Fatalf("HistoricalLIDJIDs = %#v, want it to surface the receipt-only identity", found)
	}
	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}

	// The same member reads it later, now reporting under their phone number.
	if err := db.UpsertMessageReceipt(group, "g1", pn, "read", base.Add(time.Hour)); err != nil {
		t.Fatalf("UpsertMessageReceipt pn: %v", err)
	}
	counts, err := db.MessageReceipts(group, "g1")
	if err != nil {
		t.Fatalf("MessageReceipts: %v", err)
	}
	if counts.Delivered != 1 || counts.Read != 1 {
		t.Fatalf("counts = %+v, want one member counted once, as having read it", counts)
	}
}

func TestMigrateLIDToPNRewritesGroupReceiptRecipients(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	group := "123456789@g.us"
	if err := db.UpsertChat(group, "group", "Friends", base); err != nil {
		t.Fatalf("UpsertChat group: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID: group, MsgID: "g1", Timestamp: base, FromMe: true, Text: "hello",
	}); err != nil {
		t.Fatalf("UpsertMessage: %v", err)
	}
	// The same member reported twice in the same group, once under each identity.
	if err := db.UpsertMessageReceipt(group, "g1", lid, "read", base.Add(time.Minute)); err != nil {
		t.Fatalf("UpsertMessageReceipt lid: %v", err)
	}
	if err := db.UpsertMessageReceipt(group, "g1", pn, "delivered", base); err != nil {
		t.Fatalf("UpsertMessageReceipt pn: %v", err)
	}
	if err := db.UpsertChat(lid, "dm", "Alice", base); err != nil {
		t.Fatalf("UpsertChat lid: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}

	counts, err := db.MessageReceipts(group, "g1")
	if err != nil {
		t.Fatalf("MessageReceipts: %v", err)
	}
	if counts.Delivered != 1 || counts.Read != 1 {
		t.Fatalf("group message = %+v, want one member counted once, as having read it", counts)
	}
}

func TestMigrateLIDToPNPreservesDeletedMessagePayload(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	if err := db.UpsertChat(lid, "dm", "Alice", base); err != nil {
		t.Fatalf("UpsertChat lid: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:         lid,
		MsgID:           "deleted-reply",
		SenderJID:       lid,
		Timestamp:       base,
		QuotedMsgID:     "quoted",
		QuotedSenderJID: lid,
		Text:            "retained reply",
		MediaType:       "document",
		Filename:        "proof.pdf",
		DeletedForMe:    true,
	}); err != nil {
		t.Fatalf("UpsertMessage: %v", err)
	}
	if _, err := db.sql.Exec(`UPDATE messages SET quoted_msg_id = ?, quoted_sender_jid = ? WHERE chat_jid = ? AND msg_id = ?`, "quoted", lid, lid, "deleted-reply"); err != nil {
		t.Fatalf("seed legacy quoted metadata: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}

	msg, err := db.GetMessage(pn, "deleted-reply")
	if err != nil {
		t.Fatalf("GetMessage after migration: %v", err)
	}
	if !msg.DeletedForMe {
		t.Fatalf("DeletedForMe = false")
	}
	if msg.QuotedMsgID != "quoted" || msg.QuotedSenderJID != pn {
		t.Fatalf("deleted quoted metadata = id %q sender %q", msg.QuotedMsgID, msg.QuotedSenderJID)
	}
	if msg.Text != "retained reply" || msg.MediaType != "document" || msg.Filename != "proof.pdf" {
		t.Fatalf("deleted payload = %+v", msg)
	}
	if msg.DeletedAt == nil || msg.DeletionReason != MessageDeletionReasonWhatsAppDeleteForMe {
		t.Fatalf("deleted tombstone = %v %q", msg.DeletedAt, msg.DeletionReason)
	}
}

func TestMigrateLIDToPNPreservesPayloadPurgeSuppression(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	for _, chat := range []string{pn, lid} {
		if err := db.UpsertChat(chat, "dm", "Alice", base); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"purged-lid", "purged-pn", "ledger-lid", "ledger-pn"} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: id, Timestamp: base, Text: "pn payload"}); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: id, Timestamp: base, Text: "lid payload"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MarkMessageRevoked(lid, "purged-lid"); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeMessage(lid, "purged-lid"); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkMessageRevoked(pn, "purged-pn"); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeMessage(pn, "purged-pn"); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkMessageRevoked(lid, "ledger-lid"); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeMessage(lid, "ledger-lid"); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkMessageRevoked(pn, "ledger-pn"); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeMessage(pn, "ledger-pn"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`DELETE FROM messages WHERE (chat_jid = ? AND msg_id = ?) OR (chat_jid = ? AND msg_id = ?)`, lid, "ledger-lid", pn, "ledger-pn"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPoll(Poll{ChatJID: pn, MsgID: "ledger-lid", Question: "destination-only secret", Options: []string{"secret"}, CreatedAt: base}); err != nil {
		t.Fatal(err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"purged-lid", "purged-pn", "ledger-lid"} {
		msg, err := db.GetMessage(pn, id)
		if err != nil {
			t.Fatal(err)
		}
		if msg.PayloadPurgedAt == nil || msg.Text != "" {
			t.Fatalf("%s purge suppression after LID migration = %+v", id, msg)
		}
	}
	var messageCount, purgeCount int
	if err := db.sql.QueryRow(`SELECT count(*) FROM messages WHERE chat_jid = ? AND msg_id = ?`, pn, "ledger-pn").Scan(&messageCount); err != nil {
		t.Fatal(err)
	}
	if err := db.sql.QueryRow(`SELECT count(*) FROM message_payload_purges WHERE chat_jid = ? AND msg_id = ?`, pn, "ledger-pn").Scan(&purgeCount); err != nil {
		t.Fatal(err)
	}
	if messageCount != 0 || purgeCount != 1 {
		t.Fatalf("destination-ledger suppression counts: messages=%d purges=%d", messageCount, purgeCount)
	}
	if got := countRows(t, db.sql, `SELECT count(*) FROM polls WHERE msg_id = 'ledger-lid'`); got != 0 {
		t.Fatalf("destination-only purged poll rows = %d", got)
	}
}

func TestMigrateLIDToPNPreservesEditedState(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	if err := db.UpsertChat(pn, "dm", "Alice", base); err != nil {
		t.Fatalf("UpsertChat pn: %v", err)
	}
	if err := db.UpsertChat(lid, "dm", "Alice", base); err != nil {
		t.Fatalf("UpsertChat lid: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:     pn,
		MsgID:       "mid",
		SenderJID:   pn,
		Timestamp:   base,
		Text:        "original",
		DisplayText: "original",
	}); err != nil {
		t.Fatalf("UpsertMessage pn original: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:     lid,
		MsgID:       "mid",
		SenderJID:   lid,
		Timestamp:   base.Add(time.Minute),
		Text:        "edited",
		DisplayText: "edited",
		Edited:      true,
	}); err != nil {
		t.Fatalf("UpsertMessage lid edited: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}

	msg, err := db.GetMessage(pn, "mid")
	if err != nil {
		t.Fatalf("GetMessage after migration: %v", err)
	}
	if msg.Text != "edited" || msg.DisplayText != "edited" {
		t.Fatalf("migration lost edited body: %+v", msg)
	}
	if !msg.Timestamp.Equal(base) {
		t.Fatalf("timestamp = %s, want original timestamp", msg.Timestamp)
	}

	var edited, editedTS int64
	if err := db.sql.QueryRow(`SELECT edited, edited_ts FROM messages WHERE chat_jid = ? AND msg_id = ?`, pn, "mid").Scan(&edited, &editedTS); err != nil {
		t.Fatalf("query edited metadata: %v", err)
	}
	if edited != 1 || editedTS != base.Add(time.Minute).Unix() {
		t.Fatalf("edited metadata = (%d, %d), want (1, %d)", edited, editedTS, base.Add(time.Minute).Unix())
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID:     pn,
		MsgID:       "mid",
		SenderJID:   pn,
		Timestamp:   base,
		Text:        "original again",
		DisplayText: "original again",
	}); err != nil {
		t.Fatalf("UpsertMessage original after migration: %v", err)
	}
	msg, err = db.GetMessage(pn, "mid")
	if err != nil {
		t.Fatalf("GetMessage after original: %v", err)
	}
	if msg.Text != "edited" {
		t.Fatalf("original upsert clobbered migrated edit: %q", msg.Text)
	}
}

func TestMigrateLIDToPNMovesMessageLocations(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	if err := db.UpsertChat(lid, "unknown", lid, base); err != nil {
		t.Fatalf("UpsertChat lid: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID: lid, MsgID: "LOC-1", Timestamp: base, MediaType: "location",
		DisplayText: "Sent location",
	}); err != nil {
		t.Fatalf("UpsertMessage: %v", err)
	}
	if err := db.UpsertMessageLocation(MessageLocation{
		ChatJID: lid, MsgID: "LOC-1", Latitude: 51.4779, Longitude: -0.0015, Name: "Head office",
	}); err != nil {
		t.Fatalf("UpsertMessageLocation: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}

	moved, err := db.GetMessageLocation(pn, "LOC-1")
	if err != nil {
		t.Fatalf("GetMessageLocation pn: %v", err)
	}
	if moved.Latitude != 51.4779 || moved.Longitude != -0.0015 {
		t.Fatalf("coordinates = %v,%v", moved.Latitude, moved.Longitude)
	}
	if moved.Name != "Head office" {
		t.Fatalf("name = %q", moved.Name)
	}
	if _, err := db.GetMessageLocation(lid, "LOC-1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("lid location retained: err = %v", err)
	}
}

func TestMigrateLIDToPNDropsPurgedMessageLocations(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	pn := "15551234567@s.whatsapp.net"
	lid := "999123456789@lid"
	if err := db.UpsertChat(lid, "unknown", lid, base); err != nil {
		t.Fatalf("UpsertChat lid: %v", err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID: lid, MsgID: "LOC-1", Timestamp: base, MediaType: "location",
		DisplayText: "Sent location",
	}); err != nil {
		t.Fatalf("UpsertMessage: %v", err)
	}
	if err := db.UpsertMessageLocation(MessageLocation{
		ChatJID: lid, MsgID: "LOC-1", Latitude: 51.4779, Longitude: -0.0015,
	}); err != nil {
		t.Fatalf("UpsertMessageLocation: %v", err)
	}
	if err := db.MarkMessageRevoked(lid, "LOC-1"); err != nil {
		t.Fatalf("MarkMessageRevoked: %v", err)
	}
	if err := db.PurgeMessage(lid, "LOC-1"); err != nil {
		t.Fatalf("PurgeMessage: %v", err)
	}

	if err := db.MigrateLIDToPN(lid, pn); err != nil {
		t.Fatalf("MigrateLIDToPN: %v", err)
	}

	if _, err := db.GetMessageLocation(pn, "LOC-1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("purged coordinates resurfaced under the phone identity: err = %v", err)
	}
}

func TestGroupAuthorLIDPreservedOnMigrationAndClearedOnPurge(t *testing.T) {
	db := openTestDB(t)
	const group = "12345@g.us"
	const lid = "54321@lid"
	if err := db.UpsertChat(group, "group", "Fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: group, MsgID: "old", SenderJID: lid, Text: "fixture", Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateLIDToPN(lid, "15550001234@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	msg, err := db.GetMessage(group, "old")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := db.GroupAuthorLID(msg); err != nil || got != lid {
		t.Fatalf("identity=%s err=%v", got, err)
	}
	if err := db.MarkMessageRevoked(group, "old"); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeMessage(group, "old"); err != nil {
		t.Fatal(err)
	}
	var present bool
	if err := db.sql.QueryRow("SELECT group_author_lid IS NOT NULL FROM messages WHERE chat_jid=? AND msg_id=?", group, "old").Scan(&present); err != nil || present {
		t.Fatalf("retained identity=%t err=%v", present, err)
	}
}

func TestGroupAuthorLIDConflictingLegacyReplay(t *testing.T) {
	db := openTestDB(t)
	const group = "12345@g.us"
	if err := db.UpsertChat(group, "group", "Fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	p := UpsertMessageParams{ChatJID: group, MsgID: "old", SenderJID: "111@lid", Timestamp: time.Now(), Text: "original"}
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.GroupAuthorLID = "222@lid"
	p.SenderJID = "15550001111@s.whatsapp.net"
	p.Timestamp = p.Timestamp.Add(time.Minute)
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	msg, err := db.GetMessage(group, "old")
	if err != nil {
		t.Fatal(err)
	}
	if lid, err := db.GroupAuthorLID(msg); err != nil || lid != "" {
		t.Fatalf("conflicting identity=%q err=%v", lid, err)
	}
}

func TestGroupAuthorLIDIdenticalOriginalReplay(t *testing.T) {
	db := openTestDB(t)
	const group = "12345@g.us"
	if err := db.UpsertChat(group, "group", "Fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"same", "different", "placeholder", "other-placeholder"} {
		p := UpsertMessageParams{ChatJID: group, MsgID: id, SenderJID: "15550001111@s.whatsapp.net", Timestamp: time.Now(), Text: "original"}
		if id == "placeholder" || id == "other-placeholder" {
			p.Text, p.DisplayText = "", "(message)"
		}
		if err := db.UpsertMessage(p); err != nil {
			t.Fatal(err)
		}
		p.GroupAuthorLID = "222@lid"
		p.Text, p.DisplayText = "original", "original"
		want := p.GroupAuthorLID
		if id == "other-placeholder" {
			p.SenderJID, want = "15550002222@s.whatsapp.net", ""
		}
		if id == "different" {
			p.Text, want = "different", ""
		}
		if err := db.UpsertMessage(p); err != nil {
			t.Fatal(err)
		}
		msg, err := db.GetMessage(group, id)
		if err != nil {
			t.Fatal(err)
		}
		if lid, err := db.GroupAuthorLID(msg); err != nil || lid != want {
			t.Errorf("replayed identity=%q want=%q err=%v", lid, want, err)
		}
	}
}

func TestGroupAuthorLIDCannotRebindPhoneOnlyHistory(t *testing.T) {
	db := openTestDB(t)
	const group = "12345@g.us"
	if err := db.UpsertChat(group, "group", "Fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	p := UpsertMessageParams{ChatJID: group, MsgID: "old", SenderJID: "15550001111@s.whatsapp.net", Timestamp: time.Now(), Text: "original"}
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.GroupAuthorLID = "222@lid"
	p.SenderJID = "15550002222@s.whatsapp.net"
	p.Timestamp = p.Timestamp.Add(-time.Minute)
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	msg, err := db.GetMessage(group, "old")
	if err != nil {
		t.Fatal(err)
	}
	if lid, err := db.GroupAuthorLID(msg); err != nil || lid != "" {
		t.Fatalf("rebound identity=%q err=%v", lid, err)
	}
}

func TestGroupAuthorLIDPhoneOnlyMediaReplay(t *testing.T) {
	db := openTestDB(t)
	const group = "12345@g.us"
	if err := db.UpsertChat(group, "group", "Fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	p := UpsertMessageParams{ChatJID: group, MsgID: "photo", SenderJID: "15550001111@s.whatsapp.net",
		GroupAuthorLID: "111@lid", Timestamp: time.Now(), MediaType: "image", MediaCaption: "hi", MediaKey: []byte("key"), FileSHA256: []byte("photo")}
	for _, want := range []string{"111@lid", "111@lid", ""} {
		if want == "" {
			p.FileSHA256 = []byte("changed")
		}
		if err := db.UpsertMessage(p); err != nil {
			t.Fatal(err)
		}
		msg, err := db.GetMessage(group, p.MsgID)
		if err != nil {
			t.Fatal(err)
		}
		if lid, err := db.GroupAuthorLID(msg); err != nil || lid != want {
			t.Fatalf("media author=%q want=%q err=%v", lid, want, err)
		}
		p.GroupAuthorLID = ""
	}
}

func TestGroupAuthorLIDCannotQuoteReplacementPayload(t *testing.T) {
	db := openTestDB(t)
	const group = "12345@g.us"
	if err := db.UpsertChat(group, "group", "Fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"phone", "edit", "different-lid", "same-phone"} {
		p := UpsertMessageParams{ChatJID: group, MsgID: id, GroupAuthorLID: "111@lid", SenderJID: "15550001111@s.whatsapp.net", Timestamp: time.Now(), Text: "original"}
		if err := db.UpsertMessage(p); err != nil {
			t.Fatal(err)
		}
		p.GroupAuthorLID, p.Text = "", "replacement"
		if id != "same-phone" {
			p.SenderJID = "15550002222@s.whatsapp.net"
		}
		if id == "different-lid" {
			p.GroupAuthorLID = "222@lid"
		}
		p.Edited = id == "edit" || id == "different-lid"
		p.Timestamp = p.Timestamp.Add(time.Minute)
		if err := db.UpsertMessage(p); err != nil {
			t.Fatal(err)
		}
		msg, err := db.GetMessage(group, id)
		if err != nil || msg.Text != p.Text {
			t.Fatalf("replacement=%q err=%v", msg.Text, err)
		}
		if lid, err := db.GroupAuthorLID(msg); err != nil || lid != "" {
			t.Errorf("%s: retained old author %q err=%v", id, lid, err)
		}
	}
}

func TestGroupAuthorLIDWhenOriginalFollowsEdit(t *testing.T) {
	db := openTestDB(t)
	const group = "12345@g.us"
	if err := db.UpsertChat(group, "group", "Fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	p := UpsertMessageParams{ChatJID: group, MsgID: "edited", SenderJID: "15550001111@s.whatsapp.net", Timestamp: time.Now(), Text: "edit", Edited: true}
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.Edited, p.ResolvePendingRead, p.GroupAuthorLID = false, true, "111@lid"
	p.Text = "original"
	p.Timestamp = p.Timestamp.Add(-time.Minute)
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	msg, err := db.GetMessage(group, p.MsgID)
	if err != nil {
		t.Fatal(err)
	}
	if lid, err := db.GroupAuthorLID(msg); err != nil || lid != p.GroupAuthorLID {
		t.Fatalf("missing identity=%q err=%v", lid, err)
	}
}
