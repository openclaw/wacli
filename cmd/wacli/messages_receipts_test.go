package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
)

// A group message's counts say how many read it; `show` must also say who.
func TestMessagesShowListsEachGroupRecipient(t *testing.T) {
	storeDir := t.TempDir()
	db, err := store.Open(filepath.Join(storeDir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	group := "120363000000000001@g.us"
	ann, bob, cy := "15550000001@s.whatsapp.net", "15550000002@s.whatsapp.net", "15550000003@s.whatsapp.net"
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := db.UpsertChat(group, "group", "Team", now); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(store.UpsertMessageParams{ChatJID: group, MsgID: "m1", Timestamp: now, FromMe: true, Text: "stock count due"}); err != nil {
		t.Fatal(err)
	}
	for jid, name := range map[string]string{ann: "Ann", bob: "Bob", cy: "Cy"} {
		if err := db.UpsertContact(jid, strings.TrimSuffix(jid, "@s.whatsapp.net"), name, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []struct {
		jid, status string
		at          time.Duration
	}{{ann, "delivered", time.Minute}, {bob, "delivered", time.Minute}, {cy, "delivered", time.Minute}, {ann, "read", 2 * time.Minute}, {cy, "played", 3 * time.Minute}} {
		if err := db.UpsertMessageReceipt(group, "m1", r.jid, r.status, now.Add(r.at)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	raw := captureRootStdout(t, func() {
		if err := execute([]string{"--store", storeDir, "--read-only", "--json", "messages", "show", "--chat", group, "--id", "m1"}); err != nil {
			t.Fatal(err)
		}
	})
	var envelope struct {
		Data store.Message `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		t.Fatalf("decode: %v\n%s", err, raw)
	}
	m := envelope.Data
	if m.DeliveredTo != 3 || m.ReadBy != 2 {
		t.Fatalf("counts = %d delivered, %d read; want 3 and 2", m.DeliveredTo, m.ReadBy)
	}
	got := map[string]string{}
	for _, r := range m.Receipts {
		got[r.RecipientName] = r.Status
	}
	want := map[string]string{"Ann": "read", "Bob": "delivered", "Cy": "played"}
	if len(got) != len(want) {
		t.Fatalf("receipts = %+v, want one per recipient %v", m.Receipts, want)
	}
	for name, status := range want {
		if got[name] != status {
			t.Fatalf("receipts = %+v, want %s %s", m.Receipts, name, status)
		}
	}

	text := captureRootStdout(t, func() {
		if err := execute([]string{"--store", storeDir, "--read-only", "messages", "show", "--chat", group, "--id", "m1"}); err != nil {
			t.Fatal(err)
		}
	})
	for _, line := range []string{"Delivered to: 3, read by: 2", "Bob (" + bob + "): delivered", "Ann (" + ann + "): read"} {
		if !strings.Contains(text, line) {
			t.Fatalf("show text missing %q:\n%s", line, text)
		}
	}
}
