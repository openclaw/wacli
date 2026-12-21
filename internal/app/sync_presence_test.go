package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestSyncPresenceOnConnect(t *testing.T) {
	for _, tc := range []struct {
		name          string
		connectEvents []any
		want          []types.Presence
	}{
		{"connected", nil, []types.Presence{types.PresenceAvailable, types.PresenceAvailable, types.PresenceUnavailable}},
		// The SDK needs a push name, so announce availability again once it arrives.
		{"push name", []any{&events.PushNameSetting{}}, []types.Presence{types.PresenceAvailable, types.PresenceAvailable, types.PresenceAvailable, types.PresenceUnavailable}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t)
			f := newFakeWA()
			f.connectEvents = tc.connectEvents
			a.wa = f
			raw := captureSyncOnce(t, a, SyncOptions{}, false)
			if !strings.Contains(raw, "\nConnected.\n") {
				t.Fatalf("missing connected line in stderr:\n%s", raw)
			}
			assertPresenceCalls(t, f, tc.want...)
		})
	}
}

func TestSyncQuietPresenceModeSkipsAvailablePresence(t *testing.T) {
	tests := []struct {
		name          string
		connectEvents []any
	}{
		{name: "connected only"},
		{name: "push name", connectEvents: []any{&events.PushNameSetting{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newTestApp(t)
			f := newFakeWA()
			f.connectEvents = tt.connectEvents
			a.wa = f

			captureSyncOnce(t, a, SyncOptions{PresenceMode: SyncPresenceModeQuiet}, false)
			assertPresenceCalls(t, f, types.PresenceUnavailable)
		})
	}
}

func TestSyncQuietPresenceModeSkipsAvailablePresenceAfterReconnect(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	reconnected := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				f.mu.Lock()
				connectCalls := f.connectCalls
				f.mu.Unlock()
				if connectCalls >= 2 {
					close(reconnected)
					cancel()
					return
				}
			}
		}
	}()

	captureStderr(t, func() {
		_, err := a.Sync(ctx, SyncOptions{
			Mode:         SyncModeFollow,
			AllowQR:      false,
			MaxReconnect: time.Second,
			PresenceMode: SyncPresenceModeQuiet,
			AfterConnect: func(context.Context) error {
				f.emit(&events.StreamReplaced{})
				return nil
			},
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Sync: %v", err)
		}
	})

	select {
	case <-reconnected:
	default:
		t.Fatal("expected StreamReplaced to trigger reconnect")
	}
	assertPresenceCalls(t, f, types.PresenceUnavailable)
}

func TestSyncPresenceFailureWarnsAndContinues(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	f.sendPresenceErr = errors.New("presence offline")
	a.wa = f

	raw := captureSyncOnce(t, a, SyncOptions{}, true)
	waitForPresenceCalls(t, f, 3)

	if !strings.Contains(raw, "send_presence_failed") {
		t.Fatalf("missing send_presence_failed warning event in stderr:\n%s", raw)
	}
	if !strings.Contains(raw, "presence offline") {
		t.Fatalf("missing original error text in warning event in stderr:\n%s", raw)
	}
}

func assertPresenceCalls(t *testing.T, f *fakeWA, want ...types.Presence) {
	t.Helper()
	waitForPresenceCalls(t, f, len(want))

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.presenceCalls) != len(want) {
		t.Fatalf("got %d presence calls, want %d", len(f.presenceCalls), len(want))
	}
	for i, got := range f.presenceCalls {
		if got != want[i] {
			t.Fatalf("presence call %d = %v, want %v", i, got, want[i])
		}
	}
}

func waitForPresenceCalls(t *testing.T, f *fakeWA, want int) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := len(f.presenceCalls)
		f.mu.Unlock()
		if n >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	n := len(f.presenceCalls)
	f.mu.Unlock()
	if n != want {
		t.Fatalf("timed out waiting for presence calls: got %d, want %d", n, want)
	}
}

func TestSyncSendsUnavailableOnErrorExit(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f

	captureStderr(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, err := a.Sync(ctx, SyncOptions{
			Mode:         SyncModeOnce,
			AllowQR:      false,
			IdleExit:     time.Millisecond,
			WarnNoLimits: false,
			AfterConnect: func(context.Context) error {
				return errors.New("simulated after-connect failure")
			},
		})
		if err == nil {
			t.Fatalf("expected error from AfterConnect")
		}
	})

	assertPresenceCalls(t, f, types.PresenceAvailable, types.PresenceAvailable, types.PresenceUnavailable)
}
