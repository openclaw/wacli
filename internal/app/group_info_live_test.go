package app

import (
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
	f.groups[testGroupJID] = testGroup("Old")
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
