package app

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types/events"
)

func (f *fakeWA) connects() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connectCalls
}

// A socket that closes as its handshake ends leaves whatsmeow disconnected
// without an error or a Disconnected event.
func TestSyncFollowReplacesDeadSocket(t *testing.T) {
	a := newTestApp(t)
	synctest.Test(t, func(t *testing.T) {
		f := &handshakeWA{fakeWA: newFakeWA(), connect: func(context.Context, wa.ConnectOptions) error { return nil }}
		a.wa = f
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := a.Sync(ctx, SyncOptions{Mode: SyncModeFollow})
			done <- err
		}()
		time.Sleep(time.Minute + time.Second)
		if !f.IsConnected() || f.connects() != 1 {
			t.Errorf("connected = %v after %d reconnects", f.IsConnected(), f.connects())
		}
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		a.Close()
	})
}

func TestSyncFollowLeavesRunningConnectAlone(t *testing.T) {
	a, f := newFakeSyncApp(t)
	synctest.Test(t, func(t *testing.T) {
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		signals := newTestSyncSignals()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := a.runSyncFollow(ctx, 0, SyncPresenceModeNormal, &signals.stored, &signals.lastEvent, signals.disconnected, signals.loggedOut, signals.stale)
			done <- err
		}()
		<-a.connectGate
		time.Sleep(5*time.Minute + time.Second)
		if n := f.connects(); n != 0 {
			t.Errorf("%d connects while another one was running", n)
		}
		a.connectGate <- struct{}{}
		time.Sleep(time.Minute)
		if n := f.connects(); n != 1 {
			t.Errorf("%d connects after it ended, want 1", n)
		}
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

func TestSyncFollowLeavesHealthyLineAlone(t *testing.T) {
	a, f := newFakeSyncApp(t)
	stderr := captureStderr(t, func() {
		synctest.Test(t, func(t *testing.T) {
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			if err := f.Connect(t.Context(), wa.ConnectOptions{}); err != nil {
				t.Fatal(err)
			}
			rechecks := 0
			defer a.ingestion.attach(&eventPolicy{handle: func(evt any) bool {
				if _, ok := evt.(scheduledRecheck); ok {
					rechecks++
				}
				return true
			}})()
			signals := newTestSyncSignals()
			var epoch atomic.Int64
			epoch.Store(1)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				_, err := a.runSyncFollow(ctx, 0, SyncPresenceModeNormal, &signals.stored, &epoch, signals.disconnected, signals.loggedOut, signals.stale)
				done <- err
			}()
			time.Sleep(30*time.Minute + time.Second)
			if n := f.connects(); n != 1 || epoch.Load() != 1 {
				t.Errorf("%d connects, connection epoch moved = %v", n, epoch.Load() != 1)
			}
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
			if rechecks != 30 {
				t.Errorf("%d rechecks in 30 minutes", rechecks)
			}
		})
	})
	if stderr != "\nStopping sync.\n" {
		t.Errorf("a healthy line printed %q", stderr)
	}
}

// Stopping an offline line ends well also when it was about to reconnect.
func TestSyncFollowStopsWhileReconnecting(t *testing.T) {
	a, f := newFakeSyncApp(t)
	f.connectDelay = time.Second
	for _, after := range []time.Duration{time.Minute, time.Minute + 500*time.Millisecond} {
		// Exercise both orders of select.
		for range 50 {
			synctest.Test(t, func(t *testing.T) {
				a := &App{wa: f, opts: a.opts}
				if err := a.OpenWA(); err != nil {
					t.Fatal(err)
				}
				signals := newTestSyncSignals()
				ctx, cancel := context.WithTimeout(t.Context(), after)
				defer cancel()
				if _, err := a.runSyncFollow(ctx, 0, SyncPresenceModeNormal, &signals.stored, &signals.lastEvent, signals.disconnected, signals.loggedOut, signals.stale); err != nil {
					t.Fatalf("stopped after %s: %v", after, err)
				}
			})
		}
	}
}

// signalOnCheckWA gets a signal just as sync finds itself offline.
type signalOnCheckWA struct {
	*fakeWA
	signal chan struct{}
}

func (f signalOnCheckWA) IsConnected() bool {
	select {
	case f.signal <- struct{}{}:
	default:
	}
	return false
}

func TestSyncFollowOfflineAlreadyReconnecting(t *testing.T) {
	a := newTestApp(t)
	synctest.Test(t, func(t *testing.T) {
		signals := newTestSyncSignals()
		f := signalOnCheckWA{newFakeWA(), signals.disconnected}
		a := &App{wa: f, opts: a.opts}
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute+time.Second)
		defer cancel()
		if _, err := a.runSyncFollow(ctx, 0, SyncPresenceModeNormal, &signals.stored, &signals.lastEvent, signals.disconnected, signals.loggedOut, signals.stale); err != nil {
			t.Fatal(err)
		}
		if n := f.connects(); n != 1 {
			t.Errorf("%d connects for two signals at once", n)
		}
	})
}

