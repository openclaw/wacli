package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waSyncdSnapshotRecovery"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type archiveWriteFailures struct {
	count   atomic.Int32
	recover func()
}

func (w *archiveWriteFailures) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("chat_state_store_failed")) && w.count.Add(1) == 1 && w.recover != nil {
		w.recover()
	}
	return len(b), nil
}

// Exercise the pinned recovery decoder, session cursor and dispatch loop.
// Only the phone response and the transport to the registered handlers are synthetic.
func TestArchivePhoneSnapshotSingleWriter(t *testing.T) {
	for _, transient := range []bool{true, false} {
		t.Run(map[bool]string{true: "transient", false: "persistent"}[transient], func(t *testing.T) {
			a, f := newFakeSyncApp(t)
			ctx := t.Context()
			const name = appstate.WAPatchRegularLow
			key := []byte{1, 2, 3}
			device, sdk, _ := newSDKSession(t, f, key, 80)
			sdk.EmitAppStateEventsOnFullSync = true
			sdk.AddEventHandlerWithSuccessStatus(f.emitForAck)
			if err := device.AppState.PutAppStateVersion(ctx, string(name), 80, [128]byte{}); err != nil {
				t.Fatal(err)
			}
			chat := types.NewJID("15550000123", types.DefaultUserServer)
			at := time.Unix(1700000000, 0)
			if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
				t.Fatal(err)
			}
			if err := a.db.SetChatArchived(chat.String(), true); err != nil {
				t.Fatal(err)
			}
			drop := failArchiveWrites(t, a)
			failures := &archiveWriteFailures{}
			if transient {
				failures.recover = drop
			}
			a.opts.Events = out.NewEventWriter(failures, true)
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			var stored, last atomic.Int64
			limits := &syncStorageLimits{}
			handle, _ := a.newSyncEventHandler(ctx, SyncOptions{}, &stored, &last, nil, nil, nil, nil, nil, limits, nil, nil)
			defer a.ingestion.attach(&eventPolicy{handle: handle})()
			a.requestBackgroundAppStateRecovery(ctx, name, 0)
			index, err := json.Marshal([]string{appstate.IndexArchive, chat.String()})
			if err != nil {
				t.Fatal(err)
			}
			answer := func(version uint64) {
				t.Helper()
				raw, err := proto.Marshal(&waSyncdSnapshotRecovery.SyncdSnapshotRecovery{
					CollectionName: proto.String(string(name)), Version: &waSyncdSnapshotRecovery.SyncdVersion{Version: proto.Uint64(version)}, CollectionLthash: make([]byte, 128),
					MutationRecords: []*waSyncdSnapshotRecovery.SyncdPlainTextRecord{{KeyID: key, Mac: bytes.Repeat([]byte{7}, 32), Value: &waSyncAction.SyncActionData{
						Index: index, Version: proto.Int32(3), Value: &waSyncAction.SyncActionValue{Timestamp: proto.Int64(at.UnixMilli()), ArchiveChatAction: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}},
					}}},
				})
				if err != nil {
					t.Fatal(err)
				}
				sdk.DangerousInternals().HandleAppStateRecovery(ctx, "synthetic", []*waE2E.PeerDataOperationRequestResponseMessage_PeerDataOperationResult{{SyncdSnapshotFatalRecoveryResponse: &waE2E.PeerDataOperationRequestResponseMessage_PeerDataOperationResult_SyncDSnapshotFatalRecoveryResponse{CollectionSnapshot: raw}}})
				if err := a.appStatePersist.waitIdle(ctx); err != nil {
					t.Fatal(err)
				}
			}
			answer(80)
			if failures.count.Load() != 0 {
				t.Fatal("equal-version answer reached persistence")
			}
			answer(81)
			version, _, err := device.AppState.GetAppStateVersion(ctx, string(name))
			if err != nil || version != 81 {
				t.Fatalf("session version=%d err=%v", version, err)
			}
			wantFailures := int32(2)
			if transient {
				wantFailures = 1
			}
			if got := failures.count.Load(); got != wantFailures {
				t.Errorf("failed writes=%d, want %d", got, wantFailures)
			}
			if count, _ := countRecoveryIntents(t, a, string(name)); count != 0 {
				t.Errorf("snapshot left %d live replay intents", count)
			}
			if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived == transient {
				t.Errorf("archived=%v err=%v", got.Archived, err)
			}
			if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || required == transient {
				t.Errorf("recovery required=%v err=%v", required, err)
			}
			if limits.canRecordFreshness() != transient {
				t.Error("sync freshness did not reflect the final write result")
			}
		})
	}
}

func TestArchiveStartupPromotedSnapshot(t *testing.T) {
	for _, scenario := range []string{"complete", "incomplete", "failed write"} {
		t.Run(scenario, func(t *testing.T) {
			a := newTestApp(t)
			f := &appStateContextWA{fakeWA: newFakeWA()}
			a.wa = f
			chat := types.NewJID("15550000124", types.DefaultUserServer)
			at := time.Unix(1700000000, 0)
			if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
				t.Fatal(err)
			}
			if err := a.db.SetChatArchived(chat.String(), true); err != nil {
				t.Fatal(err)
			}
			if scenario == "failed write" {
				failArchiveWrites(t, a)
			}
			f.requestAppStateRecovery = func(context.Context, string) (types.MessageID, error) { return "waiting", nil }
			f.fetchEvents = func(_ context.Context, name string, full, only bool) ([]any, error) {
				if name != string(appstate.WAPatchRegularLow) {
					return nil, nil
				}
				if full || only {
					t.Error("expected the ordinary incremental startup fetch")
				}
				batch := []any{&events.Archive{JID: chat, Timestamp: at, FromFullSync: true, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}}}
				if scenario != "incomplete" {
					batch = append(batch, &events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
				}
				return batch, nil
			}
			f.fetchAppState = func(ctx context.Context, name string, full, only bool) error {
				batch, err := f.fetchEvents(ctx, name, full, only)
				for _, e := range batch {
					f.emit(e)
				}
				return err
			}
			a.syncAppStateDeltas(t.Context(), &sync.Map{})
			if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || required != (scenario != "complete") {
				t.Errorf("recovery required=%v err=%v", required, err)
			}
			if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived != (scenario == "failed write") {
				t.Errorf("archived=%v err=%v", got.Archived, err)
			}
		})
	}
}

func TestArchiveOmittedChatAcceptsLaterPhoneUnarchive(t *testing.T) {
	a, f := newFakeSyncApp(t)
	chat := types.NewJID("15550000125", types.DefaultUserServer)
	at := time.Unix(1700000000, 0)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetChatArchived(chat.String(), true); err != nil {
		t.Fatal(err)
	}
	a.requestBackgroundAppStateRecovery(t.Context(), appstate.WAPatchRegularLow, 0)
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9, Recovery: true})
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || required {
		t.Fatal("omitted chat never settled", err)
	}
	a.handleAppStatePersistenceEvent(t.Context(), &events.Archive{JID: chat, Timestamp: at.Add(time.Second), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}}, nil)
	if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived {
		t.Fatalf("local snapshot time suppressed the phone unarchive: archived=%v err=%v", got.Archived, err)
	}
}

