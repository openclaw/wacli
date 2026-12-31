package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

func twoMemberGroup(name string) *types.GroupInfo {
	g := testGroup(name)
	g.Participants = append(g.Participants, types.GroupParticipant{JID: types.NewJID("15550000002", types.DefaultUserServer)})
	return g
}

// An explicit lookup that is in flight when the group changes must not
// overwrite the snapshot a later message stored from the newer roster. The
// caller still gets the live answer it waited for.
func TestLiveGroupInfoInvalidatedInFlightCannotOverwriteNewerSnapshot(t *testing.T) {
	a := newTestApp(t)
	f := &delayedGroupAnswerWA{fakeWA: newFakeWA(), ready: make(chan struct{}), release: make(chan struct{})}
	a.wa = f
	f.groups[testGroupJID] = testGroup("Old")
	type result struct {
		live LiveGroupInfo
		err  error
	}
	done := make(chan result, 1)
	go func() {
		live, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
		done <- result{live, err}
	}()
	t.Cleanup(func() {
		select {
		case <-f.release:
		default:
			close(f.release)
		}
	})
	<-f.ready

	// A member joins: the change notification arrives, and the next message
	// stores the newer roster.
	a.forgetGroupInfo(testGroupJID)
	f.mu.Lock()
	f.groups[testGroupJID] = twoMemberGroup("New")
	f.mu.Unlock()
	storeGroupText(t, t.Context(), a, "after-change")
	if got := storedParticipants(t, a); got != 2 {
		t.Fatalf("newer snapshot not stored: participants=%d, want 2", got)
	}

	close(f.release)
	res := <-done
	if res.err != nil {
		t.Fatalf("LookupGroupInfoLive: %v", res.err)
	}
	if res.live.Info == nil || res.live.Info.GroupName.Name != "Old" || len(res.live.Info.Participants) != 1 {
		t.Fatalf("caller must get the live answer it waited for, got %+v", res.live.Info)
	}
	if !errors.Is(res.live.StoreErr, ErrGroupInfoSuperseded) {
		t.Fatalf("StoreErr = %v, want ErrGroupInfoSuperseded", res.live.StoreErr)
	}
	if got := storedParticipants(t, a); got != 2 {
		t.Fatalf("late explicit answer overwrote the newer snapshot: participants=%d, want 2", got)
	}
	assertGroupChatName(t, a, "New")
}

// An explicit lookup always asks WhatsApp, and its stored answer becomes the
// one that message storage reuses, so an older cached answer cannot be
// written back over it.
func TestLiveGroupInfoIsNeverServedFromCacheAndReplacesIt(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	f.groups[testGroupJID] = testGroup("Old")
	storeGroupText(t, t.Context(), a, "m1")
	assertGroupInfoCalls(t, f, 1)

	f.mu.Lock()
	f.groups[testGroupJID] = twoMemberGroup("New")
	f.mu.Unlock()
	live, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
	if err != nil || live.StoreErr != nil {
		t.Fatalf("LookupGroupInfoLive: live=%+v err=%v", live, err)
	}
	assertGroupInfoCalls(t, f, 2)
	if live.Info.GroupName.Name != "New" {
		t.Fatalf("explicit lookup answered from the cache: %q", live.Info.GroupName.Name)
	}
	if got := storedParticipants(t, a); got != 2 {
		t.Fatalf("live answer not stored: participants=%d, want 2", got)
	}

	storeGroupText(t, t.Context(), a, "m2")
	assertGroupInfoCalls(t, f, 2)
	if got := storedParticipants(t, a); got != 2 {
		t.Fatalf("older cached answer overwrote the live snapshot: participants=%d, want 2", got)
	}
}

