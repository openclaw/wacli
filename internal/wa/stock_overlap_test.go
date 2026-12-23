package wa_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waSyncdSnapshotRecovery"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type snapshotFailures chan struct{}

func (f snapshotFailures) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("chat_state_store_failed")) {
		f <- struct{}{}
	}
	return len(p), nil
}

func TestArchiveStockConcurrentCompletions(t *testing.T) {
	for _, first := range []string{"phone", "fetch"} {
		for _, persistent := range []bool{false, true} {
			t.Run(first+" first/"+map[bool]string{true: "persistent", false: "transient"}[persistent], func(t *testing.T) {
				testArchiveStockOverlap(t, first, persistent)
			})
		}
	}
}

// Stop the two stock dispatch loops between their typed events and their
// completions. Neither completion may erase the other's failed mutation.
func testArchiveStockOverlap(t *testing.T, first string, persistent bool) {
	s := newReplayServer(t)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	failures := make(snapshotFailures, 16)
	seed, sdk, omitted := seedArchiveTransport(t, ctx, s, dir, out.NewEventWriter(failures, true))
	key := []byte{1, 2, 3}
	raw, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER fail_phone_pin BEFORE UPDATE OF pinned ON chats WHEN NEW.pinned=1
        BEGIN SELECT RAISE(FAIL, 'synthetic pin failure'); END`); err != nil {
		t.Fatal(err)
	}
	attempt := s.offer(dir, 0, false)
	if err := seed.Connect(ctx, false, nil); err != nil {
		t.Fatal(err)
	}
	arch, pin := make(chan struct{}), make(chan struct{})
	continueFetch, continueRecovery := make(chan struct{}), make(chan struct{})
	wait := func(c chan struct{}) {
		select {
		case <-c:
		case <-ctx.Done():
			t.Error("dispatch deadline")
		}
	}
	sdk.AddEventHandler(func(evt any) {
		switch e := evt.(type) {
		case *events.Archive:
			t.Logf("fetch Archive FromFullSync=%v", e.FromFullSync)
			close(arch)
			wait(continueFetch)
		case *events.Pin:
			t.Logf("phone Pin FromFullSync=%v", e.FromFullSync)
			close(pin)
			wait(continueRecovery)
		case *events.AppStateSyncComplete:
			if e.Name == appstate.WAPatchRegularLow {
				t.Logf("completion v%d Recovery=%v", e.Version, e.Recovery)
			}
		}
	})
	fetchDone, recoveryDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(fetchDone)
		sdk.DangerousInternals().HandleAppStateSyncKeyShare(ctx, &waE2E.AppStateSyncKeyShare{})
	}()
	wait(arch)
	idx, err := json.Marshal([]string{appstate.IndexPin, omitted.String()})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := proto.Marshal(&waSyncdSnapshotRecovery.SyncdSnapshotRecovery{
		CollectionName: proto.String(string(appstate.WAPatchRegularLow)), Version: &waSyncdSnapshotRecovery.SyncdVersion{Version: proto.Uint64(2)}, CollectionLthash: make([]byte, 128),
		MutationRecords: []*waSyncdSnapshotRecovery.SyncdPlainTextRecord{{KeyID: key, Mac: bytes.Repeat([]byte{7}, 32), Value: &waSyncAction.SyncActionData{Index: idx, Version: proto.Int32(3), Value: &waSyncAction.SyncActionValue{Timestamp: proto.Int64(1700000000111), PinAction: &waSyncAction.PinAction{Pinned: proto.Bool(true)}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	response := []*waE2E.PeerDataOperationRequestResponseMessage_PeerDataOperationResult{{SyncdSnapshotFatalRecoveryResponse: &waE2E.PeerDataOperationRequestResponseMessage_PeerDataOperationResult_SyncDSnapshotFatalRecoveryResponse{CollectionSnapshot: snapshot}}}
	go func() {
		defer close(recoveryDone)
		sdk.DangerousInternals().HandleAppStateRecovery(ctx, "synthetic", response)
	}()
	wait(pin)
	if first == "fetch" {
		close(continueFetch)
		wait(fetchDone)
	} else {
		close(continueRecovery)
		wait(recoveryDone)
	}
	for range 2 {
		wait(failures)
	}
	var marker int
	if err := raw.QueryRow("SELECT count(*) FROM chat_archive_snapshot_pending").Scan(&marker); err != nil || marker != 1 {
		t.Fatalf("missing write-ahead marker: count=%d err=%v", marker, err)
	}
	if !persistent {
		if _, err := raw.Exec("DROP TRIGGER fail_phone_pin"); err != nil {
			t.Fatal(err)
		}
	}
	if first == "fetch" {
		close(continueRecovery)
		wait(recoveryDone)
	} else {
		close(continueFetch)
		wait(fetchDone)
	}
	version, _, err := sdk.Store.AppState.GetAppStateVersion(ctx, string(appstate.WAPatchRegularLow))
	if err != nil || version != 2 {
		t.Fatalf("version=%d err=%v", version, err)
	}
	seed.Close()
	attempt.check(t, 0)
	var pending, storedPin, setting, boundary int
	if err := raw.QueryRow("SELECT (SELECT count(*) FROM chat_archive_snapshot_pending),pinned,(SELECT count(*) FROM chat_archive_setting),archive_snapshot_ms FROM chats WHERE jid=?", omitted.String()).Scan(&pending, &storedPin, &setting, &boundary); err != nil {
		t.Fatal(err)
	}
	t.Logf("cursor=%d pin=%d pending=%d setting rows=%d fallback present=%v", version, storedPin, pending, setting, boundary > 0)
	if persistent {
		if storedPin != 0 || pending != 1 || setting != 0 || boundary != 0 {
			t.Fatal("failed pin allowed snapshot settlement")
		}
	} else if storedPin != 1 || pending != 0 || setting != 1 || boundary <= 0 {
		t.Fatal("pin and settlement did not recover")
	}
	next, restarted := s.client(t, dir)
	if persistent {
		if _, err := raw.Exec("DROP TRIGGER fail_phone_pin"); err != nil {
			t.Fatal(err)
		}
		// The cursor survived the restart. A repeated answer at v2 does
		// not dispatch any mutation or completion with stock whatsmeow.
		restarted.AddEventHandler(func(evt any) {
			switch evt.(type) {
			case *events.Pin, *events.AppStateSyncComplete:
				t.Error("SDK unexpectedly dispatched the equal-version answer")
			}
		})
		restarted.DangerousInternals().HandleAppStateRecovery(ctx, "same-version", response)
	}
	if required, err := next.DB().ChatArchiveRecoveryRequired(); err != nil || required != persistent {
		t.Fatalf("after restart pending=%v err=%v", required, err)
	}
}