func TestArchiveOverlappingRequestsShareOnlySnapshotWrites(t *testing.T) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	remove, err := a.AddChatStatePersistenceHandler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	if err := a.attachStandalone(ctx); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("15550000127", types.DefaultUserServer)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Now()); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TABLE pin_writes (pinned INTEGER);
    CREATE TRIGGER record_pin AFTER UPDATE OF pinned ON chats
    BEGIN INSERT INTO pin_writes VALUES(NEW.pinned); END;`); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		var writes string
		if err := raw.QueryRow("SELECT COALESCE(group_concat(pinned), '') FROM pin_writes").Scan(&writes); err != nil || writes != want {
			t.Fatalf("pin writes=%q want=%q err=%v", writes, want, err)
		}
	}
	a.requestBackgroundAppStateRecovery(ctx, appstate.WAPatchRegularLow, 0)
	// A live delta while the phone is asleep must run immediately and never
	// be replayed by the later snapshot.
	f.emit(&events.Pin{JID: chat, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	check("1")
	f.onAppStateRecovery = func(string) {
		f.emit(&events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}})
		check("1")
		f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 81, Recovery: true})
	}
	generation, err := a.db.MarkAppStateRecoveryGeneration(string(appstate.WAPatchRegularLow))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.recoverMismatchingAppState(ctx, appstate.WAPatchRegularLow, generation, &appStatePersistenceTracker{}, nil); err != nil {
		t.Fatal(err)
	}
	a.appStateRecoveryWorkers.Wait()
	check("1,0")
	if count, _ := countRecoveryIntents(t, a, string(appstate.WAPatchRegularLow)); count != 0 {
		t.Fatalf("replay intents=%d", count)
	}
}

func TestArchiveGlobalSnapshotBeforeStartup(t *testing.T) {
	a, f := newFakeSyncApp(t)
	chat := types.NewJID("15550000128", types.DefaultUserServer)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetChatArchived(chat.String(), true); err != nil {
		t.Fatal(err)
	}
	// The SDK can finish its own full sync during connect, before the app
	// requests any recovery. Its completion must cover only those writes.
	f.connectEvents = []any{
		&events.UnarchiveChatsSetting{FromFullSync: true, Timestamp: time.Unix(1700000000, 0), Action: &waSyncAction.UnarchiveChatsSetting{UnarchiveChats: proto.Bool(true)}},
		&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 81},
	}
	if _, err := a.Sync(t.Context(), SyncOptions{Mode: SyncModeOnce, IdleExit: time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if rows, boundary := archiveSettlementState(t, a, chat.String()); rows != 1 || boundary <= 0 {
		t.Fatalf("setting rows=%d boundary=%d", rows, boundary)
	}
}

func TestArchiveFailedPinKeepsPhoneRecoveryAcrossRestart(t *testing.T) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	chat := types.NewJID("15550000129", types.DefaultUserServer)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Now()); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER reject_pin BEFORE UPDATE OF pinned ON chats
    BEGIN SELECT RAISE(FAIL, 'pin write failed'); END`); err != nil {
		t.Fatal(err)
	}
	a.requestBackgroundAppStateRecovery(ctx, appstate.WAPatchRegularLow, 0)
	setting := &events.UnarchiveChatsSetting{FromFullSync: true, Timestamp: time.Unix(1700000000, 0), Action: &waSyncAction.UnarchiveChatsSetting{UnarchiveChats: proto.Bool(true)}}
	pin := &events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}}
	f.emit(setting)
	f.emit(pin)
	if rows, _ := archiveSettlementState(t, a, chat.String()); rows != 0 {
		t.Fatal("an incomplete phone batch was stored")
	}
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 81, Recovery: true})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, _ := archiveSettlementState(t, a, chat.String()); rows != 1 {
		t.Fatal("missing the real setting before the failed pin")
	}
	a.Close()
	if _, err := raw.Exec("DROP TRIGGER reject_pin"); err != nil {
		t.Fatal(err)
	}
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	client := newFakeWA()
	next.wa = client
	next.syncAppStateDeltas(ctx, &sync.Map{})
	if fullSyncFetches(client, appstate.WAPatchRegularLow) != 0 || !slices.Equal(recoveredCollections(client), []string{string(appstate.WAPatchRegularLow)}) {
		t.Fatalf("expected only phone recovery, got fetches=%v requests=%v", client.appStateFetches, recoveredCollections(client))
	}
	// An accepted, newer snapshot that omits the failed pin is insufficient.
	client.emit(setting)
	client.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 82, Recovery: true})
	if err := next.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if required, err := next.db.ChatArchiveRecoveryRequired(); err != nil || !required {
		t.Fatal("omitted pin incorrectly settled recovery", err)
	}
	client.emit(setting)
	client.emit(pin)
	client.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 83, Recovery: true})
	if err := next.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if required, err := next.db.ChatArchiveRecoveryRequired(); err != nil || required {
		t.Fatal("successful batch left recovery pending", err)
	}
	if got, err := next.db.GetChat(chat.String()); err != nil || !got.Pinned {
		t.Fatal("pin never reached the store", err)
	}
}

// The phone cursor can advance before the SDK obtains its fetch lock, or
// before the phone snapshot's typed events reach their completion.
func TestArchiveStartupCursorOrdersNewerUnpin(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(map[bool]string{false: "before cursor read", true: "after delta write"}[late], func(t *testing.T) {
			a := newTestApp(t)
			f := &appStateContextWA{fakeWA: newFakeWA()}
			a.wa = f
			ctx := t.Context()
			const name = appstate.WAPatchRegularLow
			device, _, _ := newSDKSession(t, f.fakeWA, []byte{1, 2, 3}, 80)
			chat := types.NewJID("15550000130", types.DefaultUserServer)
			if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Now()); err != nil {
				t.Fatal(err)
			}
			raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if _, err := raw.Exec(`CREATE TABLE pin_writes(pinned INTEGER);
                CREATE TRIGGER record_pin AFTER UPDATE OF pinned ON chats
                BEGIN INSERT INTO pin_writes VALUES(NEW.pinned); END;`); err != nil {
				t.Fatal(err)
			}
			f.requestAppStateRecovery = func(context.Context, string) (types.MessageID, error) { return "waiting", nil }
			f.fetchAppState = func(context.Context, string, bool, bool) error { return nil }
			snapshot := func() {
				f.emit(&events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
				f.emit(&events.AppStateSyncComplete{Name: name, Version: 81, Recovery: true})
			}
			f.fetchEvents = func(fetch context.Context, collection string, full, only bool) ([]any, error) {
				if collection != string(name) || full || only {
					t.Fatalf("unexpected fetch %s full=%v only=%v", collection, full, only)
				}
				if err := device.AppState.PutAppStateVersion(ctx, collection, 81, [128]byte{}); err != nil {
					t.Fatal(err)
				}
				if !late {
					snapshot()
				}
				v, _, err := device.AppState.GetAppStateVersion(fetch, collection)
				if err != nil || v != 81 {
					t.Fatalf("cursor=%d err=%v", v, err)
				}
				if err := device.AppState.PutAppStateVersion(fetch, collection, 82, [128]byte{}); err != nil {
					t.Fatal(err)
				}
				return []any{&events.Pin{JID: chat, Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}}}, nil
			}
			if err := a.syncAppStateDeltas(ctx, &sync.Map{}); err != nil {
				t.Fatal(err)
			}
			if late {
				snapshot()
			}
			if err := a.appStatePersist.waitIdle(ctx); err != nil {
				t.Fatal(err)
			}
			want := "1,0"
			if late {
				want = "0"
			}
			var got string
			if err := raw.QueryRow("SELECT group_concat(pinned) FROM pin_writes").Scan(&got); err != nil || got != want {
				t.Fatalf("pin write order=%q want %q err=%v", got, want, err)
			}
		})
	}
}

