package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"go.mau.fi/whatsmeow/types/events"
)

type testSyncSignals struct {
	stored, lastEvent       atomic.Int64
	disconnected, loggedOut chan struct{}
	stale                   chan staleReconnectRequest
}

func newTestSyncSignals() *testSyncSignals {
	return &testSyncSignals{
		disconnected: make(chan struct{}, 1),
		loggedOut:    make(chan struct{}, 1),
		stale:        make(chan staleReconnectRequest, 1),
	}
}

func attachTestSyncHandler(t *testing.T, a *App, opts SyncOptions) *testSyncSignals {
	t.Helper()
	signals := newTestSyncSignals()
	id, _ := a.addSyncEventHandler(t.Context(), opts, &signals.stored, &signals.lastEvent,
		signals.disconnected, signals.loggedOut, signals.stale,
		func(string, string) {}, nil, nil, &syncPresence{}, nil)
	t.Cleanup(func() { a.wa.RemoveEventHandler(id) })
	return signals
}

func findEventByName(t *testing.T, raw, name string) map[string]any {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var evt map[string]any
		if err := json.Unmarshal([]byte(line), &evt); err != nil {
			t.Fatalf("event line is not valid JSON %q: %v\nfull output:\n%s", line, err, raw)
		}
		if evt["event"] == name {
			return evt
		}
	}
	t.Fatalf("no %q event in:\n%s", name, raw)
	return nil
}

func TestSyncEventHandlerEmitsLoggedOutAndSignals(t *testing.T) {
	cases := []struct {
		name           string
		event          *events.LoggedOut
		wantOnConnect  bool
		wantReasonCode float64
	}{
		{"forced_logout", &events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut}, true, 401},
		{"stream_error", &events.LoggedOut{OnConnect: false}, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t)
			f := newFakeWA()
			a.wa = f
			var eventsOut bytes.Buffer
			a.opts.Events = out.NewEventWriter(&eventsOut, true)

			signals := attachTestSyncHandler(t, a, SyncOptions{Mode: SyncModeFollow})

			f.emit(tc.event)

			select {
			case <-signals.loggedOut:
			default:
				t.Fatal("LoggedOut event did not signal the loggedOut channel")
			}

			evt := findEventByName(t, eventsOut.String(), "logged_out")
			data, ok := evt["data"].(map[string]any)
			if !ok {
				t.Fatalf("logged_out event has no data object: %#v", evt)
			}
			if data["on_connect"] != tc.wantOnConnect {
				t.Fatalf("logged_out on_connect = %v, want %v", data["on_connect"], tc.wantOnConnect)
			}
			if code, _ := data["reason_code"].(float64); code != tc.wantReasonCode {
				t.Fatalf("logged_out reason_code = %v, want %v", data["reason_code"], tc.wantReasonCode)
			}
			if s, _ := data["reason"].(string); s == "" {
				t.Fatal("logged_out reason string is empty")
			}
			recovery, _ := data["recovery"].(string)
			if !strings.Contains(recovery, "wacli auth logout") || !strings.Contains(recovery, "wacli auth --phone") {
				t.Fatalf("logged_out recovery hint must name the `wacli auth logout` + `wacli auth --phone` sequence, got %q", recovery)
			}
		})
	}
}

// Forced logout can leave the local device record behind. The recovery
// hint needs to include the logout step before pairing again.
func TestSyncLoggedOutHumanOutputIncludesRecoveryHint(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f

	var human bytes.Buffer
	st := newSyncStatus(&human)
	a.statusMu.Lock()
	a.status = st
	a.statusMu.Unlock()

	attachTestSyncHandler(t, a, SyncOptions{Mode: SyncModeFollow})

	f.emit(&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut})

	got := human.String()
	if !strings.Contains(got, "Logged out of WhatsApp") {
		t.Fatalf("human output missing logout notice:\n%s", got)
	}
	if !strings.Contains(got, "wacli auth logout") || !strings.Contains(got, "wacli auth --phone") {
		t.Fatalf("human output must name the `wacli auth logout` + `wacli auth --phone` recovery sequence:\n%s", got)
	}
}

