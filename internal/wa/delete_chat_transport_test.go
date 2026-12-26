package wa_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/appstate"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waServerSync"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// One delete is one submission: WhatsApp may have applied a delete whose answer
// was lost, so the answer to a second one would say nothing about the first.
func TestDeleteChatRealTransport(t *testing.T) {
	for mode, want := range map[string]string{
		"accepted": "",
		"500":      "nothing was deleted",
		"409":      "nothing was deleted",
		"drop":     "may still have gone through",
		"no key":   "nothing was deleted",
	} {
		t.Run(mode, func(t *testing.T) {
			s := newReplayServer(t)
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			a, sdk, _ := seedArchiveTransport(t, ctx, s, dir, nil)
			if err := sdk.Store.LIDs.PutLIDMapping(ctx, types.NewJID("777222", types.HiddenUserServer), replayChat); err != nil {
				t.Fatal(err)
			}
			through := time.Unix(1700000000, 0)
			if err := a.DB().UpsertMessage(store.UpsertMessageParams{ChatJID: replayChat.String(), MsgID: "last", SenderJID: replayChat.String(), Timestamp: through, Text: "last"}); err != nil {
				t.Fatal(err)
			}
			if mode == "no key" {
				db, err := sql.Open("sqlite3", filepath.Join(dir, "session.db"))
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.ExecContext(ctx, "DELETE FROM whatsmeow_app_state_sync_keys")
				if err := errors.Join(err, db.Close()); err != nil {
					t.Fatal(err)
				}
			}
			var patches atomic.Int32
			count := func(answer string) func(*sql.DB, waBinary.Node) string {
				return func(_ *sql.DB, collection waBinary.Node) string {
					patches.Add(1)
					if collection.Attrs["name"] != "regular_high" {
						t.Errorf("patch for %v, want regular_high", collection.Attrs["name"])
					}
					checkDeleteChatPatch(t, ctx, sdk.Store.AppStateKeys, collection)
					return answer
				}
			}
			attempt := s.start(&replayAttempt{dir: dir, onPatch: count(mode)})
			if err := a.Connect(ctx, false, nil); err != nil {
				t.Fatal(err)
			}
			reconnected := make(chan error, 1)
			if mode == "drop" {
				retry := s.start(&replayAttempt{dir: dir, onPatch: count("500")})
				defer func() { retry.check(t, 0) }()
				go func() {
					select {
					case <-attempt.done:
					case <-ctx.Done():
					}
					for sdk.IsConnected() && ctx.Err() == nil {
						time.Sleep(time.Millisecond)
					}
					reconnected <- a.Connect(ctx, false, nil)
				}()
			} else {
				reconnected <- nil
			}

			deleted, err := a.DeleteChat(ctx, replayChat, through)
			if err := <-reconnected; err != nil {
				t.Fatal(err)
			}
			if want == "" {
				if err != nil || deleted.LastMessageID != "last" || deleted.StoreWarning != nil {
					t.Fatalf("deleted = %+v, error = %v", deleted, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v, want %q", err, want)
			}
			a.Close()
			attempt.check(t, 0)
			submissions := int32(1)
			if mode == "no key" {
				submissions = 0
			}
			if patches.Load() != submissions {
				t.Fatalf("%d patches submitted, want %d", patches.Load(), submissions)
			}
		})
	}
}

// checkDeleteChatPatch reads the patch as WhatsApp gets it: the chat by its
// LID, media on the phone kept, and the range up to the last message only.
func checkDeleteChatPatch(t *testing.T, ctx context.Context, keys waStore.AppStateSyncKeyStore, collection waBinary.Node) {
	t.Helper()
	node, _ := collection.GetOptionalChildByTag("patch")
	raw, _ := node.Content.([]byte)
	var patch waServerSync.SyncdPatch
	if err := proto.Unmarshal(raw, &patch); err != nil {
		t.Errorf("read the patch: %v", err)
		return
	}
	device := &waStore.Device{Log: waLog.Noop, AppStateKeys: keys, AppState: &waStore.NoopStore{}}
	mutations, _, err := appstate.NewProcessor(device, waLog.Noop).DecodePatches(ctx, &appstate.PatchList{
		Name: appstate.WAPatchRegularHigh, Patches: []*waServerSync.SyncdPatch{&patch},
	}, appstate.HashState{}, false)
	if err != nil || len(mutations) != 1 {
		t.Errorf("decode the patch: %v, %d mutations", err, len(mutations))
		return
	}
	r := mutations[0].Action.GetDeleteChatAction().GetMessageRange()
	if want := []string{appstate.IndexDeleteChat, "777222@lid", "0"}; !slices.Equal(mutations[0].Index, want) {
		t.Errorf("patch index = %v, want %v", mutations[0].Index, want)
	}
	if r.GetLastMessageTimestamp() != 1700000000 || len(r.GetMessages()) != 1 || r.GetMessages()[0].GetKey().GetID() != "last" {
		t.Errorf("message range = %v, want it to end with the last message", r)
	}
}

// whatsmeow reads a zero time as now, which would reach past what was asked.
func TestDeleteChatOnceNeedsTheLastMessagesTime(t *testing.T) {
	c := new(wa.Client)
	chat := types.NewJID("777222", types.HiddenUserServer)
	err := c.DeleteChatOnce(t.Context(), chat, time.Time{}, nil)
	if !errors.Is(err, wa.ErrNotSubmitted) || !strings.Contains(err.Error(), "time is required") {
		t.Fatalf("error = %v, want a delete without a time refused", err)
	}
	err = c.DeleteChatOnce(t.Context(), chat, time.Unix(1700000000, 0), nil)
	if !errors.Is(err, wa.ErrNotSubmitted) || !errors.Is(err, wa.ErrNotConnected) {
		t.Fatalf("error = %v, want a delete without a connection marked as not sent", err)
	}
}
