package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
)

func TestNoAppStateRecoveryRequestSkipsPhoneAfterFullSyncFails(t *testing.T) {
	a := newTestApp(t)
	a.opts.NoAppStateRecoveryRequest = true
	codes := captureWarningCodes(t, a)
	var fullSyncs, recoveryCalls atomic.Int32
	f := &appStateContextWA{fakeWA: newFakeWA()}
	f.fetchAppState = func(_ context.Context, _ string, fullSync, _ bool) error {
		if fullSync {
			fullSyncs.Add(1)
		}
		return appstate.ErrMismatchingLTHash
	}
	f.requestAppStateRecovery = func(context.Context, string) (types.MessageID, error) {
		recoveryCalls.Add(1)
		return "recovery-req", nil
	}
	a.wa = f

	var recoveries sync.Map
	name := string(appstate.WAPatchRegularLow)
	recoveries.Store(name, struct{}{})
	a.recoverAppStateCollection(t.Context(), name, &recoveries, time.Second)

	if fullSyncs.Load() != 1 {
		t.Fatalf("full syncs = %d, want 1 (the server full sync still runs)", fullSyncs.Load())
	}
	if recoveryCalls.Load() != 0 {
		t.Fatalf("recovery requests = %d, want 0", recoveryCalls.Load())
	}
	if got := codes(); !slices.Equal(got, []string{"app_state_recovery_skipped"}) {
		t.Fatalf("warnings = %v, want only app_state_recovery_skipped", got)
	}
}

func TestNoAppStateRecoveryRequestSkipsBackgroundRequest(t *testing.T) {
	a := newTestApp(t)
	a.opts.NoAppStateRecoveryRequest = true
	codes := captureWarningCodes(t, a)
	f := newFakeWA()
	a.wa = f

	a.requestBackgroundAppStateRecovery(t.Context(), appstate.WAPatchRegularLow, 1)
	// Within the throttle interval nothing would have been sent: no warning.
	a.requestBackgroundAppStateRecovery(t.Context(), appstate.WAPatchRegularLow, 2)

	f.mu.Lock()
	requested := len(f.appStateRecoveries)
	f.mu.Unlock()
	if requested != 0 {
		t.Fatalf("recovery requests = %d, want 0", requested)
	}
	if got := codes(); !slices.Equal(got, []string{"app_state_recovery_skipped"}) {
		t.Fatalf("warnings = %v, want only app_state_recovery_skipped", got)
	}
}

func TestNoAppStateRecoveryRequestFailsReplayNamingTheOption(t *testing.T) {
	a := newTestApp(t)
	a.opts.NoAppStateRecoveryRequest = true
	f := newFakeWA()
	a.wa = f

	err := a.recoverMismatchingAppState(t.Context(), appstate.WAPatchRegularLow, 1, &appStatePersistenceTracker{}, nil)
	if !errors.Is(err, ErrAppStateRecoveryRequestDisabled) || !strings.Contains(err.Error(), "--no-app-state-recovery-request") {
		t.Fatalf("err = %v, want ErrAppStateRecoveryRequestDisabled naming the flag", err)
	}
	f.mu.Lock()
	requested := len(f.appStateRecoveries)
	f.mu.Unlock()
	if requested != 0 {
		t.Fatalf("recovery requests = %d, want 0", requested)
	}
}
