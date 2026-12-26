package store

import (
	"testing"
	"time"
)

func TestChatDeleteRangeNamesTheNewestMessageAtOrBeforeThrough(t *testing.T) {
	db := openTestDB(t)
	chat := "15550001111@s.whatsapp.net"
	if err := db.UpsertChat(chat, "dm", "Nora Vitale", time.Now()); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	add := func(id string, at time.Time, apply func(*UpsertMessageParams)) {
		t.Helper()
		p := UpsertMessageParams{ChatJID: chat, MsgID: id, SenderJID: chat, Timestamp: at, Text: "text " + id}
		if apply != nil {
			apply(&p)
		}
		if err := db.UpsertMessage(p); err != nil {
			t.Fatalf("UpsertMessage %s: %v", id, err)
		}
	}
	add("older", through.Add(-time.Hour), nil)
	add("mine", through.Add(-time.Minute), func(p *UpsertMessageParams) { p.FromMe = true; p.SenderJID = "" })
	// A reaction belongs to its message: never the range's last message.
	add("reaction", through.Add(-time.Second), func(p *UpsertMessageParams) {
		p.ReactionToID = "older"
		p.ReactionEmoji = "👍"
	})

	// through carries a fraction of a second: the store's whole seconds at
	// its second are at or before it.
	r, err := db.ChatDeleteRange([]string{chat}, through.Add(500*time.Millisecond))
	if err != nil {
		t.Fatalf("ChatDeleteRange: %v", err)
	}
	if !r.Known || r.Newer != 0 {
		t.Fatalf("range = %+v, want a known chat with nothing newer", r)
	}
	if r.Last == nil || r.Last.MsgID != "mine" || !r.Last.FromMe || !r.Last.Timestamp.Equal(through.Add(-time.Minute)) {
		t.Fatalf("last = %+v, want the newest message of his own", r.Last)
	}

	add("same-second", through, nil)
	r, err = db.ChatDeleteRange([]string{chat}, through.Add(500*time.Millisecond))
	if err != nil {
		t.Fatalf("ChatDeleteRange: %v", err)
	}
	if r.Last == nil || r.Last.MsgID != "same-second" || r.Newer != 0 {
		t.Fatalf("range = %+v last %+v, want the message in through's second as last", r, r.Last)
	}

	// Edited within its own second, here by sync and by messages edit, it is
	// still a message with its own time.
	for name, edit := range map[string]func(){
		"received": func() {
			add("received", through, nil)
			add("received", through, func(p *UpsertMessageParams) { p.Text, p.Edited = "corrected", true })
		},
		"sent": func() {
			add("sent", through, func(p *UpsertMessageParams) { p.FromMe = true; p.SenderJID = "" })
			if err := db.UpdateMessageText(chat, "sent", "corrected"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.sql.Exec("UPDATE messages SET edited_ts=ts WHERE msg_id='sent'"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		if _, err := db.sql.Exec("DELETE FROM messages WHERE ts=?", through.Unix()); err != nil {
			t.Fatal(err)
		}
		edit()
		r, err = db.ChatDeleteRange([]string{chat}, through)
		if err != nil {
			t.Fatalf("ChatDeleteRange: %v", err)
		}
		if r.Last == nil || r.Last.MsgID != name || r.Newer != 0 {
			t.Fatalf("range = %+v last %+v, want the edited message %s as last", r, r.Last, name)
		}
	}
}

func TestChatDeleteRangeCountsOnlyMessagesLaterThanThrough(t *testing.T) {
	db := openTestDB(t)
	chat := "15550002222@s.whatsapp.net"
	if err := db.UpsertChat(chat, "dm", "Elsa Moretti", time.Now()); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	add := func(id string, at time.Time, apply func(*UpsertMessageParams)) {
		t.Helper()
		p := UpsertMessageParams{ChatJID: chat, MsgID: id, SenderJID: chat, Timestamp: at, Text: "text " + id}
		if apply != nil {
			apply(&p)
		}
		if err := db.UpsertMessage(p); err != nil {
			t.Fatalf("UpsertMessage %s: %v", id, err)
		}
	}
	add("seen", through.Add(-time.Minute), nil)
	// A reaction is no message the caller has not seen.
	add("reaction", through.Add(time.Minute), func(p *UpsertMessageParams) {
		p.ReactionToID = "seen"
		p.ReactionEmoji = "😂"
	})

	r, err := db.ChatDeleteRange([]string{chat}, through)
	if err != nil {
		t.Fatalf("ChatDeleteRange: %v", err)
	}
	if r.Newer != 0 || r.Last == nil || r.Last.MsgID != "seen" {
		t.Fatalf("range = %+v last %+v, want nothing newer and seen as last", r, r.Last)
	}

	// A message of his own from the phone counts like anybody's.
	add("from-phone", through.Add(time.Second), func(p *UpsertMessageParams) { p.FromMe = true; p.SenderJID = "" })
	add("theirs", through.Add(2*time.Minute), nil)
	// So does one of an unknown kind, stored without its content.
	add("unreadable", through.Add(3*time.Minute), func(p *UpsertMessageParams) { p.Text = ""; p.DisplayText = "(message)" })
	r, err = db.ChatDeleteRange([]string{chat}, through)
	if err != nil {
		t.Fatalf("ChatDeleteRange: %v", err)
	}
	if r.Newer != 3 || !r.NewestAt.Equal(through.Add(3*time.Minute)) {
		t.Fatalf("range = %+v, want three newer messages, the newest at %s", r, through.Add(3*time.Minute))
	}
}

// An edit made later changed a message that the delete would take with it.
func TestChatDeleteRangeCountsALaterEditOfAnEarlierMessage(t *testing.T) {
	db := openTestDB(t)
	chat := "15550002323@s.whatsapp.net"
	if err := db.UpsertChat(chat, "dm", "Elsa Moretti", time.Now()); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	edited := through.Add(5 * time.Minute)
	p := UpsertMessageParams{ChatJID: chat, MsgID: "seen", SenderJID: chat, Timestamp: through.Add(-time.Minute), Text: "meet at 5"}
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
	p.Timestamp, p.Text, p.Edited = edited, "meet at 9 instead", true
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}

	for at, newer := range map[time.Time]int{through: 1, edited: 0} {
		r, err := db.ChatDeleteRange([]string{chat}, at)
		if err != nil {
			t.Fatalf("ChatDeleteRange: %v", err)
		}
		if r.Newer != newer || r.Last == nil || !r.Last.Timestamp.Equal(through.Add(-time.Minute)) {
			t.Fatalf("range through %s = %+v last %+v, want %d newer", at, r, r.Last, newer)
		}
		if newer > 0 && !r.NewestAt.Equal(edited) {
			t.Fatalf("newest at %s, want the edit's time %s", r.NewestAt, edited)
		}
	}
}

// messages list shows no deleted message, so one must not stop the delete, and
// one deleted for this account cannot be the last message the phone knows.
func TestChatDeleteRangeLeavesDeletedMessagesOut(t *testing.T) {
	db := openTestDB(t)
	chat := "15550002424@s.whatsapp.net"
	if err := db.UpsertChat(chat, "dm", "Elsa Moretti", time.Now()); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	for id, at := range map[string]time.Time{"seen": through.Add(-time.Minute), "revoked": through.Add(time.Minute)} {
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: id, SenderJID: chat, Timestamp: at, Text: "text " + id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MarkMessageRevoked(chat, "revoked"); err != nil {
		t.Fatal(err)
	}
	// Not stored before, so its row carries the time of the deletion.
	if err := db.MarkMessageDeletedForMe(chat, "deleted-for-me", chat, false, through.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	for at, last := range map[time.Time]string{through: "seen", through.Add(time.Hour): "revoked"} {
		r, err := db.ChatDeleteRange([]string{chat}, at)
		if err != nil {
			t.Fatalf("ChatDeleteRange: %v", err)
		}
		if r.Newer != 0 || r.Last == nil || r.Last.MsgID != last {
			t.Fatalf("range through %s = %+v last %+v, want nothing newer and %s as last", at, r, r.Last, last)
		}
	}
}

// The store can learn of a message from its edit or deletion alone. The row then
// has the time of that event, which must not become the end of the range.
func TestChatDeleteRangeNamesNoMessageWithoutItsOwnTime(t *testing.T) {
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	chat := "15550002525@s.whatsapp.net"
	for name, row := range map[string]UpsertMessageParams{
		"edited":            {Text: "meet at 9 instead", Edited: true},
		"edited, older row": {Text: "meet at 9 instead", Edited: true},
		"revoked":           {DisplayText: DeletedMessageDisplayText, Revoked: true},
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			if err := db.UpsertChat(chat, "dm", "Elsa Moretti", time.Now()); err != nil {
				t.Fatalf("UpsertChat: %v", err)
			}
			row.ChatJID, row.SenderJID, row.MsgID, row.Timestamp = chat, chat, "no-original", through.Add(-time.Minute)
			if err := db.UpsertMessage(row); err != nil {
				t.Fatal(err)
			}
			if name == "edited, older row" {
				// The same edit, delivered again, proves nothing.
				if err := db.UpsertMessage(row); err != nil {
					t.Fatal(err)
				}
				if _, err := db.sql.Exec("UPDATE messages SET awaiting_original=0"); err != nil {
					t.Fatal(err)
				}
			}
			r, err := db.ChatDeleteRange([]string{chat}, through)
			if err != nil {
				t.Fatalf("ChatDeleteRange: %v", err)
			}
			if !r.Known || r.Newer != 0 || r.Last != nil {
				t.Fatalf("range = %+v last %+v, want no last message", r, r.Last)
			}

			if err := db.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "stored", SenderJID: chat, Timestamp: through.Add(-time.Hour), Text: "stored"}); err != nil {
				t.Fatal(err)
			}
			r, err = db.ChatDeleteRange([]string{chat}, through)
			if err != nil {
				t.Fatalf("ChatDeleteRange: %v", err)
			}
			if r.Newer != 0 || r.Last == nil || r.Last.MsgID != "stored" {
				t.Fatalf("range = %+v last %+v, want the message with its own time", r, r.Last)
			}

			// Its original arrives, with its own time.
			row.Text, row.DisplayText, row.Edited, row.Revoked = "meet at 5", "", false, false
			row.Timestamp, row.ResolvePendingRead = through.Add(-2*time.Minute), true
			if err := db.UpsertMessage(row); err != nil {
				t.Fatal(err)
			}
			r, err = db.ChatDeleteRange([]string{chat}, through)
			if err != nil {
				t.Fatalf("ChatDeleteRange: %v", err)
			}
			if r.Newer != 0 || r.Last == nil || r.Last.MsgID != "no-original" || !r.Last.Timestamp.Equal(row.Timestamp) {
				t.Fatalf("range = %+v last %+v, want the message whose original arrived", r, r.Last)
			}
		})
	}
}

