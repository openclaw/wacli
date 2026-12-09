package store

import (
	"testing"
	"time"
)

func TestMemberLabelsSurviveSnapshotAndRespectClock(t *testing.T) {
	d := openTestDB(t)
	group := "1@g.us"
	user := "123@s.whatsapp.net"
	if err := d.UpsertMemberLabel(group, user, "Coach", 20); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertGroup("1@g.us", "Team", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceGroupParticipants(group, []GroupParticipant{{UserJID: user}}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMemberLabel(group, user, "old", 10); err != nil {
		t.Fatal(err)
	}
	p, err := d.ListGroupParticipants(group)
	if err != nil || len(p) != 1 || p[0].Label == nil || *p[0].Label != "Coach" || *p[0].LabelUpdatedAt != 20 {
		t.Fatalf("participants=%+v %v", p, err)
	}
	if err := d.UpsertMemberLabel(group, user, "", 30); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMemberLabel(group, user, "stale", 20); err != nil {
		t.Fatal(err)
	}
	p, err = d.ListGroupParticipants(group)
	if err != nil || p[0].Label == nil || *p[0].Label != "" {
		t.Fatalf("clear lost: %+v %v", p, err)
	}
	if err := d.UpsertGroup("1@g.us", "Team", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceGroupParticipants(group, nil); err != nil {
		t.Fatal(err)
	}
	p, err = d.ListGroupParticipants(group)
	if err != nil || len(p) != 0 {
		t.Fatalf("label creates participant: %+v %v", p, err)
	}
}

func TestMemberLabelMigrationAndCleanup(t *testing.T) {
	d := openTestDB(t)
	group := "1@g.us"
	if err := d.UpsertChatMetadata(group, "group", "Team"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMemberLabel(group, "123@lid", "hidden", 10); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMemberLabel(group, "456@s.whatsapp.net", "new", 20); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertGroup("1@g.us", "Team", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceGroupParticipants(group, []GroupParticipant{{UserJID: "123@lid"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN("123@lid", "456@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	p, err := d.ListGroupParticipants(group)
	if err != nil || len(p) != 1 || p[0].Label == nil || *p[0].Label != "new" {
		t.Fatalf("merge=%+v %v", p, err)
	}
	if _, err := d.sql.Exec(`DELETE FROM chats WHERE jid=?`, group); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.sql.QueryRow(`SELECT count(*) FROM group_member_labels`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("remaining=%d %v", n, err)
	}
}

func TestMemberLabelsLegacyRead(t *testing.T) {
	d := openTestDB(t)
	if err := d.UpsertGroup("1@g.us", "Team", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceGroupParticipants("1@g.us", []GroupParticipant{{UserJID: "123@s.whatsapp.net"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.sql.Exec(`DROP TABLE group_member_labels`); err != nil {
		t.Fatal(err)
	}
	p, err := d.ListGroupParticipants("1@g.us")
	if err != nil || len(p) != 1 || p[0].Label != nil {
		t.Fatalf("legacy=%+v %v", p, err)
	}
}