func TestArchiveSnapshotRetryAfterFailure(t *testing.T) {
	for _, scenario := range []string{"later event", "shutdown", "newer unpin", "local unpin", "archive unpins", "newer pin after failed archive", "delayed unversioned unpin"} {
		t.Run(scenario, func(t *testing.T) {
			a, f := newFakeSyncApp(t)
			ctx := t.Context()
			chat := types.NewJID("15550000131", types.DefaultUserServer)
			if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Now()); err != nil {
				t.Fatal(err)
			}
			raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			remove, err := a.AddChatStatePersistenceHandler(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer remove()
			// An unversioned live write must not inherit this older cursor.
			if err := a.persistAppStateEvent(ctx, &events.Pin{JID: chat, Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}}, &appStatePersistenceTracker{version: 8}); err != nil {
				t.Fatal(err)
			}
			field := "pinned"
			var mutation any = &events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}}
			if scenario == "newer pin after failed archive" {
				field = "archived"
				mutation = &events.Archive{JID: chat, FromFullSync: true, Timestamp: time.Unix(1700000000, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}}
			}
			if _, err := raw.Exec("CREATE TRIGGER reject_snapshot BEFORE UPDATE OF " + field + " ON chats WHEN NEW." + field + "=1 BEGIN SELECT RAISE(FAIL,'synthetic failure'); END"); err != nil {
				t.Fatal(err)
			}
			f.emit(mutation)
			f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
			if err := a.appStatePersist.waitIdle(ctx); err != nil {
				t.Fatal(err)
			}
			if rows, boundary := archiveSettlementState(t, a, chat.String()); rows != 0 || boundary != 0 {
				t.Fatal("failed write settled")
			}
			// A delayed public delta does not carry the version of its
			// batch. It cannot discharge the failed pin by dispatch alone.
			if scenario == "delayed unversioned unpin" {
				f.emit(&events.Pin{JID: chat, Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}})
				if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || !required {
					t.Fatal("unversioned delta cleared pending pin", err)
				}
			}
			tracker := &appStatePersistenceTracker{version: 10}
			if scenario == "newer unpin" || scenario == "newer pin after failed archive" || scenario == "delayed unversioned unpin" {
				if err := a.persistAppStateEvent(ctx, &events.Pin{JID: chat, Action: &waSyncAction.PinAction{Pinned: proto.Bool(scenario == "newer pin after failed archive")}}, tracker); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "archive unpins" {
				if err := a.persistAppStateEvent(ctx, &events.Archive{JID: chat, Timestamp: time.Unix(1700000001, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}}, tracker); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "local unpin" {
				if err := a.PinChat(ctx, chat, false); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := raw.Exec("DROP TRIGGER reject_snapshot"); err != nil {
				t.Fatal(err)
			}
			if scenario != "shutdown" {
				f.emit(&events.OfflineSyncCompleted{})
				if err := a.appStatePersist.waitIdle(ctx); err != nil {
					t.Fatal(err)
				}
				if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || required {
					t.Fatalf("event left recovery pending=%v err=%v", required, err)
				}
			}
			a.Close()
			var pending, rows, pinned, archived int
			if err := raw.QueryRow("SELECT (SELECT COUNT(*) FROM chat_archive_snapshot_pending),(SELECT COUNT(*) FROM chat_archive_setting),pinned,archived FROM chats WHERE jid=?", chat.String()).Scan(&pending, &rows, &pinned, &archived); err != nil {
				t.Fatal(err)
			}
			wantPin := scenario != "delayed unversioned unpin" && scenario != "newer unpin" && scenario != "local unpin" && scenario != "archive unpins"
			if pending != 0 || rows != 1 || (pinned == 1) != wantPin || (archived == 1) != (field == "archived" || scenario == "archive unpins") {
				t.Fatalf("pending=%d preference rows=%d pinned=%d archived=%d", pending, rows, pinned, archived)
			}
		})
	}
}

func TestArchiveMixedSnapshotPinCannotHideFailedNewerPin(t *testing.T) {
	for _, scenario := range []string{"older", "ambiguous", "split completion", "split ambiguous", "skew"} {
		known := scenario == "older" || scenario == "split completion" || scenario == "skew"
		t.Run(scenario, func(t *testing.T) {
			a, f := newFakeSyncApp(t)
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			chat := types.NewJID("15550000132", types.DefaultUserServer)
			if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Now()); err != nil {
				t.Fatal(err)
			}
			raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if _, err := raw.Exec(`CREATE TRIGGER fail_pin BEFORE UPDATE OF pinned ON chats
             WHEN NEW.pinned=1 BEGIN SELECT RAISE(FAIL,'pin failure'); END`); err != nil {
				t.Fatal(err)
			}
			pin := func(value bool, sec int64) {
				var at time.Time
				if known {
					if scenario == "skew" && !value {
						sec = 300
					}
					at = time.Unix(sec, 0)
				}
				f.emit(&events.Pin{JID: chat, FromFullSync: true, Timestamp: at, Action: &waSyncAction.PinAction{Pinned: proto.Bool(value)}})
			}
			pin(true, 200)
			if scenario == "split completion" || scenario == "split ambiguous" {
				f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10, Recovery: true})
				if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
					t.Fatal(err)
				}
				pin(false, 100)
				f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
			} else {
				pin(false, 100)
				f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
				f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10, Recovery: true})
			}
			if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if rows, _ := archiveSettlementState(t, a, chat.String()); rows != 0 {
				t.Fatal("unpin hid the failed pin")
			}
			if _, err := raw.Exec("DROP TRIGGER fail_pin"); err != nil {
				t.Fatal(err)
			}
			f.emit(&events.OfflineSyncCompleted{})
			if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			// The later unpin could come from either snapshot. A device
			// timestamp alone cannot prove that it covers the failure.
			if pending, err := a.db.ChatArchiveRecoveryRequired(); err != nil || !pending {
				t.Fatal("ambiguous pin was settled", err)
			}
			if got, err := a.db.GetChat(chat.String()); err != nil || got.Pinned {
				t.Fatal("uncertain retry overwrote the stored unpin", err)
			}
			pin(true, 200)
			f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 11, Recovery: true})
			if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if pending, err := a.db.ChatArchiveRecoveryRequired(); err != nil || pending {
				t.Fatal("exact pin did not cover failure", err)
			}
			if got, err := a.db.GetChat(chat.String()); err != nil || !got.Pinned {
				t.Fatal("replacement pin not stored", err)
			}
		})
	}
}

func TestArchivePartialDispatchDrainsAtCloseWithoutSettlement(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("15550000133", types.DefaultUserServer)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetChatArchived(chat.String(), true); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if got, err := next.db.GetChat(chat.String()); err != nil || !got.Pinned {
		t.Fatal("dropped buffered pin", err)
	}
	if rows, boundary := archiveSettlementState(t, next, chat.String()); rows != 0 || boundary != 0 {
		t.Fatal("incomplete snapshot settled at shutdown")
	}
}

func TestArchiveUnarchiveCannotCoverFailedImplicitUnpin(t *testing.T) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	chat := types.NewJID("15550000134", types.DefaultUserServer)
	if err := a.db.SetChatPinned(chat.String(), true); err != nil {
		t.Fatal(err)
	}
	remove, err := a.AddChatStatePersistenceHandler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER fail_archive BEFORE UPDATE OF archived ON chats WHEN NEW.archived=1 BEGIN SELECT RAISE(FAIL,'failed archive'); END;
    CREATE TRIGGER fail_unpin BEFORE UPDATE OF pinned ON chats WHEN NEW.pinned=0 BEGIN SELECT RAISE(FAIL,'failed unpin'); END`); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(10, 0), FromFullSync: true, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(20, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}})
	if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || !required {
		t.Fatal("unarchive covered an unwritten unpin", err)
	}
	f.emit(&events.Pin{JID: chat, Timestamp: time.Unix(5, 0), Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || !required {
		t.Fatal("older pin covered an unwritten unpin", err)
	}
	if _, err := raw.Exec("DROP TRIGGER fail_unpin"); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Pin{JID: chat, Timestamp: time.Unix(30, 0), Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}})
	if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || required {
		t.Fatal("current pin did not cover the failed unpin", err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || got.Pinned || got.Archived {
		t.Fatal("failed to reconcile pin and archive", err)
	}
}

func TestArchiveShorterReadDoesNotRetireFailedReadThrough(t *testing.T) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	chat, at := seedExplicitReadBoundary(t, a, false)
	raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER fail_more BEFORE UPDATE OF unread_count ON chats WHEN NEW.unread_count=1 BEGIN SELECT RAISE(FAIL,'failed longer read'); END`); err != nil {
		t.Fatal(err)
	}
	read := boundaryReadEvent(chat, at, "handled")
	read.FromFullSync = true
	f.emit(read)
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkChatReadThrough(ctx, chat, "earlier"); err != nil {
		t.Fatal(err)
	}
	if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || !required {
		t.Fatal("shorter read covered the larger failed read", err)
	}
	if _, err := raw.Exec("DROP TRIGGER fail_more"); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.OfflineSyncCompleted{})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || got.UnreadCount != 1 {
		t.Fatalf("unread=%d err=%v", got.UnreadCount, err)
	}
	if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || required {
		t.Fatal("retried read did not settle", err)
	}
}