func TestSyncLogoutStopsReconnect(t *testing.T) {
	for _, mode := range []SyncMode{SyncModeFollow, SyncModeOnce} {
		t.Run(string(mode), func(t *testing.T) {
			t.Run("logout", func(t *testing.T) { checkSyncLogout(t, mode, "logout") })
			t.Run("during reconnect", func(t *testing.T) { checkSyncLogout(t, mode, "during") })
			// Exercise both orders of select when multiple channels are ready.
			t.Run("queued disconnect", func(t *testing.T) {
				for range 50 {
					checkSyncLogout(t, mode, "disconnect")
				}
			})
			if mode == SyncModeFollow {
				t.Run("queued stale reconnect", func(t *testing.T) {
					for range 50 {
						checkSyncLogout(t, mode, "stale")
					}
				})
			}
		})
	}
}

func checkSyncLogout(t *testing.T, mode SyncMode, scenario string) {
	t.Helper()
	f := newFakeWA()
	a := &App{wa: f}
	signals := newTestSyncSignals()
	signals.lastEvent.Store(nowUTC().UnixNano())
	signals.stored.Store(7)
	switch scenario {
	case "during":
		f.connectDelay = time.Hour
		f.connectStarted = make(chan struct{}, 1)
		signals.disconnected <- struct{}{}
	case "disconnect":
		signals.disconnected <- struct{}{}
	case "stale":
		signals.stale <- staleReconnectRequest{lastSuccess: nowUTC(), threshold: time.Minute, idle: time.Minute, source: "test"}
	}
	if scenario != "during" {
		signals.loggedOut <- struct{}{}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	var result SyncResult
	var err error
	go func() {
		defer close(done)
		if mode == SyncModeFollow {
			var epoch atomic.Int64
			result, err = a.runSyncFollow(ctx, time.Hour, SyncPresenceModeNormal, &signals.stored, &epoch, signals.disconnected, signals.loggedOut, signals.stale)
		} else {
			result, err = a.runSyncUntilIdle(ctx, time.Hour, time.Hour, SyncPresenceModeNormal, &signals.stored, &signals.lastEvent, signals.disconnected, signals.loggedOut)
		}
	}()
	wantCalls := 0
	if scenario == "during" {
		select {
		case <-f.connectStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("reconnect did not start")
		}
		signals.loggedOut <- struct{}{}
		wantCalls = 1
	}
	select {
	case <-done:
		if err != nil || result.MessagesStored != 7 {
			t.Fatalf("logout result = %+v, err = %v", result, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("logout did not stop sync")
	}
	f.mu.Lock()
	calls := f.connectCalls
	f.mu.Unlock()
	if calls != wantCalls {
		t.Fatalf("connect calls = %d, want %d", calls, wantCalls)
	}
}

func TestSyncFollowStopsWhenLoggedOut(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f

	done := make(chan error, 1)
	go func() {
		_, err := a.Sync(context.Background(), SyncOptions{
			Mode: SyncModeFollow,
			AfterConnect: func(context.Context) error {
				f.emit(&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut})
				return nil
			},
		})
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Sync --follow returned error on logout: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Sync --follow did not stop after logout")
	}

	f.mu.Lock()
	calls := f.connectCalls
	f.mu.Unlock()
	if calls != 1 {
		t.Fatalf("connectCalls = %d after logout, want 1 (initial connect, no reconnect)", calls)
	}
}

func TestRunSyncFollowCancellationRemainsSuccessful(t *testing.T) {
	a := newTestApp(t)
	var messagesStored, connectionEpoch atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := a.runSyncFollow(
		ctx,
		time.Second,
		SyncPresenceModeNormal,
		&messagesStored,
		&connectionEpoch,
		make(chan struct{}, 1),
		make(chan struct{}, 1),
		make(chan staleReconnectRequest, 1),
	)
	if err != nil {
		t.Fatalf("operator cancellation returned error: %v", err)
	}
}
