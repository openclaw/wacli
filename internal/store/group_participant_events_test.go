package store

import (
	"reflect"
	"testing"
	"time"
)

const (
	participantEventGroup = "120363000000000002@g.us"
	participantEventOther = "120363000000000003@g.us"
	participantEventAdmin = "15550000001@s.whatsapp.net"
	participantEventUser  = "15550000002@s.whatsapp.net"
	participantEventNew   = "15550000003@s.whatsapp.net"
)

var participantEventBase = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func participantEvent(group, user, action string, at time.Time) GroupParticipantEvent {
	return GroupParticipantEvent{
		GroupJID:       group,
		ParticipantJID: user,
		Action:         action,
		ActorJID:       participantEventAdmin,
		EventAt:        at,
	}
}

func recordParticipantEvents(t *testing.T, d *DB, evs ...GroupParticipantEvent) int {
	t.Helper()
	n, err := d.RecordGroupParticipantEvents(evs)
	if err != nil {
		t.Fatalf("record %+v: %v", evs, err)
	}
	return n
}

func listParticipantEvents(t *testing.T, d *DB, group string) []GroupParticipantEvent {
	t.Helper()
	evs, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: group})
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func seedParticipantEventRoster(t *testing.T, d *DB) []GroupParticipant {
	t.Helper()
	if err := d.UpsertGroup(participantEventGroup, "Synthetic group", participantEventAdmin, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceGroupParticipants(participantEventGroup, []GroupParticipant{
		{UserJID: participantEventAdmin, Role: "superadmin"},
		{UserJID: participantEventUser, Role: "member"},
	}); err != nil {
		t.Fatal(err)
	}
	roster, err := d.ListGroupParticipants(participantEventGroup)
	if err != nil {
		t.Fatal(err)
	}
	return roster
}

// The journal is history only: recording or replaying events never touches
// the participant snapshot that groups refresh/info own.
func TestGroupParticipantEventsLeaveTheRosterUnchanged(t *testing.T) {
	d := openTestDB(t)
	before := seedParticipantEventRoster(t, d)
	later := time.Now().UTC().Add(time.Hour) // newer than the snapshot row
	batch := []GroupParticipantEvent{
		participantEvent(participantEventGroup, participantEventNew, GroupParticipantJoin, later),
		participantEvent(participantEventGroup, participantEventUser, GroupParticipantPromote, later),
		participantEvent(participantEventGroup, participantEventAdmin, GroupParticipantDemote, later),
		participantEvent(participantEventGroup, participantEventUser, GroupParticipantLeave, later.Add(time.Minute)),
	}
	if n := recordParticipantEvents(t, d, batch...); n != len(batch) {
		t.Fatalf("recorded %d new events, want %d", n, len(batch))
	}
	// Replay, as after a reconnect.
	recordParticipantEvents(t, d, batch...)

	after, err := d.ListGroupParticipants(participantEventGroup)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("roster changed:\nbefore %+v\nafter  %+v", before, after)
	}
	// A group with no stored snapshot does not get one either.
	recordParticipantEvents(t, d, participantEvent(participantEventOther, participantEventNew, GroupParticipantJoin, later))
	if ps, err := d.ListGroupParticipants(participantEventOther); err != nil || len(ps) != 0 {
		t.Fatalf("an event created snapshot rows: %+v %v", ps, err)
	}
}

func TestGroupParticipantEventsDeduplicateReplayedNotifications(t *testing.T) {
	d := openTestDB(t)
	first := participantEventBase.Add(time.Minute)
	batch := []GroupParticipantEvent{
		participantEvent(participantEventGroup, participantEventUser, GroupParticipantJoin, participantEventBase),
		participantEvent(participantEventGroup, participantEventNew, GroupParticipantJoin, participantEventBase),
	}
	for i := range batch {
		batch[i].ObservedAt = first
	}
	if n := recordParticipantEvents(t, d, batch...); n != 2 {
		t.Fatalf("first delivery stored %d, want 2", n)
	}
	replay := append([]GroupParticipantEvent(nil), batch...)
	for i := range replay {
		replay[i].ObservedAt = first.Add(time.Hour)
	}
	if n := recordParticipantEvents(t, d, replay...); n != 0 {
		t.Fatalf("replay stored %d new events, want 0", n)
	}
	evs := listParticipantEvents(t, d, participantEventGroup)
	if len(evs) != 2 {
		t.Fatalf("replay duplicated events: %+v", evs)
	}
	for _, ev := range evs {
		if !ev.ObservedAt.Equal(first) {
			t.Fatalf("replay overwrote the first observation time: %+v", ev)
		}
	}
	// The same person rejoining later is a new event.
	if n := recordParticipantEvents(t, d, participantEvent(participantEventGroup, participantEventUser, GroupParticipantJoin, participantEventBase.Add(time.Hour))); n != 1 {
		t.Fatalf("a later rejoin stored %d, want 1", n)
	}
}

