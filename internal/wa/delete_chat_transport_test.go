package wa_test

import (
	"context"
	"database/sql"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// One delete is one submission: WhatsApp may have applied a delete whose answer
// was lost, so the answer to a second one would say nothing about the first.
func TestDeleteChatRealTransport(t *testing.T) {
	for mode, want := range map[string]string{
		"accepted": "",
		"500":      "nothing was deleted",
		"409":      "nothing was deleted",
		"drop":     "may still have gone through",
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
			var patches atomic.Int32
			count := func(answer string) func(*sql.DB, waBinary.Node) string {
				return func(_ *sql.DB, collection waBinary.Node) string {
					patches.Add(1)
					if collection.Attrs["name"] != "regular_high" {
						t.Errorf("patch for %v, want regular_high", collection.Attrs["name"])
					}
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
			if patches.Load() != 1 {
				t.Fatalf("%d patches submitted, want one", patches.Load())
			}
		})
	}
}
