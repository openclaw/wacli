package app

import (
	"context"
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

// logoutOnCheckWA is logged out just as sync finds itself offline.
type logoutOnCheckWA struct {
	*fakeWA
	loggedOut chan struct{}
}

func (f logoutOnCheckWA) IsConnected() bool {
	f.loggedOut <- struct{}{}
	return false
}

func TestSyncFollowOfflineLogoutWins(t *testing.T) {
	a := newTestApp(t)
	// Exercise both orders of select.
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			signals := newTestSyncSignals()
			f := logoutOnCheckWA{newFakeWA(), signals.loggedOut}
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
