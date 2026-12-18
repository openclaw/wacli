package store

import (
	"strings"
	"testing"
	"time"
)

func TestDiagnosticsCorrelateAndResolve(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordMessageDiagnostic(chat, "m", "unavailable", "fail_mode=show"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Now(), DisplayText: "(message)"}); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMessage(chat, "m")
	if err != nil || m.Diagnostic == nil || m.Diagnostic.Kind != "unavailable" {
		t.Fatalf("placeholder=%+v %v", m, err)
	}
	list, err := d.ListMessages(ListMessagesParams{ChatJID: chat})
	if err != nil || len(list) != 1 || list[0].Diagnostic == nil {
		t.Fatalf("list=%+v %v", list, err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Now().Add(time.Second), Text: "readable", DisplayText: "readable"}); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordMessageDiagnostic(chat, "m", "unavailable", "late failure"); err != nil {
		t.Fatal(err)
	}
	m, err = d.GetMessage(chat, "m")
	if err != nil || m.Diagnostic != nil {
		t.Fatalf("readable=%+v %v", m, err)
	}
	// The first readable copy can also arrive before any placeholder.
	if err := d.RecordMessageDiagnostic(chat, "new", "undecryptable", "waiting"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "new", Timestamp: time.Now(), Text: "first readable"}); err != nil {
		t.Fatal(err)
	}
	m, err = d.GetMessage(chat, "new")
	if err != nil || m.Diagnostic != nil {
		t.Fatalf("first readable=%+v %v", m, err)
	}
}

func TestDiagnosticsRetentionAndPurge(t *testing.T) {
	d := openTestDB(t)
	chat := "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Now(), DisplayText: "(message)"}); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordMessageDiagnostic(chat, "m", "protocol", strings.Repeat("x", 300)); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMessage(chat, "m")
	if err != nil || m.Diagnostic == nil || len(m.Diagnostic.Detail) != 160 {
		t.Fatalf("bounded=%+v %v", m, err)
	}
	if err := d.MarkMessageRevoked(chat, "m"); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordMessageDiagnostic(chat, "m", "unavailable", "late"); err != nil {
		t.Fatal(err)
	}
	m, err = d.GetMessage(chat, "m")
	if err != nil || m.Diagnostic != nil {
		t.Fatalf("deleted=%+v %v", m, err)
	}
	if err := d.RecordMessageDiagnostic(chat, "old", "undecryptable", "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.sql.Exec(`UPDATE message_diagnostics SET observed_at=0`); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordMessageDiagnostic(chat, "fresh", "undecryptable", "fresh"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.sql.QueryRow(`SELECT count(*) FROM message_diagnostics`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("retained=%d %v", n, err)
	}
}

func TestDiagnosticsCapAndIdentity(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.sql.Exec(`WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<1001)
 INSERT INTO message_diagnostics SELECT '123@lid',CAST(n AS TEXT),'unavailable','',1 FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordMessageDiagnostic("123@lid", "m", "undecryptable", "recent"); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN("123@lid", "456@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.sql.QueryRow(`SELECT count(*) FROM message_diagnostics WHERE chat_jid='456@s.whatsapp.net'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("identity count=%d %v", n, err)
	}
	if _, err := d.sql.Exec(`WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<1001)
 INSERT INTO message_diagnostics SELECT 'cap',CAST(n AS TEXT),'unavailable','',strftime('%s','now') FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordMessageDiagnostic("cap", "last", "unavailable", ""); err != nil {
		t.Fatal(err)
	}
	if err := d.sql.QueryRow(`SELECT count(*) FROM message_diagnostics`).Scan(&n); err != nil || n != 1000 {
		t.Fatalf("cap=%d %v", n, err)
	}
}

func TestDiagnosticIdentityDoesNotReclassifyReadableMessage(t *testing.T) {
	d := openTestDB(t)
	pn := "456@s.whatsapp.net"
	if err := d.UpsertChatMetadata(pn, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: pn, MsgID: "m", Text: "readable", Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordMessageDiagnostic("123@lid", "m", "unavailable", "pending"); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN("123@lid", pn); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMessage(pn, "m")
	if err != nil || m.Diagnostic != nil {
		t.Fatalf("readable reclassified: %+v %v", m, err)
	}
}

func TestHistoryDiagnosticDoesNotRenewObservation(t *testing.T) {
	d := openTestDB(t)
	const chat = "123@s.whatsapp.net"
	if err := d.UpsertChatMetadata(chat, "dm", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessage(UpsertMessageParams{ChatJID: chat, MsgID: "m", Timestamp: time.Now(), DisplayText: "(message)"}); err != nil {
		t.Fatal(err)
	}
	oldNow := nowUTC
	t.Cleanup(func() { nowUTC = oldNow })
	observed := time.Unix(1700000000, 0)
	nowUTC = func() time.Time { return observed }
	if err := d.RecordMessageDiagnostic(chat, "m", "protocol", "original"); err != nil {
		t.Fatal(err)
	}
	for _, detail := range []string{"original", "changed"} {
		observed = observed.Add(time.Second)
		if err := d.RecordHistoryMessageDiagnostic(chat, "m", "protocol", detail); err != nil {
			t.Fatal(err)
		}
		row, err := d.GetMessage(chat, "m")
		if err != nil || row.Diagnostic == nil || row.Diagnostic.ObservedAt != 1700000000 || row.Diagnostic.Detail != "original" {
			t.Fatalf("replayed diagnostic: %+v err=%v", row.Diagnostic, err)
		}
	}
}