func TestArchiveSnapshotAdmissionProtectsBeforeCompletion(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("15550000135", types.DefaultUserServer)
	if err := a.db.SetChatArchiveSetting(true, time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	if pending, err := a.db.ChatArchiveRecoveryRequired(); err != nil || pending {
		t.Fatal("expected a settled store", err)
	}
	f.emit(&events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	// Reopen before any completion or shutdown flush. A process that dies
	// here has already consumed the corresponding SDK cursor.
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if required, err := next.db.ChatArchiveRecoveryRequired(); err != nil || !required {
		t.Fatal("buffered pin has no durable marker", err)
	}
	if _, ok := next.archiveWrites.missing[archiveKey{"pin", chat.String()}]; !ok || next.archiveWrites.through == 0 {
		t.Fatal("pending pin lost before completion")
	}
}

func TestArchiveQueuedDeltaBeforeSnapshot(t *testing.T) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	remove, err := a.AddChatStatePersistenceHandler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	chat := types.NewJID("15550000136", types.DefaultUserServer)
	hold := a.appStatePersist.reserve()
	f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(10, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
	f.emit(&events.Archive{JID: chat, FromFullSync: true, Timestamp: time.Unix(20, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}})
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	a.appStatePersist.completeOne(hold, func() {})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived {
		t.Fatal("queued delta suppressed the newer snapshot", err)
	}
}

func TestArchiveSnapshotReadRetryMarkerOrder(t *testing.T) {
	for _, marker := range []int64{5, 10, 20} {
		t.Run(map[int64]string{5: "older", 10: "same time but dispatched later", 20: "newer"}[marker], func(t *testing.T) {
			testArchiveReadRetryMarkerOrder(t, marker)
		})
	}
}

func testArchiveReadRetryMarkerOrder(t *testing.T, marker int64) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	remove, err := a.AddChatStatePersistenceHandler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	chat := types.NewJID("15550000137", types.DefaultUserServer)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Unix(30, 0)); err != nil {
		t.Fatal(err)
	}
	if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "beyond-read", Timestamp: time.Unix(30, 0), Text: "next"}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.MarkChatUnreadAt(chat.String(), time.Unix(5, 0)); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("CREATE TRIGGER reject_read BEFORE UPDATE OF unread_count ON chats BEGIN SELECT RAISE(FAIL,'failed read'); END"); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.MarkChatAsRead{JID: chat, FromFullSync: true, Timestamp: time.Unix(10, 0), Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true)}})
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, _ := archiveSettlementState(t, a, chat.String()); rows != 0 {
		t.Fatal("failed read settled")
	}
	if marker >= 10 {
		f.emit(&events.MarkChatAsRead{JID: chat, Timestamp: time.Unix(marker, 0), Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}})
	}
	if _, err := raw.Exec("DROP TRIGGER reject_read"); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.OfflineSyncCompleted{})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || got.Unread != (marker >= 10) {
		t.Fatalf("retried read with marker %d left unread=%v err=%v", marker, got.Unread, err)
	}
	if pending, err := a.db.ChatArchiveRecoveryRequired(); err != nil || pending {
		t.Fatal("retried read did not settle", err)
	}
}

func TestArchiveOlderCompletionCannotLabelNewerPin(t *testing.T) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	const name = appstate.WAPatchRegularLow
	device, _, _ := newSDKSession(t, f, []byte{1, 2, 3}, 8)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("15550000138", types.DefaultUserServer)
	if err := a.persistAppStateEvent(ctx, &events.Pin{JID: chat, Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}}, &appStatePersistenceTracker{version: 10}); err != nil {
		t.Fatal(err)
	}
	if err := device.AppState.PutAppStateVersion(ctx, string(name), 11, [128]byte{}); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	f.emit(&events.AppStateSyncComplete{Name: name, Version: 9})
	f.emit(&events.AppStateSyncComplete{Name: name, Version: 11, Recovery: true})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || !got.Pinned {
		t.Fatal("v9 completion suppressed the v11 pin", err)
	}
}

func TestArchiveStartupAdmissionBeforeQueue(t *testing.T) {
	a := newTestApp(t)
	f := &appStateContextWA{fakeWA: newFakeWA()}
	a.wa = f
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	const name = appstate.WAPatchRegularLow
	first := types.NewJID("15550000139", types.DefaultUserServer)
	second := types.NewJID("15550000140", types.DefaultUserServer)
	pin := func(jid types.JID) *events.Pin {
		return &events.Pin{JID: jid, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}}
	}
	f.emit(pin(first))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.fetchEvents = func(context.Context, string, bool, bool) ([]any, error) {
		cancel()
		return []any{pin(second), &events.AppStateSyncComplete{Name: name, Version: 11}}, nil
	}
	held := a.appStatePersist.reserve()
	_, waitErr := a.fetchAndPersistAppState(ctx, name, false, &appStatePersistenceTracker{startup: true})
	fields, _, err := a.db.PendingChatArchiveFields()
	a.appStatePersist.completeOne(held, func() {})
	if err != nil || waitErr == nil || len(fields) != 2 || fields[1].Chat != second.String() || fields[1].Version != 11 {
		t.Fatalf("missing admission before queue: fields=%v wait=%v err=%v", fields, waitErr, err)
	}
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if fields, _, err = a.db.PendingChatArchiveFields(); err != nil || len(fields) != 1 || fields[0].Chat != first.String() {
		t.Fatalf("startup cleared unfinished dispatch: fields=%v err=%v", fields, err)
	}
}

func TestArchivePendingPinFollowsLearnedIdentity(t *testing.T) {
	a := newTestApp(t)
	lid := types.NewJID("8888", types.HiddenUserServer)
	phone := types.NewJID("15550000141", types.DefaultUserServer)
	if _, err := a.db.AdmitChatArchiveFields([]store.ChatArchiveField{{Kind: "pin", Chat: lid.String(), Version: 4, Pinned: true}}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	f := newFakeWA()
	f.lids[lid] = phone
	next.wa = f
	if err := next.OpenWA(); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Pin{JID: phone, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 5, Recovery: true})
	if err := next.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := next.db.GetChat(phone.String()); err != nil || !got.Pinned {
		t.Fatal("pin not saved", err)
	}
	if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending {
		t.Fatal("covered pin still pending", err)
	}
}

