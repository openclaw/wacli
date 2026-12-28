package wa_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// A caller that leaves cancels its send until whatsmeow writes the message.
// From then on the send waits for WhatsApp, so sync can store it.
func TestDepartedCallerAroundSendStart(t *testing.T) {
	group := types.NewJID("120363000000000001", types.GroupServer)
	channel := types.NewJID("120363000000000002", types.NewsletterServer)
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
		{"group", group, "members", 0},
		{"group", group, "devices", 0},
		{"group", group, "prekeys", 0},
		{"group", group, "confirmation", 1},
		{"group without sessions", group, "confirmation", 1},
		{"status", types.StatusBroadcastJID, "privacy", 0},
		{"status", types.StatusBroadcastJID, "confirmation", 1},
		{"channel", channel, "turn", 0},
		{"channel", channel, "confirmation", 1},
		{"channel edit", channel, "confirmation", 1},
	} {
		t.Run(tc.name+" "+tc.at, func(t *testing.T) {
			s := newReplayServer(t)
			dir := t.TempDir()
			wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
			a, _ := s.client(t, dir)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			sendCtx, leave := wa.WithSendCaller(ctx)
			returned, held, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			reached := tc.at == "before" || tc.at == "turn"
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
						if tc.name == "group without sessions" {
							reply.Content = []waBinary.Node{{Tag: "list", Content: []waBinary.Node{{
								Tag: "user", Attrs: waBinary.Attrs{"jid": replayRecipient},
								Content: []waBinary.Node{{Tag: "error", Attrs: waBinary.Attrs{"code": "404"}}},
							}}}}
						}
					}
				}
				if lookup != tc.at {
					return
				}
				reached = true
				leave()
				select {
				case <-returned:
				case <-time.After(5 * time.Second):
					t.Error("the send kept waiting for the lookup")
				}
			}, onMessage: func(message waBinary.Node) {
				if _, ok := message.GetOptionalChildByTag("participants", "to"); ok && tc.name == "group without sessions" {
					t.Error("test premise: no device should get its own copy")
				}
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
			var id types.MessageID
			var err error
			if tc.name == "channel edit" {
				id, err = a.WA().EditMessage(sendCtx, tc.to, "original", "synthetic", nil)
			} else {
				id, err = a.WA().SendText(sendCtx, tc.to, "synthetic")
			}
			close(returned)
			if tc.at == "turn" {
				if err := <-first; err != nil {
					t.Fatalf("first message: %v", err)
				}
			}
			if n := wa.SendsInProgress(a.WA().(*wa.Client)); n != 0 {
				t.Errorf("%d sends still registered after returning", n)
			}
			a.Close()
			attempt.check(t, 0)
			if !reached || attempt.sends != want {
				t.Fatalf("reached=%v messages=%d, want %d", reached, attempt.sends, want)
			}
			if tc.sent == 1 && (err != nil || id == "" || sendCtx.Err() != nil) || tc.sent == 0 && (err == nil || sendCtx.Err() == nil) {
				t.Fatalf("id=%q err=%v context=%v", id, err, sendCtx.Err())
			}
		})
	}
}
