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

// A caller that leaves while whatsmeow still looks something up cancels the
// message. Once the message is on the wire, the send waits for WhatsApp.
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
		{"direct", replayRecipient, "devices", 0},
		{"direct", replayRecipient, "prekeys", 0},
		{"direct", replayRecipient, "confirmation", 1},
		{"group", group, "before", 0},
		{"group", group, "members", 0},
		{"group", group, "devices", 0},
		{"group", group, "prekeys", 0},
		{"group", group, "confirmation", 1},
		{"channel", channel, "before", 0},
		{"channel", channel, "confirmation", 1},
		{"poll", group, "members", 0},
		{"poll vote", replayChat, "devices", 0},
	} {
		// The lookup is answered right after the caller leaves, or only once
		// the send gave up.
		for _, answered := range []bool{true, false} {
			if !answered && (tc.at == "before" || tc.at == "confirmation") {
				continue
			}
			name := tc.name + " " + tc.at
			if !answered {
				name += " unanswered"
			}
			t.Run(name, func(t *testing.T) {
				s := newReplayServer(t)
				dir := t.TempDir()
				wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
				a, cli := s.client(t, dir)
				caller, leave := context.WithCancel(t.Context())
				defer leave()
				returned := make(chan struct{})
				lookups, reached := 0, tc.at == "before"
				attempt := s.start(&replayAttempt{dir: dir, onQuery: func(query waBinary.Node, reply *waBinary.Node) {
					var lookup string
					switch query.Attrs["xmlns"] {
					case "w:g2":
						lookup = "members"
						reply.Content = []waBinary.Node{{Tag: "group", Attrs: waBinary.Attrs{"id": group.User, "addressing_mode": "lid"}, Content: []waBinary.Node{
							{Tag: "participant", Attrs: waBinary.Attrs{"jid": replayRecipient}},
						}}}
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
					if !answered {
						select {
						case <-returned:
						case <-time.After(5 * time.Second):
							t.Error("the send kept waiting for the lookup")
						}
					}
				}, onMessage: func(waBinary.Node) {
					if tc.at == "confirmation" {
						reached = true
						leave()
						time.Sleep(100 * time.Millisecond)
					}
				}})
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				if err := a.Connect(ctx, false, nil); err != nil {
					t.Fatal(err)
				}
				if tc.at == "before" {
					leave()
				}
				sendCtx := wa.WithCaller(ctx, caller)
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
				a.Close()
				attempt.check(t, 0)
				if !reached || attempt.sends != tc.sent {
					t.Fatalf("reached=%v messages=%d, want %d", reached, attempt.sends, tc.sent)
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