// A message lookup that started before the explicit one and answers after it
// must not store its older roster over the explicit answer.
func TestLiveGroupInfoSupersedesOlderInFlightMessageLookup(t *testing.T) {
	a := newTestApp(t)
	f := &delayedGroupAnswerWA{fakeWA: newFakeWA(), ready: make(chan struct{}), release: make(chan struct{})}
	a.wa = f
	old := testGroup("Old")
	old.Participants[0].JID = types.NewJID("111", types.HiddenUserServer)
	old.Participants[0].PhoneNumber = types.NewJID("15550000009", types.DefaultUserServer)
	f.groups[testGroupJID] = old
	done := make(chan error, 1)
	go func() {
		done <- a.storeParsedMessage(t.Context(), wa.ParsedMessage{Chat: testGroupJID, ID: "old", Timestamp: time.Now(), Text: "old"}, messageStoreOptions{})
	}()
	t.Cleanup(func() {
		select {
		case <-f.release:
		default:
			close(f.release)
		}
	})
	<-f.ready

	f.mu.Lock()
	f.groups[testGroupJID] = twoMemberGroup("New")
	f.mu.Unlock()
	live, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
	if err != nil || live.StoreErr != nil {
		t.Fatalf("LookupGroupInfoLive: live=%+v err=%v", live, err)
	}
	close(f.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := storedParticipants(t, a); got != 2 {
		t.Fatalf("older message lookup overwrote the explicit answer: participants=%d, want 2", got)
	}
	if got := f.ResolveLIDToPN(t.Context(), old.Participants[0].JID); got != old.Participants[0].JID {
		t.Fatalf("superseded lookup persisted %s", got)
	}
	assertGroupChatName(t, a, "New")
}

// A failed explicit lookup is neither stored nor kept for reuse.
func TestLiveGroupInfoFailureIsNotKept(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	f.groupInfoErr = errors.New("synthetic lookup failure")
	if _, err := a.LookupGroupInfoLive(t.Context(), testGroupJID); err == nil {
		t.Fatal("want the lookup error")
	}
	f.mu.Lock()
	f.groupInfoErr = nil
	f.groups[testGroupJID] = testGroup("Project")
	f.mu.Unlock()
	storeGroupText(t, t.Context(), a, "m1")
	assertGroupInfoCalls(t, f, 2)
	if got := storedParticipants(t, a); got != 1 {
		t.Fatalf("participants=%d, want 1", got)
	}
}

// A failed write is reported and retried by the group's next message.
func TestLiveGroupInfoFailedWriteIsRetried(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	f.groups[testGroupJID] = testGroup("Project")
	renameTable(t, a, "groups", "groups_away")
	live, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
	renameTable(t, a, "groups_away", "groups")
	if err != nil || live.Info == nil || live.StoreErr == nil || errors.Is(live.StoreErr, ErrGroupInfoSuperseded) {
		t.Fatalf("want the live answer and a write error: live=%+v err=%v", live, err)
	}
	storeGroupText(t, t.Context(), a, "m1")
	assertGroupInfoCalls(t, f, 1)
	if got := storedParticipants(t, a); got != 1 {
		t.Fatalf("snapshot not retried after the failed write: participants=%d", got)
	}
}

func TestOverlappingLiveGroupLookupsKeepLatestSuccess(t *testing.T) {
	for _, fail := range []bool{true, false} {
		t.Run(map[bool]string{true: "second fails", false: "second succeeds"}[fail], func(t *testing.T) {
			a := newTestApp(t)
			f := &delayedGroupAnswerWA{fakeWA: newFakeWA(), ready: make(chan struct{}), release: make(chan struct{})}
			a.wa = f
			f.groups[testGroupJID] = testGroup("First")
			done := make(chan error, 1)
			go func() {
				result, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
				done <- errors.Join(err, result.StoreErr)
			}()
			<-f.ready
			f.mu.Lock()
			f.groups[testGroupJID] = twoMemberGroup("Second")
			if fail {
				f.groupInfoErr = errors.New("synthetic failure")
			}
			f.mu.Unlock()
			_, second := a.LookupGroupInfoLive(t.Context(), testGroupJID)
			close(f.release)
			first := <-done
			if (second != nil) != fail {
				t.Fatalf("second lookup error %v", second)
			}
			want := 2
			if fail {
				want = 1
				if first != nil {
					t.Fatalf("successful lookup discarded: %v", first)
				}
			} else if !errors.Is(first, ErrGroupInfoSuperseded) {
				t.Fatalf("stale answer error %v", first)
			}
			if got := storedParticipants(t, a); got != want {
				t.Errorf("stored participants %d, want %d", got, want)
			}
		})
	}
}

// Storing a group clears its left marker, so a lookup that was in flight when
// the account left must not be stored over it.
func TestMarkGroupLeftOutlivesAnEarlierLookup(t *testing.T) {
	a := newTestApp(t)
	f := &delayedGroupAnswerWA{fakeWA: newFakeWA(), ready: make(chan struct{}), release: make(chan struct{})}
	a.wa = f
	f.groups[testGroupJID] = testGroup("Group")
	if err := a.db.UpsertGroup(testGroupJID.String(), "Group", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		result, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
		done <- errors.Join(err, result.StoreErr)
	}()
	<-f.ready
	held, err := a.MarkGroupLeft(testGroupJID, time.Now())
	close(f.release)
	if err != nil || !held {
		t.Fatalf("MarkGroupLeft: held=%t, %v", held, err)
	}
	if err := <-done; !errors.Is(err, ErrGroupInfoSuperseded) {
		t.Errorf("lookup from before the leave: %v, want ErrGroupInfoSuperseded", err)
	}
	if n, err := a.db.CountLeftGroups(); err != nil || n != 1 {
		t.Fatalf("groups marked left = %d, %v, want the marker kept", n, err)
	}
}

func (f *delayedGroupAnswerWA) GroupInfoSnapshot(ctx context.Context, jid types.JID) (*types.GroupInfo, error) {
	return f.GetGroupInfo(ctx, jid)
}

func TestLaterIngestionSupersedesLiveRoster(t *testing.T) {
	a := newTestApp(t)
	f := &delayedGroupAnswerWA{fakeWA: newFakeWA(), ready: make(chan struct{}), release: make(chan struct{})}
	a.wa = f
	f.groups[testGroupJID] = testGroup("First")
	done := make(chan error, 1)
	go func() {
		result, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
		done <- errors.Join(err, result.StoreErr)
	}()
	<-f.ready
	f.mu.Lock()
	f.groups[testGroupJID] = twoMemberGroup("Latest")
	f.mu.Unlock()
	storeGroupText(t, t.Context(), a, "new")
	close(f.release)
	if err := <-done; !errors.Is(err, ErrGroupInfoSuperseded) {
		t.Fatal(err)
	}
	if got := storedParticipants(t, a); got != 2 {
		t.Fatalf("got %d participants", got)
	}
}

func TestGroupSnapshotUsesReportedPhoneIdentity(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	g := testGroup("Roster")
	g.Participants[0].JID = types.NewJID("111", types.HiddenUserServer)
	g.Participants[0].PhoneNumber = types.NewJID("15550000001", types.DefaultUserServer)
	f.groups[testGroupJID] = g
	live, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
	if err != nil || live.StoreErr != nil {
		t.Fatalf("lookup: %v, store: %v", err, live.StoreErr)
	}
	if got := f.ResolveLIDToPN(t.Context(), g.Participants[0].JID); got != g.Participants[0].PhoneNumber {
		t.Fatalf("sender still resolves to %s", got)
	}
	rows, err := a.db.ListGroupParticipants(testGroupJID.String())
	if err != nil || len(rows) != 1 || rows[0].UserJID != g.Participants[0].PhoneNumber.String() {
		t.Fatalf("roster %+v, %v", rows, err)
	}
}

type delayedSnapshotWA struct {
	*delayedGroupAnswerWA
	called, allow chan struct{}
}

func (f *delayedSnapshotWA) GroupInfoSnapshot(ctx context.Context, jid types.JID) (*types.GroupInfo, error) {
	select {
	case <-f.called:
		return f.delayedGroupAnswerWA.GroupInfoSnapshot(ctx, jid)
	default:
	}
	info, err := f.fakeWA.GetGroupInfo(ctx, jid)
	close(f.called)
	<-f.allow
	return info, err
}

func TestNewerPendingIngestionSurvivesExplicitAnswer(t *testing.T) {
	a := newTestApp(t)
	f := &delayedSnapshotWA{delayedGroupAnswerWA: &delayedGroupAnswerWA{fakeWA: newFakeWA(), ready: make(chan struct{}), release: make(chan struct{})}, called: make(chan struct{}), allow: make(chan struct{})}
	a.wa = f
	f.groups[testGroupJID] = testGroup("First")
	done := make(chan error, 1)
	go func() {
		result, err := a.LookupGroupInfoLive(t.Context(), testGroupJID)
		done <- errors.Join(err, result.StoreErr)
	}()
	<-f.called
	f.mu.Lock()
	f.groups[testGroupJID] = twoMemberGroup("Latest")
	f.mu.Unlock()
	written := make(chan error, 1)
	go func() {
		written <- a.storeParsedMessage(t.Context(), wa.ParsedMessage{Chat: testGroupJID, ID: "new", Timestamp: time.Now(), Text: "test"}, messageStoreOptions{})
	}()
	<-f.ready
	close(f.allow)
	first := <-done
	close(f.release)
	if err := <-written; err != nil || first != nil {
		t.Fatalf("lookup: %v, ingestion: %v", first, err)
	}
	if got := storedParticipants(t, a); got != 2 {
		t.Fatalf("got %d participants", got)
	}
}
