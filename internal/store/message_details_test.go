package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSearchButtonDetails(t *testing.T) {
	db := openTestDB(t)
	const chat = "100@s.whatsapp.net"
	if err := db.UpsertChat(chat, "dm", "Synthetic", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "menu", Timestamp: time.Now(), Text: "Meeting invitation",
		Buttons: []Button{{Type: "url", DisplayText: "Confirm seat", URL: "https://tickets.example.org/?x=1&y=2"}, {Type: "quick_reply", DisplayText: "Decline", ID: "hiddenopaqueid"}}}); err != nil {
		t.Fatal(err)
	}
	check := func(q string, n int) {
		t.Helper()
		got, err := db.SearchMessages(SearchMessagesParams{Query: q})
		if err != nil || len(got) != n {
			t.Errorf("search %q: got %d, %v, want %d", q, len(got), err, n)
		}
	}
	for _, q := range []string{"tickets.example.org", "Confirm seat", "Decline", "x=1&y=2"} {
		check(q, 1)
	}
	for _, q := range []string{"hiddenopaqueid", "display_text", "quick_reply"} {
		check(q, 0)
	}
	update := func(sql string) {
		t.Helper()
		if _, err := db.sql.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	update(`UPDATE messages SET buttons='[{"display_text":"Replacement"}]'`)
	check("tickets.example.org", 0)
	check("Replacement", 1)
	update(`UPDATE messages SET buttons='bad json'`)
	check("Replacement", 0)
	check("invitation", 1)
	update(`UPDATE messages SET buttons='[{"display_text":"Retained"}]',deleted_at=10`)
	check("Retained", 0)
}

func TestMessageLocationDetails(t *testing.T) {
	db := openTestDB(t)
	const chat = "100@s.whatsapp.net"
	for _, jid := range []string{chat, "200@s.whatsapp.net"} {
		if err := db.UpsertChat(jid, "dm", "Synthetic", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertMessage(UpsertMessageParams{ChatJID: jid, MsgID: "pin", Timestamp: time.Now(), MediaType: "live_location", DisplayText: "Sent live location"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertMessageLocation(MessageLocation{ChatJID: chat, MsgID: "pin", Latitude: 0, Longitude: -0.0015, Name: "Park", Address: "Here", IsLive: true}); err != nil {
		t.Fatal(err)
	}
	check := func(m Message) {
		t.Helper()
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var result struct{ Location *MessageLocation }
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		loc := result.Location
		if m.ChatJID == chat {
			if loc == nil || loc.Latitude != 0 || loc.Longitude != -0.0015 || loc.Name != "Park" || loc.Address != "Here" || !loc.IsLive || !strings.Contains(string(data), `"Latitude":0`) {
				t.Fatalf("missing location details: %s", data)
			}
		} else if strings.Contains(string(data), `"Location":`) {
			t.Fatalf("unexpected location: %s", data)
		}
	}
	msgs, err := db.ListMessages(ListMessagesParams{})
	if err != nil || len(msgs) != 2 {
		t.Fatalf("list: %v, %v", msgs, err)
	}
	for _, m := range msgs {
		check(m)
	}
	m, err := db.GetMessage(chat, "pin")
	if err != nil {
		t.Fatal(err)
	}
	check(m)
	if err := db.MarkMessageRevoked(chat, "pin"); err != nil {
		t.Fatal(err)
	}
	if m, err := db.GetMessage(chat, "pin"); err != nil || m.Location != nil {
		t.Fatalf("revoked location = %+v, %v", m.Location, err)
	}
}
