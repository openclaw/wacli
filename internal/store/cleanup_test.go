package store

import (
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"
)

func seedChatMessage(t *testing.T, db *DB, jid, kind string, at time.Time) {
	t.Helper()
	if err := db.UpsertChat(jid, kind, "Chat", at); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{
		ChatJID: jid, MsgID: "msg1", Timestamp: at, Text: "hello",
	}); err != nil {
		t.Fatal(err)
	}
}

func seedCleanupChat(t *testing.T, db *DB, jid, kind, sender string, at time.Time) {
	t.Helper()
	seedChatMessage(t, db, jid, kind, at)
	if err := db.SetStarred(SetStarredParams{
		ChatJID: jid, MsgID: "msg1", SenderJID: sender, Starred: true, StarredAt: at,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPoll(Poll{
		ChatJID: jid, MsgID: "poll1", Question: "Lunch?", Options: []string{"yes", "no"}, CreatedAt: at,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPollVote(PollVote{
		ChatJID: jid, PollMsgID: "poll1", VoterJID: "voter@s.whatsapp.net",
		VoteMsgID: "vote1", Selected: []string{"yes"}, VotedAt: at,
	}); err != nil {
		t.Fatal(err)
	}
	checkCleanupRows(t, db, jid, 1)
}

func checkCleanupRows(t *testing.T, db *DB, jid string, want int) {
	t.Helper()
	if got, err := db.CountChatMessages(jid); err != nil || got != int64(want) {
		t.Fatalf("CountChatMessages(%s) = %d, %v, want %d", jid, got, err, want)
	}
	for _, table := range []string{"starred", "polls", "poll_votes"} {
		if got := countRows(t, db.sql, "SELECT COUNT(*) FROM "+table+" WHERE chat_jid = ?", jid); got != want {
			t.Errorf("%s has %d rows in %s, want %d", jid, got, table, want)
		}
	}
}

func checkChatDeleted(t *testing.T, db *DB, jid string) {
	t.Helper()
	if _, err := db.GetChat(jid); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetChat(%s) after deletion = %v, want sql.ErrNoRows", jid, err)
	}
	checkCleanupRows(t, db, jid, 0)
}

func TestDeleteChat(t *testing.T) {
	db := openTestDB(t)
	const jid = "123@s.whatsapp.net"
	seedCleanupChat(t, db, jid, "dm", jid, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	if err := db.DeleteChat(jid); err != nil {
		t.Fatal(err)
	}
	checkChatDeleted(t, db, jid)
}

func TestDeleteChatsOlderThan(t *testing.T) {
	db := openTestDB(t)
	const old, recent = "old@s.whatsapp.net", "recent@s.whatsapp.net"
	now := time.Now().UTC()
	seedCleanupChat(t, db, old, "dm", old, now.AddDate(0, 0, -200))
	seedCleanupChat(t, db, recent, "dm", recent, now.AddDate(0, 0, -30))

	deleted, err := db.DeleteChatsOlderThan(180)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteChatsOlderThan = %d, %v, want 1", deleted, err)
	}
	checkChatDeleted(t, db, old)
	if c, err := db.GetChat(recent); err != nil || c.JID != recent {
		t.Fatalf("GetChat(%s) = %v, %v", recent, c, err)
	}
	checkCleanupRows(t, db, recent, 1)
}

func TestListChatsOlderThan(t *testing.T) {
	db := openTestDB(t)
	now := time.Now().UTC()
	seedChatMessage(t, db, "old@s.whatsapp.net", "dm", now.AddDate(0, 0, -200))
	seedChatMessage(t, db, "recent@s.whatsapp.net", "dm", now.AddDate(0, 0, -30))

	if err := db.SetChatUnreadCount("old@s.whatsapp.net", 4); err != nil {
		t.Fatal(err)
	}
	chats, err := db.ListChatsOlderThan(180)
	if err != nil || len(chats) != 1 || chats[0].JID != "old@s.whatsapp.net" {
		t.Fatalf("ListChatsOlderThan = %v, %v, want only the old chat", chats, err)
	}
	want, err := db.GetChat("old@s.whatsapp.net")
	if err != nil || chats[0] != want {
		t.Fatalf("old chat = %+v, GetChat = %+v, %v", chats[0], want, err)
	}
}

func TestListChatsOlderThanSkipsUnknownActivity(t *testing.T) {
	db := openTestDB(t)

	if err := db.UpsertChat("unknown@s.whatsapp.net", "dm", "Unknown", time.Time{}); err != nil {
		t.Fatalf("UpsertChat unknown: %v", err)
	}

	chats, err := db.ListChatsOlderThan(1)
	if err != nil {
		t.Fatalf("ListChatsOlderThan: %v", err)
	}
	if len(chats) != 0 {
		t.Fatalf("expected unknown-activity chat to be skipped, got %#v", chats)
	}

	deleted, err := db.DeleteChatsOlderThan(1)
	if err != nil {
		t.Fatalf("DeleteChatsOlderThan: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("expected 0 deleted, got %d", deleted)
	}
}

func TestDeleteGroup(t *testing.T) {
	db := openTestDB(t)

	created := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := db.UpsertGroup("12345@g.us", "Test Group", "owner@s.whatsapp.net", created); err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}

	if err := db.DeleteGroup("12345@g.us"); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}

	groups, err := db.ListGroups("", 10)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 0 {
		t.Fatalf("expected 0 groups after delete, got %d", len(groups))
	}
}

func TestDeleteGroupLocalDataDeletesGroupChatAndMessages(t *testing.T) {
	db := openTestDB(t)
	const jid = "12345@g.us"
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := db.UpsertGroup(jid, "Test Group", "owner@s.whatsapp.net", now); err != nil {
		t.Fatal(err)
	}
	seedCleanupChat(t, db, jid, "group", "sender@s.whatsapp.net", now)
	if err := db.DeleteGroupLocalData(jid); err != nil {
		t.Fatal(err)
	}
	if groups, err := db.ListGroups("", 10); err != nil || len(groups) != 0 {
		t.Fatalf("ListGroups after deletion = %v, %v, want no groups", groups, err)
	}
	checkChatDeleted(t, db, jid)
}

func seedLeftAndActiveGroups(t *testing.T, db *DB) {
	t.Helper()

	created := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	leftAt := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)

	if err := db.UpsertGroup("active@g.us", "Active Group", "owner@s.whatsapp.net", created); err != nil {
		t.Fatalf("UpsertGroup active: %v", err)
	}
	if err := db.UpsertGroup("left@g.us", "Left Group", "owner@s.whatsapp.net", created); err != nil {
		t.Fatalf("UpsertGroup left: %v", err)
	}

	if _, err := db.MarkGroupLeft("left@g.us", leftAt); err != nil {
		t.Fatalf("MarkGroupLeft: %v", err)
	}
}

func TestListLeftGroups(t *testing.T) {
	db := openTestDB(t)
	seedLeftAndActiveGroups(t, db)

	leftGroups, err := db.ListLeftGroups()
	if err != nil {
		t.Fatalf("ListLeftGroups: %v", err)
	}
	if len(leftGroups) != 1 {
		t.Fatalf("expected 1 left group, got %d", len(leftGroups))
	}
	if leftGroups[0].JID != "left@g.us" {
		t.Fatalf("expected left@g.us, got %s", leftGroups[0].JID)
	}
}

func TestDeleteLeftGroups(t *testing.T) {
	db := openTestDB(t)
	seedLeftAndActiveGroups(t, db)

	deleted, err := db.DeleteLeftGroups()
	if err != nil {
		t.Fatalf("DeleteLeftGroups: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 deleted, got %d", deleted)
	}

	groups, err := db.ListGroups("", 10)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("expected 1 active group remaining, got %d", len(groups))
	}
	if groups[0].JID != "active@g.us" {
		t.Fatalf("expected active@g.us, got %s", groups[0].JID)
	}
}