func TestArchiveBufferedActionsBeatStaleDeltas(t *testing.T) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	remove, err := a.AddChatStatePersistenceHandler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	chat := types.NewJID("15550000142", types.DefaultUserServer)
	for _, full := range []bool{true, false} {
		at := time.Unix(10, 0)
		if full {
			at = time.Unix(20, 0)
		}
		f.emit(&events.Archive{JID: chat, FromFullSync: full, Timestamp: at, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(full)}})
		f.emit(&events.UnarchiveChatsSetting{FromFullSync: full, Timestamp: at, Action: &waSyncAction.UnarchiveChatsSetting{UnarchiveChats: proto.Bool(full)}})
	}
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || !got.Archived {
		t.Error("stale delta suppressed newer archive", err)
	}
	raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var enabled bool
	if err := raw.QueryRow("SELECT enabled FROM chat_archive_setting").Scan(&enabled); err != nil || !enabled {
		t.Error("stale delta suppressed newer preference", err)
	}
}

func TestArchiveBufferedReadBeforeLiveUnread(t *testing.T) {
	for _, sec := range []int64{10, 20} {
		a, f := newFakeSyncApp(t)
		ctx := t.Context()
		remove, err := a.AddChatStatePersistenceHandler(ctx)
		if err != nil {
			t.Fatal(err)
		}
		chat := types.NewJID("15550000143", types.DefaultUserServer)
		f.emit(&events.MarkChatAsRead{JID: chat, FromFullSync: true, Timestamp: time.Unix(10, 0), Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true)}})
		f.emit(&events.MarkChatAsRead{JID: chat, Timestamp: time.Unix(sec, 0), Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}})
		f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
		if err := a.appStatePersist.waitIdle(ctx); err != nil {
			t.Fatal(err)
		}
		remove()
		if got, err := a.db.GetChat(chat.String()); err != nil || !got.Unread {
			t.Errorf("read cleared later marker at %d: %v", sec, err)
		}
	}
}

func TestArchiveUnpinFollowsSnapshotDespiteClockSkew(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "live", true: "next snapshot"}[full], func(t *testing.T) {

			a, f := newFakeSyncApp(t)
			ctx := t.Context()
			remove, err := a.AddChatStatePersistenceHandler(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer remove()
			chat := types.NewJID("15550000144", types.DefaultUserServer)
			f.emit(&events.Pin{JID: chat, FromFullSync: true, Timestamp: time.Unix(20, 0), Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
			f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
			if err := a.appStatePersist.waitIdle(ctx); err != nil {
				t.Fatal(err)
			}
			f.emit(&events.Pin{JID: chat, FromFullSync: full, Timestamp: time.Unix(15, 0), Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}})
			if full {
				f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10, Recovery: true})
				if err := a.appStatePersist.waitIdle(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := a.db.GetChat(chat.String()); err != nil || got.Pinned {
				t.Fatal("ignored later SDK unpin", err)
			}
		})
	}
}

func TestArchiveDelayedBeforeNewerUnarchiveStillUnpins(t *testing.T) {
	for _, scenario := range []string{"ordinary", "repinned", "auto-unarchived", "already unarchived"} {
		repinned := scenario == "repinned"
		a, f := newFakeSyncApp(t)
		ctx := t.Context()
		remove, err := a.AddChatStatePersistenceHandler(ctx)
		if err != nil {
			t.Fatal(err)
		}
		chat := types.NewJID("15550000145", types.DefaultUserServer)
		if scenario == "already unarchived" {
			if err := a.db.ApplyChatArchive(chat.String(), false, time.Unix(15, 0)); err != nil {
				t.Fatal(err)
			}
		}
		if scenario == "auto-unarchived" {
			if err := a.db.ApplyChatArchive(chat.String(), true, time.Unix(5, 0)); err != nil {
				t.Fatal(err)
			}
			if err := a.db.SetChatArchiveSetting(true, time.Unix(4, 0)); err != nil {
				t.Fatal(err)
			}
			if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "auto-unarchive", Timestamp: time.Unix(15, 0), Text: "next", ArchiveIncoming: true}); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.db.SetChatPinned(chat.String(), true); err != nil {
			t.Fatal(err)
		}
		f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(10, 0), FromFullSync: true, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
		f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(20, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}})
		if repinned {
			f.emit(&events.Pin{JID: chat, Timestamp: time.Unix(30, 0), Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
		}
		f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
		if err := a.appStatePersist.waitIdle(ctx); err != nil {
			t.Fatal(err)
		}
		remove()
		if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived || got.Pinned != (scenario != "ordinary") {
			t.Fatalf("archived=%v pinned=%v repin=%v err=%v", got.Archived, got.Pinned, repinned, err)
		}
		if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || required {
			t.Fatal("stored actions did not settle", err)
		}
	}
}

type archiveClosingWA struct {
	*fakeWA
	pin *events.Pin
}

func (f *archiveClosingWA) Close() {
	f.emit(f.pin)
	f.fakeWA.Close()
}

func TestArchiveChatCommandDrainsDuringSessionClose(t *testing.T) {
	a := newTestApp(t)
	chat := types.NewJID("15550000146", types.DefaultUserServer)
	a.wa = &archiveClosingWA{newFakeWA(), &events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}}}
	remove, err := a.AddChatStatePersistenceHandler(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	if err := a.attachStandalone(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if got, err := next.db.GetChat(chat.String()); err != nil || !got.Pinned {
		t.Fatal("lost pin while closing one-shot session", err)
	}
	if rows, _ := archiveSettlementState(t, next, chat.String()); rows != 0 {
		t.Fatal("shutdown inferred snapshot completion")
	}
}

func TestArchiveRetryPreservesAmbiguousSnapshotPin(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("15550000147", types.DefaultUserServer)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Now()); err != nil {
		t.Fatal(err)
	}
	drop := failArchiveWrites(t, a)
	f.emit(&events.Archive{JID: chat, FromFullSync: true, Timestamp: time.Unix(10, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
	pin := func(v bool) {
		f.emit(&events.Pin{JID: chat, FromFullSync: true, Timestamp: time.Unix(20, 0), Action: &waSyncAction.PinAction{Pinned: proto.Bool(v)}})
	}
	pin(true)
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	drop()
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10, Recovery: true})
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || !got.Pinned || !got.Archived {
		t.Fatal("archive retry changed an uncertain pin", err)
	}
	if rows, _ := archiveSettlementState(t, a, chat.String()); rows != 0 {
		t.Fatal("ambiguous unpin settled")
	}
	pin(false)
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 11, Recovery: true})
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pending, err := a.db.ChatArchiveRecoveryRequired(); err != nil || pending {
		t.Fatal("explicit unpin failed to settle", err)
	}
}

func TestArchiveStaleLiveArchiveCannotUnpin(t *testing.T) {
	a, f := newFakeSyncApp(t)
	ctx := t.Context()
	remove, err := a.AddChatStatePersistenceHandler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	chat := types.NewJID("15550000148", types.DefaultUserServer)
	if err := a.db.SetChatPinned(chat.String(), true); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(20, 0), FromFullSync: true, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}})
	f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(10, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	if err := a.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || !got.Pinned || got.Archived {
		t.Fatal("stale archive unpinned chat", err)
	}
}

func TestArchiveNewerUnpinCoversFailureOnRestart(t *testing.T) {
	a := newTestApp(t)
	ctx := t.Context()
	chat := types.NewJID("15550000149", types.DefaultUserServer)
	if err := a.db.SetChatPinned(chat.String(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.AdmitChatArchiveFields([]store.ChatArchiveField{{Kind: "pin", Chat: chat.String(), Version: 9, Pinned: true}}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	f := newFakeWA()
	next.wa = f
	device, _, _ := newSDKSession(t, f, []byte{1, 2, 3}, 9)
	if err := next.OpenWA(); err != nil {
		t.Fatal(err)
	}
	if err := device.AppState.PutAppStateVersion(ctx, string(appstate.WAPatchRegularLow), 10, [128]byte{}); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Pin{JID: chat, FromFullSync: true, Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}})
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10, Recovery: true})
	if err := next.appStatePersist.waitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := next.db.GetChat(chat.String()); err != nil || got.Pinned {
		t.Fatal("missing current unpin", err)
	}
	if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending {
		t.Fatal("newer unpin failed to settle", err)
	}
}