func TestGroupParticipantEventsKeepEventAndObservationTimes(t *testing.T) {
	d := openTestDB(t)
	observed := participantEventBase.Add(36 * time.Hour) // replayed after a long disconnect
	old := nowUTC
	nowUTC = func() time.Time { return observed }
	t.Cleanup(func() { nowUTC = old })

	ev := participantEvent(participantEventGroup, participantEventUser, GroupParticipantJoin, participantEventBase)
	ev.Reason = "invite"
	recordParticipantEvents(t, d, ev)
	got := listParticipantEvents(t, d, participantEventGroup)
	if len(got) != 1 {
		t.Fatalf("events = %+v", got)
	}
	g := got[0]
	if !g.EventAt.Equal(participantEventBase) || !g.ObservedAt.Equal(observed) {
		t.Fatalf("event_at=%v observed_at=%v, want %v and %v", g.EventAt, g.ObservedAt, participantEventBase, observed)
	}
	if g.ActorJID != participantEventAdmin || g.Reason != "invite" || g.ParticipantJID != participantEventUser || g.ID == 0 {
		t.Fatalf("fields not kept: %+v", g)
	}
}

func TestListGroupParticipantEventsFiltersAndOrders(t *testing.T) {
	d := openTestDB(t)
	recordParticipantEvents(t, d,
		participantEvent(participantEventGroup, participantEventUser, GroupParticipantJoin, participantEventBase),
		participantEvent(participantEventGroup, participantEventUser, GroupParticipantPromote, participantEventBase.Add(time.Hour)),
		participantEvent(participantEventGroup, participantEventUser, GroupParticipantLeave, participantEventBase.Add(2*time.Hour)),
		participantEvent(participantEventOther, participantEventUser, GroupParticipantJoin, participantEventBase),
	)
	all := listParticipantEvents(t, d, participantEventGroup)
	if len(all) != 3 || all[0].Action != GroupParticipantLeave || all[2].Action != GroupParticipantJoin {
		t.Fatalf("want this group's events newest first, got %+v", all)
	}
	since, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup, Since: participantEventBase.Add(time.Hour)})
	if err != nil || len(since) != 2 {
		t.Fatalf("since = %+v %v", since, err)
	}
	limited, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup, Limit: 1})
	if err != nil || len(limited) != 1 || limited[0].Action != GroupParticipantLeave {
		t.Fatalf("limit = %+v %v", limited, err)
	}
	if _, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{}); err == nil {
		t.Fatal("listed without a group")
	}
}

func TestRecordGroupParticipantEventsValidatesTheWholeBatch(t *testing.T) {
	d := openTestDB(t)
	good := participantEvent(participantEventGroup, participantEventUser, GroupParticipantJoin, participantEventBase)
	for name, bad := range map[string]GroupParticipantEvent{
		"user chat":      participantEvent(participantEventUser, participantEventUser, GroupParticipantJoin, participantEventBase),
		"no participant": participantEvent(participantEventGroup, "", GroupParticipantJoin, participantEventBase),
		"unknown action": participantEvent(participantEventGroup, participantEventUser, "kick", participantEventBase),
		"no event time":  participantEvent(participantEventGroup, participantEventUser, GroupParticipantJoin, time.Time{}),
	} {
		if _, err := d.RecordGroupParticipantEvents([]GroupParticipantEvent{good, bad}); err == nil {
			t.Errorf("%s: accepted %+v", name, bad)
		}
	}
	if evs := listParticipantEvents(t, d, participantEventGroup); len(evs) != 0 {
		t.Fatalf("a rejected batch was partly stored: %+v", evs)
	}
}