func TestChatDeleteRangeReadsEveryJIDOfTheChat(t *testing.T) {
	db := openTestDB(t)
	pn := "15550003333@s.whatsapp.net"
	lid := "200000000000001@lid"
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	for _, chat := range []string{pn, lid} {
		if err := db.UpsertChat(chat, "dm", "Pia Ferraro", time.Now()); err != nil {
			t.Fatalf("UpsertChat %s: %v", chat, err)
		}
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "pn-old", SenderJID: pn, Timestamp: through.Add(-2 * time.Hour), Text: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: "lid-new", SenderJID: lid, Timestamp: through.Add(-time.Hour), Text: "new"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: lid, MsgID: "lid-later", SenderJID: lid, Timestamp: through.Add(time.Hour), Text: "later"}); err != nil {
		t.Fatal(err)
	}

	r, err := db.ChatDeleteRange([]string{pn, lid}, through)
	if err != nil {
		t.Fatalf("ChatDeleteRange: %v", err)
	}
	if !r.Known || r.Last == nil || r.Last.MsgID != "lid-new" || r.Last.ChatJID != lid || r.Newer != 1 {
		t.Fatalf("range = %+v last %+v, want lid-new as last and one newer across both JIDs", r, r.Last)
	}
	r, err = db.ChatDeleteRange([]string{pn}, through)
	if err != nil {
		t.Fatalf("ChatDeleteRange: %v", err)
	}
	if r.Last == nil || r.Last.MsgID != "pn-old" || r.Newer != 0 {
		t.Fatalf("range = %+v last %+v, want the phone number's rows alone", r, r.Last)
	}
}