func TestArchiveStartupArchiveThenUnarchive(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "delta", true: "failed promoted archive"}[full], func(t *testing.T) {
			a := newTestApp(t)
			f := &appStateContextWA{fakeWA: newFakeWA()}
			a.wa = f
			ctx := t.Context()
			chat := types.NewJID("15550000150", types.DefaultUserServer)
			if err := a.db.SetChatPinned(chat.String(), true); err != nil {
				t.Fatal(err)
			}
			if err := a.OpenWA(); err != nil {
				t.Fatal(err)
			}
			f.fetchEvents = func(context.Context, string, bool, bool) ([]any, error) {
				batch := []any{
					&events.Archive{JID: chat, FromFullSync: full, Timestamp: time.Unix(10, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}},
					&events.Archive{JID: chat, FromFullSync: full, Timestamp: time.Unix(20, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}},
				}
				if full {
					batch = append(batch, &events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
				}
				return batch, nil
			}
			raw, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if full {
				if _, err := raw.Exec("CREATE TRIGGER fail_first BEFORE UPDATE OF archived ON chats WHEN NEW.archived=1 BEGIN SELECT RAISE(FAIL,'failed first archive'); END"); err != nil {
					t.Fatal(err)
				}
			}
			fetchErr, writeErr := a.fetchAndPersistAppState(ctx, appstate.WAPatchRegularLow, false, &appStatePersistenceTracker{startup: true})
			if fetchErr != nil || (writeErr != nil) != full {
				t.Fatalf("fetch=%v write=%v", fetchErr, writeErr)
			}
			if full {
				if rows, _ := archiveSettlementState(t, a, chat.String()); rows != 0 {
					t.Fatal("failed unpin settled at completion")
				}
				f.emit(&events.OfflineSyncCompleted{})
				if err := a.appStatePersist.waitIdle(ctx); err != nil {
					t.Fatal(err)
				}
				if required, err := a.db.ChatArchiveRecoveryRequired(); err != nil || required {
					t.Fatal("unpin still missing", err)
				}
			}
			if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived || got.Pinned {
				t.Fatal("did not apply both actions in order", err)
			}
		})
	}
}

func TestArchiveNewerCursorDoesNotCoverStalePhoneAction(t *testing.T) {
	a := newTestApp(t)
	chat := types.NewJID("15550000151", types.DefaultUserServer)
	if err := a.db.ApplyChatArchive(chat.String(), true, time.Unix(20, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.AdmitChatArchiveFields([]store.ChatArchiveField{{Kind: "archive", Chat: chat.String(), Version: 9, ActionMS: 30000}}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.wa = newFakeWA()
	for _, sec := range []int64{10, 30} {
		batch := []any{
			&events.Archive{JID: chat, FromFullSync: true, Timestamp: time.Unix(sec, 0), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}},
			&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: uint64(sec)},
		}
		err := next.persistFetchedAppStateEvents(t.Context(), batch, &appStatePersistenceTracker{})
		if (err != nil) != (sec == 10) {
			t.Fatalf("action %d, result %v", sec, err)
		}
		if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending != (sec == 10) {
			t.Fatalf("at %d pending=%v err=%v", sec, pending, err)
		}
		if got, err := next.db.GetChat(chat.String()); err != nil || got.Archived != (sec == 10) {
			t.Fatalf("at %d archived=%v err=%v", sec, got.Archived, err)
		}
	}
}

func TestArchiveSnapshotEqualTimestampReadOrder(t *testing.T) {
	for _, readLast := range []bool{false, true} {
		a, f := newFakeSyncApp(t)
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		chat := types.NewJID("15550000152", types.DefaultUserServer)
		for _, read := range []bool{!readLast, readLast} {
			f.emit(&events.MarkChatAsRead{JID: chat, FromFullSync: true, Timestamp: time.Unix(20, 0), Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(read)}})
		}
		f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
		if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got, err := a.db.GetChat(chat.String()); err != nil || got.Unread == readLast {
			t.Fatalf("read last=%v unread=%v err=%v", readLast, got.Unread, err)
		}
	}
}

func TestArchiveRestartRequiresReadActionAndRange(t *testing.T) {
	a, _ := newFakeSyncApp(t)
	chat := types.NewJID("15550000153", types.DefaultUserServer)
	at := time.Unix(1700000000, 0)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
		t.Fatal(err)
	}
	if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "newer", Timestamp: at, Text: "read"}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	read := func(sec int64) *events.MarkChatAsRead {
		evt := boundaryReadEvent(chat, at, "newer")
		evt.FromFullSync = true
		evt.Timestamp = at.Add(time.Duration(sec) * time.Second)
		return evt
	}
	if err := a.db.ClearChatUnreadThroughAt(chat.String(), at, []string{"newer"}, true, read(10).Timestamp); err != nil {
		t.Fatal(err)
	}
	if err := a.db.MarkChatUnreadAt(chat.String(), read(20).Timestamp); err != nil {
		t.Fatal(err)
	}
	assertBoundaryMarker(t, a, chat, true)
	if _, err := a.db.AdmitChatArchiveFields(a.pendingMutationFields(ctx, a.archiveMutation(read(30), 9))); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.wa = newFakeWA()
	for _, sec := range []int64{10, 30} {
		batch := []any{read(sec), &events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: uint64(sec)}}
		err := next.persistFetchedAppStateEvents(ctx, batch, &appStatePersistenceTracker{})
		if (err != nil) != (sec == 10) {
			t.Fatalf("read at %d, result %v", sec, err)
		}
		if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending != (sec == 10) {
			t.Fatalf("read at %d pending=%v err=%v", sec, pending, err)
		}
		assertBoundaryMarker(t, next, chat, sec == 10)
	}
}

func TestArchiveRestartReadCoversFailedUnreadMarker(t *testing.T) {
	a, _ := newFakeSyncApp(t)
	chat := types.NewJID("15550000154", types.DefaultUserServer)
	if _, err := a.db.AdmitChatArchiveFields([]store.ChatArchiveField{{Kind: "unread", Chat: chat.String(), Version: 9, ActionMS: 20000}}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.wa = newFakeWA()
	for _, sec := range []int64{10, 30} {
		batch := []any{
			&events.MarkChatAsRead{JID: chat, Timestamp: time.Unix(sec, 0), FromFullSync: true, Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true)}},
			&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: uint64(sec)},
		}
		err := next.persistFetchedAppStateEvents(t.Context(), batch, &appStatePersistenceTracker{})
		if (err != nil) != (sec == 10) {
			t.Fatalf("read at %d, result %v", sec, err)
		}
		if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending != (sec == 10) {
			t.Fatalf("read at %d pending=%v err=%v", sec, pending, err)
		}
	}
}

