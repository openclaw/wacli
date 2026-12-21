package store

import (
	"testing"
	"time"
)

func TestEditedFlagAcrossMessageQueries(t *testing.T) {
	db := openTestDB(t)
	const chat = "123@s.whatsapp.net"
	base := time.Date(2024, 2, 1, 12, 0, 0, 0, time.UTC)
	if err := db.UpsertChat(chat, "dm", "Alice", base); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"before", "target", "after", "plain"} {
		if err := db.UpsertMessage(UpsertMessageParams{
			ChatJID: chat, MsgID: id, Timestamp: base.Add(time.Duration(i) * time.Minute),
			Text: "distinctivetoken " + id, Edited: id != "plain",
		}); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}

	check := func(t *testing.T, msgs []Message, err error, ids ...string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		seen := make(map[string]bool)
		for _, msg := range msgs {
			seen[msg.MsgID] = msg.Edited
		}
		if len(msgs) != len(ids) {
			t.Fatalf("got %v, want %v", seen, ids)
		}
		for _, id := range ids {
			if edited, ok := seen[id]; !ok || edited != (id != "plain") {
				t.Errorf("wrong or missing edit flag for %s in %v", id, seen)
			}
		}
	}
	t.Run("list", func(t *testing.T) {
		msgs, err := db.ListMessages(ListMessagesParams{ChatJID: chat, Limit: 10})
		check(t, msgs, err, "before", "target", "after", "plain")
	})
	t.Run("search", func(t *testing.T) {
		msgs, err := db.SearchMessages(SearchMessagesParams{Query: "distinctivetoken", Limit: 10})
		check(t, msgs, err, "before", "target", "after", "plain")
	})
	t.Run("get", func(t *testing.T) {
		for _, id := range []string{"target", "plain"} {
			msg, err := db.GetMessage(chat, id)
			check(t, []Message{msg}, err, id)
		}
	})
	t.Run("context", func(t *testing.T) {
		msgs, err := db.MessageContext(chat, "target", 1, 1)
		check(t, msgs, err, "before", "target", "after")
	})
}