func TestChatDeleteRangeKnowsAChatWithoutMessagesAndNoUnknownOne(t *testing.T) {
	db := openTestDB(t)
	chat := "15550004444@s.whatsapp.net"
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)

	r, err := db.ChatDeleteRange([]string{chat}, through)
	if err != nil {
		t.Fatalf("ChatDeleteRange: %v", err)
	}
	if r.Known || r.Last != nil || r.Newer != 0 {
		t.Fatalf("range = %+v, want an unknown chat", r)
	}

	if err := db.UpsertChat(chat, "dm", "Ivo Marchetti", time.Time{}); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	r, err = db.ChatDeleteRange([]string{chat}, through)
	if err != nil {
		t.Fatalf("ChatDeleteRange: %v", err)
	}
	if !r.Known || r.Last != nil || r.Newer != 0 {
		t.Fatalf("range = %+v, want a known chat without messages", r)
	}
}

func TestChatDeleteRangeRefusesNoJIDsAndNoTime(t *testing.T) {
	db := openTestDB(t)
	if _, err := db.ChatDeleteRange(nil, time.Now()); err == nil {
		t.Fatal("no JIDs: want an error")
	}
	if _, err := db.ChatDeleteRange([]string{"15550005555@s.whatsapp.net"}, time.Time{}); err == nil {
		t.Fatal("no time: want an error")
	}
}