func TestArchivePartialReadCannotRetireFailedUnread(t *testing.T) {
	a, _ := newFakeSyncApp(t)
	chat := types.NewJID("15550000155", types.DefaultUserServer)
	at := time.Unix(10, 0)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"partial", "last"} {
		if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: id, Timestamp: at, Text: id}); err != nil {
			t.Fatal(err)
		}
	}
	// The older read reached the last message. It must not lend its
	// range to a later partial read after the failed mark-unread.
	if err := a.db.ClearChatUnreadThroughAt(chat.String(), at, []string{"last"}, true, time.Unix(15, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.AdmitChatArchiveFields([]store.ChatArchiveField{{Kind: "unread", Chat: chat.String(), Version: 9, ActionMS: 20000}}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.wa = newFakeWA()
	for i, id := range []string{"partial", "last"} {
		read := boundaryReadEvent(chat, at, id)
		read.FromFullSync = true
		read.Timestamp = time.Unix(30+int64(i), 0)
		batch := []any{read, &events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10 + uint64(i)}}
		err := next.persistFetchedAppStateEvents(t.Context(), batch, &appStatePersistenceTracker{})
		if (err != nil) != (i == 0) {
			t.Fatalf("%s read result %v", id, err)
		}
		if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending != (i == 0) {
			t.Fatalf("%s pending=%v err=%v", id, pending, err)
		}
	}
}

func TestArchiveIncomingBeforeCompletionPreservesUnpin(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("15550000156", types.DefaultUserServer)
	if err := a.db.SetChatArchiveSetting(true, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	for _, archived := range []bool{true, false} {
		at := time.Unix(5, 0)
		if archived {
			at = time.Unix(4, 0)
		}
		if err := a.db.ApplyChatArchive(chat.String(), archived, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.db.SetChatPinned(chat.String(), true); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(10, 0), FromFullSync: true, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
	if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "arrival", Timestamp: time.Unix(15, 0), Text: "next", ArchiveIncoming: true}); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || got.Pinned || got.Archived {
		t.Fatalf("archived=%v pin=%v err=%v", got.Archived, got.Pinned, err)
	}
}

func TestArchiveBufferedUnreadBeforeReceipt(t *testing.T) {
	for _, anchor := range []string{"first", "last"} {
		a, f := newFakeSyncApp(t)
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		chat := types.NewJID("15550000157", types.DefaultUserServer)
		at := time.Unix(10, 0)
		if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"first", "last"} {
			if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: id, Timestamp: at, Text: id}); err != nil {
				t.Fatal(err)
			}
		}
		f.emit(&events.MarkChatAsRead{JID: chat, FromFullSync: true, Timestamp: time.Unix(20, 0), Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}})
		a.handleReceiptPersistenceEvent(t.Context(), &events.Receipt{MessageSource: types.MessageSource{Chat: chat}, Type: types.ReceiptTypeReadSelf, Timestamp: time.Unix(30, 0), MessageIDs: []types.MessageID{anchor}})
		f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
		assertBoundaryMarker(t, a, chat, anchor == "first")
	}
}

func TestArchiveShutdownRetryCannotCompletePartialSnapshot(t *testing.T) {
	a, f := newFakeSyncApp(t)
	remove, err := a.AddChatStatePersistenceHandler(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	chat := types.NewJID("15550000158", types.DefaultUserServer)
	if err := a.db.SetChatArchived(chat.String(), true); err != nil {
		t.Fatal(err)
	}
	drop := failArchiveWrites(t, a)
	f.emit(&events.Archive{JID: chat, Timestamp: time.Unix(10, 0), FromFullSync: true, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}})
	a.drainIncompleteArchiveSnapshot(false)
	drop()
	f.emit(&events.Pin{JID: chat, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived || !got.Pinned {
		t.Fatal("retry did not store the typed actions", err)
	}
	if rows, _ := archiveSettlementState(t, a, chat.String()); rows != 0 {
		t.Fatal("retry filled gaps without a completion")
	}
}

func TestArchiveStaleBufferedPreferenceAllowsIncoming(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("15550000159", types.DefaultUserServer)
	if err := a.db.SetChatArchiveSetting(true, time.Unix(20, 0)); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ApplyChatArchive(chat.String(), true, time.Unix(25, 0)); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.UnarchiveChatsSetting{Timestamp: time.Unix(10, 0), FromFullSync: true, Action: &waSyncAction.UnarchiveChatsSetting{UnarchiveChats: proto.Bool(false)}})
	var stored atomic.Int64
	a.handleLiveSyncMessage(t.Context(), SyncOptions{}, &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "pending", Timestamp: time.Unix(30, 0)},
		Message: &waE2E.Message{Conversation: proto.String("synthetic arrival")},
	}, &stored, nil, nil)
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived {
		t.Fatal("stale preference suppressed the incoming unarchive", err)
	}
}

func TestArchiveBufferedUnreadBeforeOutgoingReply(t *testing.T) {
	for _, partial := range []bool{true, false} {
		a, f := newFakeSyncApp(t)
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		chat := types.NewJID("15550000160", types.DefaultUserServer)
		at := time.Unix(1700000000, 0)
		if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
			t.Fatal(err)
		}
		if partial {
			if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "remaining", Timestamp: at.Add(time.Second), Text: "next"}); err != nil {
				t.Fatal(err)
			}
		}
		f.emit(&events.MarkChatAsRead{JID: chat, FromFullSync: true, Timestamp: at.Add(time.Millisecond), Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}})
		if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "reply", Timestamp: at, FromMe: true, Text: "reply"}); err != nil {
			t.Fatal(err)
		}
		f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
		assertBoundaryMarker(t, a, chat, partial)
	}
}

func TestArchiveBufferedDisableRetainsArrivalForNewerSetting(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("15550000161", types.DefaultUserServer)
	if err := a.db.SetChatArchiveSetting(true, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ApplyChatArchive(chat.String(), true, time.Unix(5, 0)); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.UnarchiveChatsSetting{Timestamp: time.Unix(10, 0), FromFullSync: true, Action: &waSyncAction.UnarchiveChatsSetting{UnarchiveChats: proto.Bool(false)}})
	var stored atomic.Int64
	a.handleLiveSyncMessage(t.Context(), SyncOptions{}, &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "pending", Timestamp: time.Unix(30, 0)}, Message: &waE2E.Message{Conversation: proto.String("synthetic arrival")}}, &stored, nil, nil)
	if got, err := a.db.GetChat(chat.String()); err != nil || !got.Archived {
		t.Fatal("used earlier enabled setting", err)
	}
	f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
	if err := a.appStatePersist.waitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetChatArchiveSetting(true, time.Unix(20, 0)); err != nil {
		t.Fatal(err)
	}
	if got, err := a.db.GetChat(chat.String()); err != nil || got.Archived {
		t.Fatal("lost arrival during snapshot", err)
	}
}

func TestArchiveStartupUnreadAfterOutgoingDuringFetch(t *testing.T) {
	a := newTestApp(t)
	f := &appStateContextWA{fakeWA: newFakeWA()}
	a.wa = f
	chat := types.NewJID("15550000162", types.DefaultUserServer)
	at := time.Unix(1700000000, 0)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
		t.Fatal(err)
	}
	device, _, _ := newSDKSession(t, f.fakeWA, []byte{1, 2, 3}, 8)
	f.fetchEvents = func(ctx context.Context, name string, _, _ bool) ([]any, error) {
		if _, _, err := device.AppState.GetAppStateVersion(ctx, name); err != nil {
			return nil, err
		}
		if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "reply", Timestamp: at, FromMe: true, Text: "reply"}); err != nil {
			return nil, err
		}
		return []any{&events.MarkChatAsRead{JID: chat, FromFullSync: true, Timestamp: at.Add(time.Second), Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}}, &events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9}}, nil
	}
	if fetchErr, writeErr := a.fetchAndPersistAppState(t.Context(), appstate.WAPatchRegularLow, false, &appStatePersistenceTracker{startup: true}); fetchErr != nil || writeErr != nil {
		t.Fatal(fetchErr, writeErr)
	}
	assertBoundaryMarker(t, a, chat, true)
}

func TestArchiveRestartWiderReadCoversFailedRange(t *testing.T) {
	a, _ := newFakeSyncApp(t)
	chat, at := seedExplicitReadBoundary(t, a, false)
	ctx := t.Context()
	failed := boundaryReadEvent(chat, at, "handled")
	if _, err := a.db.AdmitChatArchiveFields(a.pendingMutationFields(ctx, a.archiveMutation(failed, 9))); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.wa = newFakeWA()
	for i, id := range []string{"earlier", "newer"} {
		read := boundaryReadEvent(chat, at, id)
		read.Timestamp = time.Now().Add(time.Second)
		read.FromFullSync = true
		batch := []any{read, &events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10 + uint64(i)}}
		err := next.persistFetchedAppStateEvents(ctx, batch, &appStatePersistenceTracker{})
		if (err != nil) != (i == 0) {
			t.Fatalf("read through %s: %v", id, err)
		}
		if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending != (i == 0) {
			t.Fatalf("%s pending=%v err=%v", id, pending, err)
		}
	}
}

