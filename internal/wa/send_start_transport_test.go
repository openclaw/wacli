package wa_test

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// A caller that leaves cancels its send until the message goes out.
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
				select {
				case <-held:
				case err := <-first:
					t.Fatalf("the first message did not hold up the next: %v", err)
				}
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

// heldConn stops at its next write once hold is set.
type heldConn struct {
	net.Conn
	hold          atomic.Bool
	held, release chan struct{}
	resume        func()
}

func (c *heldConn) Write(p []byte) (int, error) {
	if c.hold.CompareAndSwap(true, false) {
		close(c.held)
		<-c.release
	}
	return c.Conn.Write(p)
}

// waitsForSocket reports whether a message is blocked on whatsmeow's write lock.
func waitsForSocket() bool {
	buf := make([]byte, 1<<20)
	for goroutine := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(goroutine, "sync.(*Mutex).Lock") && strings.Contains(goroutine, "(*NoiseSocket).SendFrame(") && strings.Contains(goroutine, "(*Client).SendMessage(") {
			return true
		}
	}
	return false
}

// Another write to the socket is stuck, so the message waits for its turn. It
// must not go out if its caller leaves meanwhile, only if it leaves later.
func TestDepartedCallerWaitingForSocket(t *testing.T) {
	for _, tc := range []struct {
		name string
		to   types.JID
		sent bool
	}{
		{"direct, caller leaves while it waits", replayRecipient, false},
		{"direct, caller leaves once it is out", replayRecipient, true},
		{"channel, caller leaves while it waits", types.NewJID("120363000000000002", types.NewsletterServer), false},
		{"channel, caller leaves once it is out", types.NewJID("120363000000000002", types.NewsletterServer), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newReplayServer(t)
			dir := t.TempDir()
			wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
			a, cli := s.client(t, dir)
			conn := &heldConn{held: make(chan struct{}), release: make(chan struct{})}
			conn.resume = sync.OnceFunc(func() { close(conn.release) })
			t.Cleanup(conn.resume)
			cli.SetWebsocketHTTPClient(&http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				var err error
				conn.Conn, err = new(net.Dialer).DialContext(ctx, network, addr)
				return conn, err
			}}})
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			sendCtx, leave := wa.WithSendCaller(ctx)
			var received []any
			attempt := s.start(&replayAttempt{dir: dir, onLookup: func(_ waBinary.Node, reply *waBinary.Node) {
				// Both device lists, so that whatsmeow keeps them for later.
				var users []waBinary.Node
				for _, jid := range []types.JID{replayRecipient, cli.Store.GetLID().ToNonAD()} {
					device := waBinary.Node{Tag: "device", Attrs: waBinary.Attrs{"id": "0"}}
					devices := waBinary.Node{Tag: "devices", Content: []waBinary.Node{{Tag: "device-list", Content: []waBinary.Node{device}}}}
					users = append(users, waBinary.Node{Tag: "user", Attrs: waBinary.Attrs{"jid": jid}, Content: []waBinary.Node{devices}})
				}
				reply.Content = []waBinary.Node{{Tag: "usync", Content: []waBinary.Node{{Tag: "list", Content: users}}}}
			}, onMessage: func(message waBinary.Node) {
				if received = append(received, message.Attrs["id"]); len(received) == 2 && tc.sent {
					leave()
					time.Sleep(100 * time.Millisecond)
				}
			}})
			if err := a.Connect(ctx, false, nil); err != nil {
				t.Fatal(err)
			}
			// After this one, a direct message needs no lookups.
			first, err := a.WA().SendText(ctx, tc.to, "first")
			if err != nil {
				t.Fatal(err)
			}
			conn.hold.Store(true)
			go func() { _ = a.WA().SendChatPresence(ctx, replayRecipient, types.ChatPresenceComposing, "") }()
			select {
			case <-conn.held:
			case <-ctx.Done():
				t.Fatal("no other write got stuck")
			}
			type result struct {
				id  types.MessageID
				err error
			}
			done := make(chan result, 1)
			go func() {
				id, err := a.WA().SendText(sendCtx, tc.to, "synthetic")
				done <- result{id, err}
			}()
			for !waitsForSocket() {
				if time.Sleep(5 * time.Millisecond); ctx.Err() != nil {
					t.Fatal("the message never got to the socket")
				}
			}
			if !tc.sent {
				leave()
			}
			conn.resume()
			got := <-done
			last, err := a.WA().SendText(ctx, tc.to, "last")
			if err != nil {
				t.Fatal(err)
			}
			a.Close()
			attempt.check(t, 0)
			want := []any{first, last}
			if tc.sent {
				want = []any{first, got.id, last}
			}
			if !slices.Equal(received, want) || (got.err == nil) != tc.sent {
				t.Fatalf("send: %+v; the server received %v, want %v", got, received, want)
			}
		})
	}
}
