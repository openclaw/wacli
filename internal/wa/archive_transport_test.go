package wa_test

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/libsignal/ecc"
	"go.mau.fi/libsignal/keys/identity"
	"go.mau.fi/libsignal/keys/prekey"
	"go.mau.fi/libsignal/session"
	"go.mau.fi/libsignal/util/optional"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waServerSync"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/util/keys"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// A fresh SDK cursor promotes the ordinary startup fetch. Send a signed
// first patch over the loopback server, omitting one archived chat and
// the preference. The second process must ask for deltas only.
func TestArchiveUpgradeRealTransport(t *testing.T) {
	s := newReplayServer(t)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	seed, _, omitted := seedArchiveTransport(t, ctx, s, dir, nil)
	seed.Close()
	// Recreate the archive layout from before migration 49.
	raw, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err = raw.Exec("ALTER TABLE chats DROP COLUMN archive_snapshot_ms; DROP TABLE chat_archive_snapshot_pending; DELETE FROM schema_migrations WHERE version=49"); err != nil {
		t.Fatal(err)
	}
	for start, full := range []string{"true", "false"} {
		a, cli := s.client(t, dir)
		attempt := s.offer(dir, 0, false)
		if _, err := a.Sync(ctx, app.SyncOptions{Mode: app.SyncModeOnce, PresenceMode: app.SyncPresenceModeQuiet, IdleExit: 10 * time.Millisecond}); err != nil {
			t.Fatal(err)
		}
		version, _, err := cli.Store.AppState.GetAppStateVersion(ctx, string(appstate.WAPatchRegularLow))
		if err != nil || version != 1 {
			t.Fatalf("start %d cursor=%d err=%v", start, version, err)
		}
		if pending, err := a.DB().ChatArchiveRecoveryRequired(); err != nil || pending {
			t.Fatalf("start %d archive pending=%v err=%v", start, pending, err)
		}
		if debt, err := a.DB().AppStateRecoveryRequired(string(appstate.WAPatchRegularLow)); err != nil || debt {
			t.Fatalf("start %d replay debt=%v err=%v", start, debt, err)
		}
		for _, jid := range []types.JID{replayChat, omitted} {
			if chat, err := a.DB().GetChat(jid.String()); err != nil || chat.Archived != (jid == omitted) {
				t.Fatalf("start %d omitted=%v archived=%v err=%v", start, jid == omitted, chat.Archived, err)
			}
		}
		a.Close()
		attempt.check(t, 0)
		if attempt.sends != 1-start {
			t.Fatalf("start %d peer requests=%d, want %d", start, attempt.sends, 1-start)
		}
		if !slices.Equal(attempt.archiveFetches, []string{full}) {
			t.Fatalf("start %d return_snapshot=%v want %s", start, attempt.archiveFetches, full)
		}
	}
}

func seedArchiveTransport(t *testing.T, ctx context.Context, s *replayServer, dir string, writer *out.EventWriter) (*app.App, *whatsmeow.Client, types.JID) {
	t.Helper()
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	seed, sdk := s.clientWithEvents(t, dir, writer)
	// The synthetic primary acknowledges the request but never answers it.
	primary := types.NewJID("555444", types.HiddenUserServer)
	if err := sdk.Store.LIDs.PutLIDMapping(ctx, primary, sdk.Store.ID.ToNonAD()); err != nil {
		t.Fatal(err)
	}
	identityKey := keys.NewKeyPair()
	signed := identityKey.CreateSignedPreKey(1)
	bundle := prekey.NewBundle(1, 0, optional.NewEmptyUint32(), signed.KeyID, nil, ecc.NewDjbECPublicKey(*signed.Pub), *signed.Signature, identity.NewKey(ecc.NewDjbECPublicKey(*identityKey.Pub)))
	if err := session.NewBuilderFromSignal(sdk.Store, primary.SignalAddress(), waStore.SignalProtobufSerializer).ProcessBundle(ctx, bundle); err != nil {
		t.Fatal(err)
	}
	omitted := types.NewJID("15550000126", types.DefaultUserServer)
	for _, jid := range []types.JID{replayChat, omitted} {
		if err := seed.DB().UpsertChat(jid.String(), "dm", "Synthetic", time.Unix(1700000000, 0)); err != nil {
			t.Fatal(err)
		}
		if err := seed.DB().SetChatArchived(jid.String(), true); err != nil {
			t.Fatal(err)
		}
	}
	key := []byte{1, 2, 3}
	if err := sdk.Store.AppStateKeys.PutAppStateSyncKey(ctx, key, waStore.AppStateSyncKey{Data: bytes.Repeat([]byte{7}, 32), Fingerprint: []byte{1}, Timestamp: 1}); err != nil {
		t.Fatal(err)
	}
	data, err := appstate.NewProcessor(sdk.Store, waLog.Noop).EncodePatch(ctx, key, appstate.HashState{}, appstate.BuildArchive(replayChat, false, time.Time{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	var patch waServerSync.SyncdPatch
	if err := proto.Unmarshal(data, &patch); err != nil {
		t.Fatal(err)
	}
	patch.Version = &waServerSync.SyncdVersion{Version: proto.Uint64(1)}
	s.archivePatch, err = proto.Marshal(&patch)
	if err != nil {
		t.Fatal(err)
	}
	return seed, sdk, omitted
}