func TestArchiveRepairDeltaSurvivesRestartBeforeCompletion(t *testing.T) {
	a := newTestApp(t)
	dir := a.StoreDir()
	chat := types.NewJID("15550000163", types.DefaultUserServer)
	if _, err := a.db.AdmitChatArchiveFields([]store.ChatArchiveField{{Kind: "pin", Chat: chat.String(), Version: 9, Pinned: true}}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.wa = newFakeWA()
	ctx := t.Context()
	if err := next.persistAppStateEvent(ctx, &events.Pin{JID: chat, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}}, &appStatePersistenceTracker{version: 10}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := archiveSettlementState(t, next, chat.String()); rows != 0 {
		t.Fatal("delta settled an omitted preference")
	}
	next.Close()
	reopened, err := New(Options{StoreDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.wa = newFakeWA()
	if pending, err := reopened.db.ChatArchiveRecoveryRequired(); err != nil || !pending {
		t.Fatal("lost incomplete snapshot marker", err)
	}
	if err := reopened.persistFetchedAppStateEvents(ctx, []any{&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 11}}, &appStatePersistenceTracker{}); err != nil {
		t.Fatal(err)
	}
	if pending, err := reopened.db.ChatArchiveRecoveryRequired(); err != nil || pending {
		t.Fatal("repaired pin still pending after complete snapshot", err)
	}
	if got, err := reopened.db.GetChat(chat.String()); err != nil || !got.Pinned {
		t.Fatal("repaired pin lost on restart", err)
	}
}

func TestArchiveStartupFailurePrecedesOfflineFreshness(t *testing.T) {
	for _, failed := range []bool{false, true} {
		a := newTestApp(t)
		f := &appStateContextWA{fakeWA: newFakeWA()}
		a.wa = f
		chat := types.NewJID("15550000164", types.DefaultUserServer)
		f.requestAppStateRecovery = func(context.Context, string) (types.MessageID, error) { return "waiting", nil }
		if err := a.db.SetChatArchived(chat.String(), true); err != nil {
			t.Fatal(err)
		}
		if failed {
			failArchiveWrites(t, a)
		}
		f.fetchEvents = func(_ context.Context, name string, _, _ bool) ([]any, error) {
			if name != string(appstate.WAPatchRegularLow) {
				return nil, nil
			}
			return []any{&events.Archive{JID: chat, Timestamp: time.Unix(10, 0), FromFullSync: true, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(false)}}, &events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9}}, nil
		}
		checked := false
		f.fetchAppState = func(_ context.Context, name string, _, _ bool) error {
			if name == string(appstate.WAPatchRegular) {
				f.emit(&events.OfflineSyncCompleted{})
				got, err := a.db.LastSuccessfulSync()
				if err != nil || (got == nil) != failed {
					t.Errorf("failed=%v freshness=%v err=%v", failed, got, err)
				}
				checked = true
			}
			return nil
		}
		if _, err := a.Sync(t.Context(), SyncOptions{Mode: SyncModeOnce, IdleExit: time.Millisecond}); err != nil || !checked {
			t.Fatalf("offline marker checked=%v err=%v", checked, err)
		}
	}
}

func TestArchiveWiderBufferedReadBeforeShorterReceipt(t *testing.T) {
	for _, newerMarker := range []bool{false, true} {
		a, f := newFakeSyncApp(t)
		if err := a.OpenWA(); err != nil {
			t.Fatal(err)
		}
		chat := types.NewJID("15550000165", types.DefaultUserServer)
		at := time.Unix(10, 0)
		if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", at); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"first", "last"} {
			if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: id, Timestamp: at, Text: id}); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.db.MarkChatUnreadAt(chat.String(), time.Unix(15, 0)); err != nil {
			t.Fatal(err)
		}
		read := boundaryReadEvent(chat, at, "last")
		read.Timestamp = time.Unix(20, 0)
		read.FromFullSync = true
		f.emit(read)
		if newerMarker {
			if err := a.db.MarkChatUnreadAt(chat.String(), time.Unix(25, 0)); err != nil {
				t.Fatal(err)
			}
		}
		a.handleReceiptPersistenceEvent(t.Context(), &events.Receipt{MessageSource: types.MessageSource{Chat: chat}, Type: types.ReceiptTypeReadSelf, Timestamp: time.Unix(30, 0), MessageIDs: []types.MessageID{"first"}})
		f.emit(&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 9})
		assertBoundaryMarker(t, a, chat, newerMarker)
	}
}

func TestArchiveRestartReceiptRepairsBeforeEmptySnapshot(t *testing.T) {
	a, _ := newFakeSyncApp(t)
	chat, at := seedExplicitReadBoundary(t, a, false)
	ctx := t.Context()
	failed := boundaryReadEvent(chat, at, "handled")
	if _, err := a.db.AdmitChatArchiveFields(a.pendingMutationFields(ctx, a.archiveMutation(failed, 9))); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.wa = newFakeWA()
	for i, id := range []string{"earlier", "newer"} {
		next.handleReceiptPersistenceEvent(ctx, &events.Receipt{MessageSource: types.MessageSource{Chat: chat}, Type: types.ReceiptTypeReadSelf, Timestamp: time.Now().Add(time.Second), MessageIDs: []types.MessageID{id}})
		batch := []any{&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 10 + uint64(i)}}
		err := next.persistFetchedAppStateEvents(ctx, batch, &appStatePersistenceTracker{})
		if (err != nil) != (i == 0) {
			t.Fatalf("receipt through %s: %v", id, err)
		}
		if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending != (i == 0) {
			t.Fatalf("%s pending=%v err=%v", id, pending, err)
		}
	}
}

func TestArchiveRestartNewMessageKeepsReceiptRepair(t *testing.T) {
	a, _ := newFakeSyncApp(t)
	chat := types.NewJID("15550000166", types.DefaultUserServer)
	if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic", time.Unix(10, 0)); err != nil {
		t.Fatal(err)
	}
	if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "first", Timestamp: time.Unix(10, 0), Text: "first"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.AdmitChatArchiveFields([]store.ChatArchiveField{{Kind: "unread", Chat: chat.String(), Version: 9, ActionMS: 20000}}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next, err := New(Options{StoreDir: a.StoreDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.wa = newFakeWA()
	next.handleReceiptPersistenceEvent(t.Context(), &events.Receipt{MessageSource: types.MessageSource{Chat: chat}, Type: types.ReceiptTypeReadSelf, Timestamp: time.Unix(30, 0), MessageIDs: []types.MessageID{"first"}})
	if err := next.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "later", Timestamp: time.Unix(40, 0), Text: "next", IncrementUnread: true}); err != nil {
		t.Fatal(err)
	}
	if err := next.persistFetchedAppStateEvents(t.Context(), []any{&events.AppStateSyncComplete{Name: appstate.WAPatchRegularLow, Version: 11}}, &appStatePersistenceTracker{}); err != nil {
		t.Fatal(err)
	}
	if got, err := next.db.GetChat(chat.String()); err != nil || got.UnreadCount != 1 {
		t.Fatalf("unread=%d err=%v", got.UnreadCount, err)
	}
	if pending, err := next.db.ChatArchiveRecoveryRequired(); err != nil || pending {
		t.Fatal("later message undid a stored repair", err)
	}
}