func TestDeleteLeftGroupsOlderThan(t *testing.T) {
	db := openTestDB(t)

	now := time.Now().UTC()
	created := now.AddDate(0, 0, -365)
	oldLeft := now.AddDate(0, 0, -200)
	recentLeft := now.AddDate(0, 0, -30)

	if err := db.UpsertGroup("old-left@g.us", "Old Left", "owner@s.whatsapp.net", created); err != nil {
		t.Fatalf("UpsertGroup old-left: %v", err)
	}
	if err := db.UpsertGroup("recent-left@g.us", "Recent Left", "owner@s.whatsapp.net", created); err != nil {
		t.Fatalf("UpsertGroup recent-left: %v", err)
	}

	if _, err := db.MarkGroupLeft("old-left@g.us", oldLeft); err != nil {
		t.Fatalf("MarkGroupLeft old: %v", err)
	}
	if _, err := db.MarkGroupLeft("recent-left@g.us", recentLeft); err != nil {
		t.Fatalf("MarkGroupLeft recent: %v", err)
	}

	deleted, err := db.DeleteLeftGroupsOlderThan(180)
	if err != nil {
		t.Fatalf("DeleteLeftGroupsOlderThan: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 deleted, got %d", deleted)
	}

	leftGroups, err := db.ListLeftGroups()
	if err != nil {
		t.Fatalf("ListLeftGroups: %v", err)
	}
	if len(leftGroups) != 1 {
		t.Fatalf("expected 1 left group remaining, got %d", len(leftGroups))
	}
	if leftGroups[0].JID != "recent-left@g.us" {
		t.Fatalf("expected recent-left@g.us, got %s", leftGroups[0].JID)
	}
}

