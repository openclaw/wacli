package app

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

var (
	eventGroup     = types.NewJID("120363000000000002", types.GroupServer)
	eventMemberPN  = types.NewJID("15550000002", types.DefaultUserServer)
	eventMemberLID = types.NewJID("123", types.HiddenUserServer)
	eventAdminPN   = types.NewJID("15550000001", types.DefaultUserServer)
	eventAdminLID  = types.NewJID("999", types.HiddenUserServer)
	eventTime      = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
)

func listEvents(t *testing.T, db *store.DB) []store.GroupParticipantEvent {
	t.Helper()
	evs, err := db.ListGroupParticipantEvents(store.GroupParticipantEventFilter{GroupJID: eventGroup.String()})
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func addFollowHandler(t *testing.T, a *App, f *fakeWA) {
	t.Helper()
	var stored, last atomic.Int64
	id, _ := a.addSyncEventHandler(t.Context(), SyncOptions{Mode: SyncModeFollow}, &stored, &last,
		make(chan struct{}, 1), make(chan struct{}, 1), make(chan staleReconnectRequest, 1),
		func(string, string) {}, nil, nil, &syncPresence{}, nil)
	t.Cleanup(func() { f.RemoveEventHandler(id) })
}

func TestGroupInfoParticipantEventsUseCanonicalIdentities(t *testing.T) {
	a, f := newFakeSyncApp(t)
	f.lids[eventMemberLID] = eventMemberPN

	n, err := a.storeGroupParticipantEvents(context.Background(), &events.GroupInfo{
		JID:        eventGroup,
		Sender:     &eventAdminLID,
		SenderPN:   &eventAdminPN,
		Timestamp:  eventTime,
		JoinReason: "invite",
		Join:       []types.JID{eventMemberLID},
		Promote:    []types.JID{eventMemberLID},
	})
	if err != nil || n != 2 {
		t.Fatalf("stored %d events, err=%v; want 2", n, err)
	}
	for _, ev := range listEvents(t, a.db) {
		if ev.ParticipantJID != eventMemberPN.String() || ev.ActorJID != eventAdminPN.String() {
			t.Fatalf("identities not canonical: %+v", ev)
		}
		if !ev.EventAt.Equal(eventTime) || ev.ObservedAt.IsZero() {
			t.Fatalf("times not kept: %+v", ev)
		}
		wantReason := map[string]string{store.GroupParticipantJoin: "invite"}[ev.Action]
		if ev.Reason != wantReason {
			t.Fatalf("reason = %q for %s, want %q", ev.Reason, ev.Action, wantReason)
		}
	}
}

func TestGroupInfoWithoutParticipantChangesStoresNothing(t *testing.T) {
	a, _ := newFakeSyncApp(t)
	member := []types.JID{eventMemberPN}
	for _, ev := range []*events.GroupInfo{
		nil,
		{JID: eventGroup, Timestamp: eventTime, Name: &types.GroupName{Name: "Renamed"}},
		{JID: eventMemberPN, Timestamp: eventTime, Join: member},
		{JID: eventGroup, Join: member},
	} {
		if n, err := a.storeGroupParticipantEvents(context.Background(), ev); err != nil || n != 0 {
			t.Fatalf("stored %d for %+v, err=%v", n, ev, err)
		}
	}
}

// A change seen live, then the same notification replayed on reconnect:
// one journal row, both deliveries acknowledged, roster untouched.
func TestSyncJournalsGroupChangesOnceAndLeavesTheRoster(t *testing.T) {
	a, f := newFakeSyncApp(t)
	addFollowHandler(t, a, f)
	if err := a.db.UpsertGroup(eventGroup.String(), "Synthetic group", eventAdminPN.String(), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReplaceGroupParticipants(eventGroup.String(), []store.GroupParticipant{
		{UserJID: eventAdminPN.String(), Role: "superadmin"},
		{UserJID: eventMemberPN.String(), Role: "member"},
	}); err != nil {
		t.Fatal(err)
	}
	before, err := a.db.ListGroupParticipants(eventGroup.String())
	if err != nil {
		t.Fatal(err)
	}

	leave := &events.GroupInfo{JID: eventGroup, Sender: &eventAdminPN, Timestamp: time.Now().Add(time.Hour), Leave: []types.JID{eventMemberPN}}
	for delivery := 1; delivery <= 2; delivery++ {
		if !f.emitForAck(leave) {
			t.Fatalf("delivery %d was not acknowledged", delivery)
		}
	}
	evs := listEvents(t, a.db)
	if len(evs) != 1 || evs[0].Action != store.GroupParticipantLeave || evs[0].ParticipantJID != eventMemberPN.String() {
		t.Fatalf("want one journaled leave, got %+v", evs)
	}
	after, err := a.db.ListGroupParticipants(eventGroup.String())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("roster changed:\nbefore %+v\nafter  %+v", before, after)
	}
}

// With synchronous acks, a notification that could not be journaled stays
// unacknowledged so WhatsApp delivers it again after reconnecting.
func TestSyncWithholdsTheAckWhenTheJournalWriteFails(t *testing.T) {
	a, f := newFakeSyncApp(t)
	addFollowHandler(t, a, f)
	raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`DROP TABLE group_participant_events`); err != nil {
		t.Fatal(err)
	}
	if f.emitForAck(&events.GroupInfo{JID: eventGroup, Timestamp: eventTime, Join: []types.JID{eventMemberPN}}) {
		t.Fatal("acknowledged a participant change that was not stored")
	}
	if !f.emitForAck(&events.GroupInfo{JID: eventGroup, Timestamp: eventTime, Name: &types.GroupName{Name: "Renamed"}}) {
		t.Fatal("withheld the ack for a change without participants")
	}
}

