package wa_test

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

func TestDeleteForMeRealTransport(t *testing.T) {
	for _, mode := range []string{"accepted", "500", "409", "drop"} {
		t.Run(mode, func(t *testing.T) {
			accepted := mode == "accepted"
			s := newReplayServer(t)
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			a, sdk, _ := seedArchiveTransport(t, ctx, s, dir, nil)
			const id = "delete-fixture"
			ts := time.Unix(1700000000, 0)
			if err := a.DB().UpsertMessage(store.UpsertMessageParams{ChatJID: replayChat.String(), MsgID: id, SenderJID: replayChat.String(), Timestamp: ts, Text: "keep payload"}); err != nil {
				t.Fatal(err)
			}
			var patches atomic.Int32
			attempt := s.start(&replayAttempt{dir: dir, onPatch: func(db *sql.DB, collection waBinary.Node) string {
				patches.Add(1)
				if collection.Attrs["name"] != "regular_high" || len(collection.GetChildren()) != 1 {
					t.Errorf("expected one regular_high patch")
				}
				var deleted bool
				if err := db.QueryRow("SELECT deleted_for_me FROM messages WHERE chat_jid=? AND msg_id=?", replayChat.String(), id).Scan(&deleted); err != nil || deleted {
					t.Errorf("tombstone before acknowledgement: %v err=%v", deleted, err)
				}
				return mode
			}})
			if err := a.Connect(ctx, false, nil); err != nil {
				t.Fatal(err)
			}
			var retry *replayAttempt
			reconnected := make(chan error, 1)
			if mode == "drop" {
				retry = s.start(&replayAttempt{dir: dir, onPatch: func(*sql.DB, waBinary.Node) string {
					patches.Add(1)
					return "500"
				}})
				go func() {
					select {
					case <-attempt.done:
					case <-ctx.Done():
						reconnected <- ctx.Err()
						return
					}
					for sdk.IsConnected() && ctx.Err() == nil {
						time.Sleep(time.Millisecond)
					}
					reconnected <- a.Connect(ctx, false, nil)
				}()
			}
			warning, err := a.DeleteForMe(ctx, func() (store.Message, types.MessageInfo, error) {
				msg, err := a.DB().GetMessage(replayChat.String(), id)
				return msg, types.MessageInfo{MessageSource: types.MessageSource{Chat: replayChat, Sender: replayChat}, ID: id, Timestamp: ts}, err
			})
			if retry != nil {
				if err := <-reconnected; err != nil {
					t.Fatal(err)
				}
			}
			if warning != nil || (err == nil) != accepted {
				t.Fatalf("accepted=%v warning=%v err=%v", accepted, warning, err)
			}
			msg, err := a.DB().GetMessage(replayChat.String(), id)
			if err != nil || msg.DeletedForMe != accepted || msg.Revoked || msg.Text != "keep payload" {
				t.Fatalf("deleted=%v revoked=%v text=%q err=%v", msg.DeletedForMe, msg.Revoked, msg.Text, err)
			}
			a.Close()
			attempt.check(t, 0)
			if retry != nil {
				retry.check(t, 0)
			}
			if patches.Load() != 1 || attempt.sends != 0 {
				t.Fatalf("patches=%d sends=%d", patches.Load(), attempt.sends)
			}
		})
	}
}
