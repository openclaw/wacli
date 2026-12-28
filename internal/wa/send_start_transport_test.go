package wa_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// A send ends with its caller, or with its own attempt, while whatsmeow still
// looks something up or waits for another send. Once the message is on the
// wire, the send waits for WhatsApp even if its caller leaves.
func TestDepartedCallerAroundSendStart(t *testing.T) {
	group := types.NewJID("120363000000000001", types.GroupServer)
	channel := types.NewJID("120363000000000002", types.NewsletterServer)
	const leaves, leavesUnanswered, expires = "caller leaves", "caller leaves unanswered", "attempt ends unanswered"
	for _, tc := range []struct {
		name string
		to   types.JID
		at   string
		sent int
	}{
		{"direct", replayRecipient, "before", 0},
		{"direct", replayRecipient, "turn", 0},
		{"direct", replayRecipient, "devices", 0},
		{"direct", replayRecipient, "prekeys", 0},
		{"direct", replayRecipient, "confirmation", 1},
		{"group", group, "before", 0},
		{"group", group, "members", 0},
		{"group", group, "devices", 0},
		{"group", group, "prekeys", 0},
		{"group", group, "confirmation", 1},
		{"status", types.StatusBroadcastJID, "privacy", 0},
		{"status", types.StatusBroadcastJID, "devices", 0},
		{"status", types.StatusBroadcastJID, "confirmation", 1},
		{"channel", channel, "before", 0},
		{"channel", channel, "turn", 0},
		{"channel", channel, "confirmation", 1},
		{"poll", group, "members", 0},
		{"poll vote", replayChat, "devices", 0},
	} {
		// The lookup is answered right after the caller leaves, or only once
		// the send gave up.
		for _, end := range []string{leaves, leavesUnanswered, expires} {
			if end != leaves && (tc.at == "before" || tc.at == "confirmation") || end == leavesUnanswered && tc.at == "turn" {
				continue
			}
			t.Run(tc.name+" "+tc.at+" "+end, func(t *testing.T) {
				s := newReplayServer(t)
				dir := t.TempDir()
				wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
				a, cli := s.client(t, dir)
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				caller, leave := context.WithCancel(t.Context())
				defer leave()
				attemptCtx, stop := context.WithCancel(ctx)
				defer stop()
				if end == expires {
					leave, stop = stop, leave
				}
				returned, held, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
				lookups, reached := 0, tc.at == "before" || tc.at == "turn"
				attempt := s.start(&replayAttempt{dir: dir, onQuery: func(query waBinary.Node, reply *waBinary.Node) {
					var lookup string
					switch query.Attrs["xmlns"] {
					case "w:g2":
						lookup = "members"
						reply.Content = []waBinary.Node{{Tag: "group", Attrs: waBinary.Attrs{"id": group.User, "addressing_mode": "lid"}, Content: []waBinary.Node{
							{Tag: "participant", Attrs: waBinary.Attrs{"jid": replayRecipient}},
						}}}
					case "status":
						lookup = "privacy"
					case "usync":
						lookup = "devices"
					case "encrypt":
						if _, ok := query.GetOptionalChildByTag("key"); ok {
							lookup = "prekeys"
						}
					}
					if lookup == "" {
						return
					}
					lookups++
					if lookup != tc.at {
						return
					}
					reached = true
					leave()
					if end != leaves {
						select {
						case <-returned:
						case <-time.After(5 * time.Second):
							t.Error("the send kept waiting for the lookup")
						}
					}
				}, onMessage: func(waBinary.Node) {
					switch tc.at {
					case "turn":
						select {
						case <-held:
						default:
							close(held)
							<-release
						}
					case "confirmation":
						reached = true
						leave()
						time.Sleep(100 * time.Millisecond)
					}
				}})
				if err := a.Connect(ctx, false, nil); err != nil {
					t.Fatal(err)
				}
				want := tc.sent
				first := make(chan error, 1)
				switch tc.at {
				case "before":
					leave()
				case "turn":
					// whatsmeow sends one message at a time, so the first one
					// holds up the next until WhatsApp confirms it.
					want++
					go func() {
						_, err := a.WA().SendText(ctx, replayRecipient, "first")
						first <- err
					}()
					<-held
					go func() {
						time.Sleep(200 * time.Millisecond)
						leave()
						close(release)
					}()
				}
				sendCtx := wa.WithCaller(attemptCtx, caller)
				var id types.MessageID
				var err error
				switch tc.name {
				case "poll":
					id, err = a.WA().SendPoll(sendCtx, tc.to, "synthetic", []string{"a", "b"}, 1, false)
				case "poll vote":
					cli.Store.LIDMigrationTimestamp = 1
					id, err = a.WA().SendPollVote(sendCtx, &types.MessageInfo{ID: "poll", MessageSource: types.MessageSource{Chat: tc.to, Sender: tc.to}}, []string{"a"})
				default:
					id, err = a.WA().SendText(sendCtx, tc.to, "synthetic")
				}
				close(returned)
				if tc.at == "turn" {
					if err := <-first; err != nil {
						t.Fatalf("first message: %v", err)
					}
				}
				a.Close()
				attempt.check(t, 0)
				if !reached || attempt.sends != want {
					t.Fatalf("reached=%v messages=%d, want %d", reached, attempt.sends, want)
				}
				if tc.sent == 1 && (err != nil || id == "") || tc.sent == 0 && err == nil {
					t.Fatalf("id=%q err=%v", id, err)
				}
				if tc.at == "before" && (lookups != 0 || !errors.Is(err, context.Canceled)) {
					t.Fatalf("lookups=%d err=%v, want the send refused at once", lookups, err)
				}
			})
		}
	}
}