// One-shot commands connect too and receive the same offline backlog.
func TestStandaloneCommandsJournalGroupChanges(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	if err := a.attachStandalone(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !f.emitForAck(&events.GroupInfo{JID: eventGroup, Timestamp: eventTime, Demote: []types.JID{eventMemberPN}}) {
		t.Fatal("standalone command did not acknowledge the stored change")
	}
	evs := listEvents(t, a.db)
	if len(evs) != 1 || evs[0].Action != store.GroupParticipantDemote {
		t.Fatalf("standalone command lost the change: %+v", evs)
	}
}

// Between commands no policy is attached: leave participant changes
// unacknowledged for the next connection instead of dropping them.
func TestDetachedSessionLeavesGroupChangesForRedelivery(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	if f.emitForAck(&events.GroupInfo{JID: eventGroup, Timestamp: eventTime, Join: []types.JID{eventMemberPN}}) {
		t.Fatal("acknowledged a participant change nobody stored")
	}
	if !f.emitForAck(&events.GroupInfo{JID: eventGroup, Timestamp: eventTime, Name: &types.GroupName{Name: "Renamed"}}) {
		t.Fatal("withheld the ack for a change without participants")
	}
	if evs := listEvents(t, a.db); len(evs) != 0 {
		t.Fatalf("detached session stored %+v", evs)
	}
}

// A follow sync that is shutting down, or whose context has ended, stores
// nothing and leaves the change for the next connection.
func TestStoppingSyncLeavesGroupChangesForRedelivery(t *testing.T) {
	change := &events.GroupInfo{JID: eventGroup, Timestamp: eventTime, Join: []types.JID{eventMemberPN}}
	renamed := &events.GroupInfo{JID: eventGroup, Timestamp: eventTime, Name: &types.GroupName{Name: "Renamed"}}
	for _, stopping := range []string{"drained media queue", "canceled sync", "canceled command"} {
		t.Run(stopping, func(t *testing.T) {
			a, _ := newFakeSyncApp(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			opts := SyncOptions{Mode: SyncModeFollow, standalone: stopping == "canceled command"}
			var mediaQ *mediaQueue
			if stopping == "drained media queue" {
				mediaQ = newMediaQueue(1)
				if !mediaQ.waitIdle(ctx) {
					t.Fatal("media queue did not drain")
				}
			} else {
				cancel()
			}
			var stored, last atomic.Int64
			handle, _ := a.newSyncEventHandler(ctx, opts, &stored, &last,
				make(chan struct{}, 1), make(chan struct{}, 1), make(chan staleReconnectRequest, 1),
				func(string, string) {}, nil, nil, &syncPresence{}, mediaQ)
			if handle(change) {
				t.Fatal("acknowledged a participant change that was not stored")
			}
			if !handle(renamed) {
				t.Fatal("withheld the ack for a change without participants")
			}
			if evs := listEvents(t, a.db); len(evs) != 0 {
				t.Fatalf("stored while stopping: %+v", evs)
			}
		})
	}
}

// Private group replies pin their author's hidden identity until WhatsApp
// confirms the phone mapping. The journal waits for the same confirmation.
func TestJournalIdentityWaitsForPrivateReplyAuthorVerification(t *testing.T) {
	a := newTestApp(t)
	w := &privateHistoryWA{fakeWA: newFakeWA(), verified: types.NewJID("456", types.HiddenUserServer)}
	a.wa = w
	if err := a.RecordSendIntent(WithPrivateReplyChat(t.Context(), eventMemberLID), eventMemberLID, "private"); err != nil {
		t.Fatal(err)
	}
	// No mapping yet, so the change is journaled under the hidden identity.
	if _, err := a.storeGroupParticipantEvents(t.Context(), &events.GroupInfo{JID: eventGroup, Timestamp: eventTime, Join: []types.JID{eventMemberLID}}); err != nil {
		t.Fatal(err)
	}
	w.lids[eventMemberLID] = eventMemberPN
	w.connected = true
	for _, step := range []struct{ verified, want types.JID }{
		{w.verified, eventMemberLID},
		{eventMemberLID, eventMemberPN},
	} {
		w.verified = step.verified
		if err := a.migrateHistoricalLIDs(t.Context()); err != nil {
			t.Fatal(err)
		}
		evs := listEvents(t, a.db)
		if len(evs) != 1 || evs[0].ParticipantJID != step.want.String() {
			t.Fatalf("verified as %s: events = %+v, want participant %s", step.verified, evs, step.want)
		}
	}
	if tracked, err := a.db.HasPrivateReplyAuthor(eventMemberLID.String()); err != nil || !tracked {
		t.Fatalf("journal reconciliation dropped the quoted author: %v %v", tracked, err)
	}
}
