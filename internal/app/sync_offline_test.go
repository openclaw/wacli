package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openclaw/wacli/internal/out"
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
		// The latest refusal counts, also when its wait is shorter.
		f.emit(&events.ClientOutdated{})
		f.emit(&events.TemporaryBan{Expire: 90 * time.Minute})
		if n := minutes(); n != 90 {
			t.Errorf("tried again %d minutes into a ban of 90", n)
		}
		f.emit(&events.ConnectFailure{Reason: events.ConnectFailureGeneric})
		if n := minutes(); n != 1 {
			t.Errorf("tried again after %d minutes, want 1: the ban was another matter", n)
		}
		f.emit(&events.TemporaryBan{})
		time.Sleep(365 * 24 * time.Hour)
		if a.canReconnect() {
			t.Error("tried again during a ban without an end")
		}
		a.Close()
	})
}

// followWithLimit runs sync's loop with --max-reconnect 5m until act returns.
func followWithLimit(t *testing.T, a *App, act func(signals *testSyncSignals, done <-chan error)) {
	t.Helper()
	signals := newTestSyncSignals()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, err := a.runSyncFollow(ctx, 5*time.Minute, SyncPresenceModeNormal, &signals.stored, &signals.lastEvent, signals.disconnected, signals.loggedOut, signals.stale)
		done <- err
	}()
	time.Sleep(time.Second)
	act(signals, done)
	cancel()
	<-ended
}

// hangingWA never gets to connect by itself.
type hangingWA struct{ *fakeWA }

func (f hangingWA) ReconnectWithBackoff(ctx context.Context, _, _ time.Duration, _ wa.ConnectOptions) error {
	<-ctx.Done()
	return ctx.Err()
}

// closingWA connects every time, and WhatsApp closes it a second later without
// another event, as it does with a 503.
type closingWA struct {
	*fakeWA
	disconnected chan struct{}
}

func (f closingWA) ReconnectWithBackoff(context.Context, time.Duration, time.Duration, wa.ConnectOptions) error {
	time.AfterFunc(time.Second, func() {
		f.emit(&events.Disconnected{})
		select {
		case f.disconnected <- struct{}{}:
		default:
		}
	})
	return nil
}

func TestMaxReconnectCoversClosedLogins(t *testing.T) {
	a := newTestApp(t)
	synctest.Test(t, func(t *testing.T) {
		signals := newTestSyncSignals()
		f := closingWA{newFakeWA(), signals.disconnected}
		a := &App{wa: f, opts: a.opts}
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		start := time.Now()
		f.emit(&events.Disconnected{})
		signals.disconnected <- struct{}{}
		_, err := a.runSyncFollow(ctx, 5*time.Minute, SyncPresenceModeNormal, &signals.stored, &signals.lastEvent, signals.disconnected, signals.loggedOut, signals.stale)
		if took := time.Since(start); took != 5*time.Minute || err == nil {
			t.Errorf("stopped after %s with %v", took, err)
		}
		time.Sleep(time.Minute)
	})
}

func TestMaxReconnectCountsEachOutage(t *testing.T) {
	type client struct {
		*App
		*fakeWA
		signals *testSyncSignals
	}
	lose := func(c client) {
		c.fakeWA.Disconnect()
		c.emit(&events.Disconnected{})
		c.signals.disconnected <- struct{}{}
	}
	// Another command logs in while sync's own attempt hangs.
	login := func(t *testing.T, c client) {
		time.Sleep(3 * time.Minute)
		if err := c.App.Connect(t.Context(), false, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
	}
	for _, tc := range []struct {
		name  string
		act   func(*testing.T, client)
		stops time.Duration // 0 if it never does
	}{
		{"good login", func(t *testing.T, c client) { lose(c); login(t, c) }, 0},
		{"lost again", func(t *testing.T, c client) { lose(c); login(t, c); lose(c) }, 9 * time.Minute},
		// Sync notices at its next look, 59 seconds later.
		{"lost without an event", func(_ *testing.T, c client) { c.fakeWA.Disconnect() }, 5*time.Minute + 59*time.Second},
		{"a command can't reconnect", func(t *testing.T, c client) {
			c.fakeWA.Disconnect()
			c.connectErrs = []error{context.DeadlineExceeded}
			if err := c.App.Connect(t.Context(), false, nil); err == nil {
				t.Fatal("connected")
			}
		}, 5 * time.Minute},
		{"first login without an answer", nil, 5*time.Minute - time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, f := newFakeSyncApp(t)
			a.wa = hangingWA{f}
			synctest.Test(t, func(t *testing.T) {
				if err := a.OpenWA(); err != nil {
					t.Fatal(err)
				}
				f.connected = true
				if tc.act != nil {
					f.emit(&events.Connected{})
				}
				followWithLimit(t, a, func(signals *testSyncSignals, done <-chan error) {
					start := time.Now()
					if tc.act != nil {
						tc.act(t, client{a, f, signals})
					}
					select {
					case err := <-done:
						if took := time.Since(start); took != tc.stops || err == nil {
							t.Errorf("stopped after %s with %v, want %s", took, err, tc.stops)
						}
					case <-time.After(time.Hour):
						if tc.stops != 0 {
							t.Error("never stopped")
						}
					}
				})
				a.Close()
			})
		})
	}
}

