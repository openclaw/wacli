package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
)

type deleteForMeWA struct {
	*fakeWA
	calls atomic.Int32
	apply func() error
}

func (w *deleteForMeWA) DeleteMessageForMeOnce(_ context.Context, info types.MessageInfo) error {
	w.calls.Add(1)
	if info.ID != "bound" || info.Chat != ackTestChat() {
		return errors.New("unexpected patch target")
	}
	return w.apply()
}

func TestDeleteForMeAppStateQueue(t *testing.T) {
	for _, scenario := range []string{"accepted", "replacement", "failed patch", "not sent", "canceled in queue", "preflight failed", "refresh failed", "already deleted", "two callers"} {
		t.Run(scenario, func(t *testing.T) {
			a := newTestApp(t)
			w := &deleteForMeWA{fakeWA: newFakeWA()}
			w.connected = true
			a.wa = w
			chat := ackTestChat()
			row := store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "bound", SenderJID: chat.String(), Text: "synthetic", Timestamp: time.Unix(1700000000, 0)}
			seed := func() error {
				if err := a.db.UpsertChat(row.ChatJID, "dm", "synthetic", row.Timestamp); err != nil {
					return err
				}
				return a.db.UpsertMessage(row)
			}
			if err := seed(); err != nil {
				t.Fatal(err)
			}
			current := func() (store.Message, error) { return a.db.GetMessage(row.ChatJID, row.MsgID) }
			original, err := current()
			if err != nil {
				t.Fatal(err)
			}
			var checked atomic.Int32
			recheck := func() (store.Message, types.MessageInfo, error) {
				checked.Add(1)
				msg, err := current()
				if err != nil || msg.DeletedForMe || msg.DeleteForMeIdentity() != original.DeleteForMeIdentity() {
					return store.Message{}, types.MessageInfo{}, errors.New("changed before dispatch")
				}
				return msg, types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: msg.MsgID, Timestamp: msg.Timestamp}, nil
			}
			w.apply = func() error {
				if msg, err := current(); err != nil || msg.DeletedForMe {
					return errors.New("premature tombstone")
				}
				switch scenario {
				case "failed patch":
					return context.DeadlineExceeded
				case "not sent":
					return wa.ErrNotSubmitted
				case "replacement":
					if err := a.db.DeleteChat(row.ChatJID); err != nil {
						return err
					}
					return seed()
				}
				return nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			switch scenario {
			case "canceled in queue":
				release, err := a.acquireChatStateSync(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				time.AfterFunc(20*time.Millisecond, cancel)
			case "preflight failed":
				w.appStateFetchErr = errors.New("synthetic fetch failure")
			case "refresh failed":
				w.appStateFetchErrs = []error{nil, errors.New("synthetic post-ack failure")}
			case "already deleted":
				w.appStateFetchEvent = func(name string, _ bool, _ bool) any {
					if name != string(appstate.WAPatchRegularHigh) {
						t.Errorf("collection %s", name)
					}
					if err := a.db.MarkMessageDeletedForMe(row.ChatJID, row.MsgID, row.SenderJID, false, time.Now()); err != nil {
						t.Error(err)
					}
					return nil
				}
			case "two callers":
				results := make(chan error, 2)
				for range 2 {
					go func() { warn, err := a.DeleteForMe(ctx, recheck); results <- errors.Join(warn, err) }()
				}
				first, second := <-results, <-results
				if (first == nil) == (second == nil) || w.calls.Load() != 1 || checked.Load() != 2 {
					t.Fatalf("errors=%v/%v calls=%d checks=%d", first, second, w.calls.Load(), checked.Load())
				}
				return
			}
			warn, err := a.DeleteForMe(ctx, recheck)
			msg, readErr := current()
			if readErr != nil || msg.Revoked {
				t.Fatalf("revoke=%v read=%v", msg.Revoked, readErr)
			}
			switch scenario {
			case "accepted":
				if err != nil || warn != nil || w.calls.Load() != 1 || !msg.DeletedForMe || msg.Text != row.Text {
					t.Fatalf("accepted err=%v warning=%v calls=%d deleted=%v", err, warn, w.calls.Load(), msg.DeletedForMe)
				}
				if pending, err := a.db.AppStateRecoveryRequired(string(appstate.WAPatchRegularHigh)); err != nil || pending {
					t.Fatalf("pending=%v err=%v", pending, err)
				}
			case "refresh failed":
				if err != nil || warn == nil || !msg.DeletedForMe || w.calls.Load() != 1 {
					t.Fatalf("post-ack err=%v warning=%v deleted=%v", err, warn, msg.DeletedForMe)
				}
				if pending, err := a.db.AppStateRecoveryRequired(string(appstate.WAPatchRegularHigh)); err != nil || !pending {
					t.Fatalf("missing recovery marker: pending=%v err=%v", pending, err)
				}
			case "replacement":
				if err != nil || warn == nil || msg.DeletedForMe || w.calls.Load() != 1 {
					t.Fatalf("replacement err=%v warning=%v deleted=%v", err, warn, msg.DeletedForMe)
				}
			case "failed patch":
				if err == nil || !strings.Contains(err.Error(), "outcome unknown") || w.calls.Load() != 1 || msg.DeletedForMe {
					t.Fatalf("failure err=%v calls=%d deleted=%v", err, w.calls.Load(), msg.DeletedForMe)
				}
			case "not sent":
				if err == nil || !strings.Contains(err.Error(), "nothing was deleted") || strings.Contains(err.Error(), "outcome unknown") || msg.DeletedForMe {
					t.Fatalf("not sent err=%v deleted=%v", err, msg.DeletedForMe)
				}
			default:
				if err == nil || w.calls.Load() != 0 || msg.DeletedForMe != (scenario == "already deleted") {
					t.Fatalf("refusal err=%v calls=%d deleted=%v", err, w.calls.Load(), msg.DeletedForMe)
				}
			}
		})
	}
}