// Retention contract: the journal has no age or size limit. It survives
// snapshot refreshes, leaving the group and chat activity updates, and is
// deleted only with the group's local data.
func TestGroupParticipantEventsRetention(t *testing.T) {
	seed := func(t *testing.T) *DB {
		t.Helper()
		d := openTestDB(t)
		seedParticipantEventRoster(t, d)
		for _, g := range []string{participantEventGroup, participantEventOther} {
			if err := d.UpsertChat(g, "group", "Synthetic group", participantEventBase); err != nil {
				t.Fatal(err)
			}
			recordParticipantEvents(t, d, participantEvent(g, participantEventUser, GroupParticipantJoin, participantEventBase))
		}
		return d
	}
	kept := map[string]func(*DB) error{
		"snapshot refresh": func(d *DB) error {
			return d.ReplaceGroupParticipants(participantEventGroup, []GroupParticipant{{UserJID: participantEventAdmin, Role: "superadmin"}})
		},
		"group upsert": func(d *DB) error {
			return d.UpsertGroup(participantEventGroup, "Renamed", participantEventAdmin, time.Time{})
		},
		"group left": func(d *DB) error { return d.MarkGroupLeft(participantEventGroup, time.Now()) },
		"chat upsert": func(d *DB) error {
			return d.UpsertChat(participantEventGroup, "group", "Renamed", time.Now())
		},
	}
	for name, op := range kept {
		t.Run("kept by "+name, func(t *testing.T) {
			d := seed(t)
			if err := op(d); err != nil {
				t.Fatal(err)
			}
			if evs := listParticipantEvents(t, d, participantEventGroup); len(evs) != 1 {
				t.Fatalf("events after %s = %+v", name, evs)
			}
		})
	}
	deleted := map[string]func(*DB) error{
		"groups prune":  func(d *DB) error { return d.DeleteGroupLocalData(participantEventGroup) },
		"chats cleanup": func(d *DB) error { return d.DeleteChat(participantEventGroup) },
		"group row":     func(d *DB) error { return d.DeleteGroup(participantEventGroup) },
	}
	for name, op := range deleted {
		t.Run("deleted by "+name, func(t *testing.T) {
			d := seed(t)
			if err := op(d); err != nil {
				t.Fatal(err)
			}
			if evs := listParticipantEvents(t, d, participantEventGroup); len(evs) != 0 {
				t.Fatalf("events outlived %s: %+v", name, evs)
			}
			if evs := listParticipantEvents(t, d, participantEventOther); len(evs) != 1 {
				t.Fatalf("%s deleted another group's events: %+v", name, evs)
			}
		})
	}
	t.Run("deleted by age-based chat cleanup", func(t *testing.T) {
		d := seed(t)
		if err := d.UpsertChat(participantEventOther, "group", "Synthetic group", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := d.DeleteChatsOlderThan(1); err != nil {
			t.Fatal(err)
		}
		if evs := listParticipantEvents(t, d, participantEventGroup); len(evs) != 0 {
			t.Fatalf("events outlived their stale chat: %+v", evs)
		}
		if evs := listParticipantEvents(t, d, participantEventOther); len(evs) != 1 {
			t.Fatalf("an active chat lost its events: %+v", evs)
		}
	})
}

func TestGroupParticipantEventsFollowIdentityMigration(t *testing.T) {
	d := openTestDB(t)
	lidUser, lidAdmin := "123@lid", "999@lid"
	join := participantEvent(participantEventGroup, lidUser, GroupParticipantJoin, participantEventBase)
	join.ActorJID = lidAdmin
	promote := join
	promote.Action = GroupParticipantPromote
	// The same join already stored under the phone identity.
	phoneJoin := participantEvent(participantEventGroup, participantEventUser, GroupParticipantJoin, participantEventBase)
	recordParticipantEvents(t, d, join, promote, phoneJoin)

	lids, err := d.HistoricalLIDJIDs()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, l := range lids {
		found[l] = true
	}
	if !found[lidUser] || !found[lidAdmin] {
		t.Fatalf("journal identities not offered for migration: %v", lids)
	}
	if err := d.MigrateLIDToPN(lidUser, participantEventUser); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateLIDToPN(lidAdmin, participantEventAdmin); err != nil {
		t.Fatal(err)
	}
	evs := listParticipantEvents(t, d, participantEventGroup)
	if len(evs) != 2 {
		t.Fatalf("want the duplicate join merged, got %+v", evs)
	}
	for _, ev := range evs {
		if ev.ParticipantJID != participantEventUser || ev.ActorJID != participantEventAdmin {
			t.Fatalf("identity not migrated: %+v", ev)
		}
	}
}

func TestListGroupParticipantEventsBeforeMigration(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.sql.Exec(`DROP TABLE group_participant_events`); err != nil {
		t.Fatal(err)
	}
	evs, err := d.ListGroupParticipantEvents(GroupParticipantEventFilter{GroupJID: participantEventGroup})
	if err != nil || len(evs) != 0 {
		t.Fatalf("legacy read = %+v %v", evs, err)
	}
}

func TestGroupParticipantEventsUseTheNextFreeMigration(t *testing.T) {
	seen := map[int]string{}
	for _, m := range schemaMigrations {
		if prev, dup := seen[m.version]; dup {
			t.Fatalf("migration %d used by %q and %q", m.version, prev, m.name)
		}
		seen[m.version] = m.name
	}
	if seen[53] != "group participant event journal" {
		t.Fatalf("migration 53 = %q", seen[53])
	}
}
