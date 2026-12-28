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
		{"direct delete", replayRecipient, "turn", 0},
		{"direct delete", replayRecipient, "confirmation", 1},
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
		{"channel delete", channel, "confirmation", 1},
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
			switch tc.name {
			case "channel edit":
				id, err = a.WA().EditMessage(sendCtx, tc.to, "original", "synthetic", nil)
			case "direct delete", "channel delete":
				id, err = a.WA().RevokeMessage(sendCtx, tc.to, types.EmptyJID, "original")
			default:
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

// Edits of one channel message share its ID. One that expires while it waits
// its turn must not take the next one's protection with it.
func TestExpiredChannelEditLeavesNextOneProtected(t *testing.T) {
	channel := types.NewJID("120363000000000002", types.NewsletterServer)
	s := newReplayServer(t)
	dir := t.TempDir()
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	a, _ := s.client(t, dir)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	expiring, expire := context.WithCancel(ctx)
	defer expire()
	firstCtx, _ := wa.WithSendCaller(expiring)
	nextCtx, leave := wa.WithSendCaller(ctx)
	held, release := make(chan struct{}), make(chan struct{})
	attempt := s.start(&replayAttempt{dir: dir, onMessage: func(message waBinary.Node) {
		if message.Attrs["to"] != channel {
			close(held)
			<-release
			return
		}
		leave()
		time.Sleep(100 * time.Millisecond)
	}})
	if err := a.Connect(ctx, false, nil); err != nil {
		t.Fatal(err)
	}
	holder, first, next := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := a.WA().SendText(ctx, replayRecipient, "synthetic")
		holder <- err
	}()
	<-held
	edit := func(ctx context.Context, done chan error) {
		_, err := a.WA().EditMessage(ctx, channel, "original", "synthetic", nil)
		done <- err
	}
	go edit(firstCtx, first)
	time.Sleep(200 * time.Millisecond)
	expire()
	go edit(nextCtx, next)
	time.Sleep(200 * time.Millisecond)
	close(release)
	if err := <-holder; err != nil {
		t.Fatalf("message holding the turn: %v", err)
	}
	if err := <-first; err == nil {
		t.Fatal("the expired edit went out")
	}
	if err := <-next; err != nil {
		t.Fatalf("next edit: %v, want it to wait for WhatsApp", err)
	}
	a.Close()
	attempt.check(t, 0)
	if attempt.sends != 2 {
		t.Fatalf("messages=%d, want the first one and the next edit", attempt.sends)
	}
}