func TestListPrunableGroupsHonorsAgeAndIncludeActive(t *testing.T) {
	db := openTestDB(t)

	now := time.Now().UTC()
	created := now.AddDate(0, 0, -400)
	oldLeft := now.AddDate(0, 0, -200)
	recentLeft := now.AddDate(0, 0, -30)
	oldActive := now.AddDate(0, 0, -220)
	recentActive := now.AddDate(0, 0, -10)

	for _, tc := range []struct {
		jid  string
		name string
	}{
		{"old-left@g.us", "Old Left"},
		{"recent-left@g.us", "Recent Left"},
		{"old-active@g.us", "Old Active"},
		{"recent-active@g.us", "Recent Active"},
		{"unknown-active@g.us", "Unknown Active"},
	} {
		if err := db.UpsertGroup(tc.jid, tc.name, "owner@s.whatsapp.net", created); err != nil {
			t.Fatalf("UpsertGroup %s: %v", tc.jid, err)
		}
	}
	if _, err := db.MarkGroupLeft("old-left@g.us", oldLeft); err != nil {
		t.Fatalf("MarkGroupLeft old: %v", err)
	}
	if _, err := db.MarkGroupLeft("recent-left@g.us", recentLeft); err != nil {
		t.Fatalf("MarkGroupLeft recent: %v", err)
	}
	if err := db.UpsertChat("old-active@g.us", "group", "Old Active", oldActive); err != nil {
		t.Fatalf("UpsertChat old active: %v", err)
	}
	if err := db.UpsertChat("recent-active@g.us", "group", "Recent Active", recentActive); err != nil {
		t.Fatalf("UpsertChat recent active: %v", err)
	}

	for _, tc := range []struct {
		days          int
		includeActive bool
		want          []string
	}{
		{180, false, []string{"old-left@g.us"}},
		{180, true, []string{"old-active@g.us", "old-left@g.us"}},
		{0, false, []string{"old-left@g.us", "recent-left@g.us"}},
	} {
		groups, err := db.ListPrunableGroups(tc.days, tc.includeActive)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, len(groups))
		for i, g := range groups {
			got[i] = g.JID
			if g.OwnerJID != "owner@s.whatsapp.net" || g.CreatedAt.Unix() != created.Unix() {
				t.Errorf("lost group metadata: %+v", g)
			}
			if g.JID == "old-left@g.us" && g.LeftAt.Unix() != oldLeft.Unix() {
				t.Errorf("left time = %v, want %v", g.LeftAt, oldLeft)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("ListPrunableGroups(%d, %t) = %v, want %v", tc.days, tc.includeActive, got, tc.want)
		}
	}
}

func TestDeleteChatsOlderThanDropsMessageLocations(t *testing.T) {
	db := openTestDB(t)

	now := time.Now().UTC()
	old := now.AddDate(0, 0, -200)
	recent := now.AddDate(0, 0, -30)

	for jid, ts := range map[string]time.Time{
		"old@s.whatsapp.net":    old,
		"recent@s.whatsapp.net": recent,
	} {
		if err := db.UpsertChat(jid, "dm", "Chat", ts); err != nil {
			t.Fatalf("UpsertChat %s: %v", jid, err)
		}
		if err := db.UpsertMessage(UpsertMessageParams{
			ChatJID: jid, MsgID: "LOC-1", Timestamp: ts, MediaType: "location",
		}); err != nil {
			t.Fatalf("UpsertMessage %s: %v", jid, err)
		}
		if err := db.UpsertMessageLocation(MessageLocation{
			ChatJID: jid, MsgID: "LOC-1", Latitude: 51.4779, Longitude: -0.0015,
		}); err != nil {
			t.Fatalf("UpsertMessageLocation %s: %v", jid, err)
		}
	}

	if _, err := db.DeleteChatsOlderThan(180); err != nil {
		t.Fatalf("DeleteChatsOlderThan: %v", err)
	}

	if _, err := db.GetMessageLocation("old@s.whatsapp.net", "LOC-1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale chat retained its coordinates: err = %v", err)
	}
	if _, err := db.GetMessageLocation("recent@s.whatsapp.net", "LOC-1"); err != nil {
		t.Fatalf("recent chat lost its coordinates: %v", err)
	}
}