// A good login whose revocation marker can't be cleared isn't an outage.
func TestMaxReconnectIgnoresOtherErrors(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := os.MkdirAll(filepath.Join(a.opts.StoreDir, sessionRevokedFilename, "busy"), 0o700); err != nil {
		t.Fatal(err)
	}
	captureStderr(t, func() {
		synctest.Test(t, func(t *testing.T) {
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			if err := f.Connect(t.Context(), wa.ConnectOptions{}); err != nil {
				t.Fatal(err)
			}
			followWithLimit(t, a, func(signals *testSyncSignals, done <-chan error) {
				// Nor does an error on a connection that stays open.
				f.emit(&events.StreamError{Code: "synthetic"})
				time.Sleep(10 * time.Minute)
				f.Disconnect()
				f.emit(&events.Disconnected{})
				signals.disconnected <- struct{}{}
				time.Sleep(time.Hour)
				if len(done) != 0 {
					t.Errorf("a good login was closed: %v", <-done)
				}
			})
		})
	})
}

// The login is confirmed just as the time runs out: whichever is first counts,
// and a login that counted stays open.
func TestMaxReconnectAndLoginAtOnce(t *testing.T) {
	a := newTestApp(t)
	kept := 0
	for range 300 {
		synctest.Test(t, func(t *testing.T) {
			f := newFakeWA()
			a := &App{wa: f, opts: a.opts}
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			f.connected = true
			followWithLimit(t, a, func(_ *testSyncSignals, done <-chan error) {
				s := a.sessionState
				time.Sleep(5*time.Minute - time.Second - time.Nanosecond)
				s.mu.Lock() // The loop will have the timer's value but no verdict.
				time.Sleep(time.Nanosecond)
				go f.emit(&events.Connected{})
				for range 200 {
					runtime.Gosched()
				}
				s.mu.Unlock()
				time.Sleep(time.Hour)
				s.mu.Lock()
				confirmed, offline := s.confirmed, !s.offlineSince.IsZero()
				s.mu.Unlock()
				if !confirmed || offline {
					t.Errorf("confirmed = %v, offline = %v after a good login", confirmed, offline)
				}
				if len(done) == 0 {
					kept++
				}
			})
		})
	}
	if kept == 0 {
		t.Error("sync always stopped, also when the login came first")
	}
}

func TestMaxReconnectLogoutWins(t *testing.T) {
	a := newTestApp(t)
	// Exercise both orders of select.
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			f := newFakeWA()
			a := &App{wa: f, opts: a.opts}
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			f.connected = true
			f.emit(&events.ConnectFailure{Reason: events.ConnectFailureGeneric})
			time.Sleep(5 * time.Minute)
			signals := newTestSyncSignals()
			signals.loggedOut <- struct{}{}
			if _, err := a.runSyncFollow(t.Context(), 5*time.Minute, SyncPresenceModeNormal, &signals.stored, &signals.lastEvent, signals.disconnected, signals.loggedOut, signals.stale); err != nil {
				t.Fatalf("a logout ended with %v", err)
			}
		})
	}
}

func TestRefusedLoginEventSaysWhenSyncStops(t *testing.T) {
	a, f := newFakeSyncApp(t)
	raw := captureStderr(t, func() {
		a.opts.Events = out.NewEventWriter(os.Stderr, true)
		synctest.Test(t, func(t *testing.T) {
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			f.connected = true
			f.emit(&events.Connected{})
			followWithLimit(t, a, func(*testSyncSignals, <-chan error) {
				f.emit(&events.TemporaryBan{Expire: time.Hour})
			})
		})
	})
	data, _ := findEventByName(t, raw, "login_refused")["data"].(map[string]any)
	if data["retry_in"] != "1h0m0s" || data["stops_in"] != "5m0s" {
		t.Errorf("login_refused = %v", data)
	}
}
