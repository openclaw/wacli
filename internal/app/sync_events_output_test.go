package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"go.mau.fi/whatsmeow/types"
)

func captureSyncOnce(t *testing.T, a *App, opts SyncOptions, events bool) string {
	t.Helper()
	return captureStderr(t, func() {
		if events {
			a.opts.Events = out.NewEventWriter(os.Stderr, true)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		opts.Mode = SyncModeOnce
		if opts.IdleExit == 0 {
			opts.IdleExit = time.Millisecond
		}
		if _, err := a.Sync(ctx, opts); err != nil {
			t.Fatalf("Sync: %v", err)
		}
	})
}

func syncProgressApp(t *testing.T, count int) *App {
	t.Helper()
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	chat := types.JID{User: "123", Server: types.DefaultUserServer}
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	ids := make([]string, count)
	for i := range ids {
		ids[i] = "m" + string(rune('a'+i))
	}
	f.connectEvents = []any{historySyncWithTextMessages(chat, base, ids...)}
	return a
}

func simulateTerminal(t *testing.T) {
	t.Helper()
	oldTerminal := syncStatusTerminal
	syncStatusTerminal = func() bool { return true }
	t.Cleanup(func() { syncStatusTerminal = oldTerminal })
}

func TestSyncEventsOutputStaysNDJSONDuringProgress(t *testing.T) {
	raw := captureSyncOnce(t, syncProgressApp(t, 25), SyncOptions{IdleExit: 50 * time.Millisecond}, true)
	if strings.Contains(raw, "Synced ") || strings.Contains(raw, "Processing history sync") {
		t.Fatalf("human progress leaked into --events stderr:\n%s", raw)
	}

	var sawProgress bool
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var evt map[string]any
		if err := json.Unmarshal([]byte(line), &evt); err != nil {
			t.Fatalf("stderr line is not valid JSON %q: %v\nfull stderr:\n%s", line, err, raw)
		}
		if evt["event"] == "progress" {
			data, ok := evt["data"].(map[string]any)
			if !ok || data["messages_synced"] != float64(25) {
				t.Fatalf("unexpected progress event: %#v", evt)
			}
			sawProgress = true
		}
	}
	if !sawProgress {
		t.Fatalf("expected progress event in:\n%s", raw)
	}
}

func TestSyncTTYProgressUsesSingleStatusLine(t *testing.T) {
	simulateTerminal(t)
	raw := captureSyncOnce(t, syncProgressApp(t, 30), SyncOptions{}, false)
	if strings.Contains(raw, "\nProcessing history sync") || strings.Contains(raw, "\nSynced 25 messages") {
		t.Fatalf("TTY progress should update one status line, got:\n%q", raw)
	}
	if !strings.Contains(raw, "\rConnected. Waiting for history sync...") {
		t.Fatalf("missing connected status in:\n%q", raw)
	}
	if !strings.Contains(raw, "\rSyncing history: 1 conversations, 25 messages stored") {
		t.Fatalf("missing history progress status in:\n%q", raw)
	}
	if !strings.Contains(raw, "\rSyncing history: 1 conversations, 30 messages stored") {
		t.Fatalf("missing final history status in:\n%q", raw)
	}
}

func TestSyncTTYWarningBreaksThroughStatusLine(t *testing.T) {
	simulateTerminal(t)
	a := newTestApp(t)
	f := newFakeWA()
	f.appStateFetchErr = errors.New("not connected")
	a.wa = f

	raw := captureSyncOnce(t, a, SyncOptions{}, false)
	if !strings.Contains(raw, "warning: failed to sync WhatsApp app state regular_high: not connected\n") {
		t.Fatalf("missing regular_high warning in:\n%q", raw)
	}
	if !strings.Contains(raw, "warning: failed to sync WhatsApp app state regular_low: not connected\n") {
		t.Fatalf("missing regular_low warning in:\n%q", raw)
	}
	if strings.Contains(raw, "\nConnected.\n") {
		t.Fatalf("connected status should not become a separate noisy line:\n%q", raw)
	}
}

func TestSyncRefreshFailuresWarnAndContinue(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	f.getAllContactsErr = errors.New("contacts offline")
	f.getJoinedGroupsErr = errors.New("groups offline")
	f.getSubscribedNewslettersErr = errors.New("channels offline")
	a.wa = f

	raw := captureSyncOnce(t, a, SyncOptions{
		RefreshContacts: true,
		RefreshGroups:   true,
		RefreshChannels: true,
	}, false)
	for _, want := range []string{
		"warning: failed to refresh contacts: contacts offline\n",
		"warning: failed to refresh groups: groups offline\n",
		"warning: failed to refresh channels: channels offline\n",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing warning %q in:\n%q", want, raw)
		}
	}
}