func TestSyncFollowOfflineLogoutWins(t *testing.T) {
	a := newTestApp(t)
	// Exercise both orders of select.
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			signals := newTestSyncSignals()
			f := signalOnCheckWA{newFakeWA(), signals.loggedOut}
			a := &App{wa: f, opts: a.opts}
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			_, err := a.runSyncFollow(t.Context(), 0, SyncPresenceModeNormal, &signals.stored, &signals.lastEvent, signals.disconnected, signals.loggedOut, signals.stale)
			if n := f.connects(); err != nil || n != 0 {
				t.Fatalf("err = %v, %d connects after the logout", err, n)
			}
		})
	}
}

func TestSecondTemporaryBanIsRespected(t *testing.T) {
	a, f := newFakeSyncApp(t)
	synctest.Test(t, func(t *testing.T) {
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		f.emit(&events.TemporaryBan{Expire: time.Minute})
		time.Sleep(time.Minute)
		if !a.canReconnect() {
			t.Fatal("still waiting after the ban ended")
		}
		f.emit(&events.TemporaryBan{Expire: time.Hour})
		f.connectErrs = []error{context.DeadlineExceeded}
		if err := a.Connect(t.Context(), false, nil); err == nil {
			t.Fatal("connected")
		}
		if a.canReconnect() {
			t.Fatal("a failed connect ended the ban early")
		}
		if err := f.Connect(t.Context(), wa.ConnectOptions{}); err != nil {
			t.Fatal(err)
		}
		if !a.canReconnect() {
			t.Fatal("still waiting after a confirmed login")
		}
		a.Close()
	})
}

func TestRefusedLoginWaits(t *testing.T) {
	a, f := newFakeSyncApp(t)
	synctest.Test(t, func(t *testing.T) {
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		// minutes is how many looks of sync's pass until it tries again.
		minutes := func() (n int) {
			for n == 0 || !a.canReconnect() && n < 1000 {
				time.Sleep(time.Minute)
				n++
			}
			return n
		}
		for i, want := range []int{1, 2, 4, 8, 16, 32, 60, 60, 60} {
			f.emit(&events.ConnectFailure{Reason: events.ConnectFailureGeneric})
			if n := minutes(); n != want {
				t.Errorf("refusal %d: tried again after %d minutes, want %d", i+1, n, want)
			}
		}
		// A ban lasts what it lasts, also when a command gets another refusal.
		f.emit(&events.ClientOutdated{})
		f.emit(&events.TemporaryBan{Expire: 90 * time.Minute})
		f.emit(&events.ConnectFailure{Reason: events.ConnectFailureGeneric})
		if n := minutes(); n != 90 {
			t.Errorf("tried again %d minutes into a ban of 90", n)
		}
		for _, expire := range []time.Duration{0, -time.Hour, time.Minute} {
			f.emit(&events.TemporaryBan{Expire: expire})
			if n := minutes(); n != 60 {
				t.Errorf("a ban of %s: tried again after %d minutes, want 60 as for any other refusal", expire, n)
			}
		}
		f.emit(&events.ClientOutdated{})
		time.Sleep(365 * 24 * time.Hour)
		if a.canReconnect() {
			t.Error("tried again with an outdated client")
		}
		a.Close()
	})
}
