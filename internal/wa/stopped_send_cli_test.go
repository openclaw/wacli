package wa_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// A command is killed once WhatsApp has its message to a group. WhatsApp then
// confirms the message but never answers for the group's name. Sync must store
// the message, keep the name it had, and send the next message in time.
func TestStoppedGroupSendSkipsChatName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs the Unix socket")
	}
	s := newReplayServer(t)
	binary := s.buildCLI(t)
	group := types.NewJID("120363000000000001", types.GroupServer)
	for _, tc := range []struct {
		name, stored string
		send         []string
	}{
		{"text", "SELECT count(*) FROM messages WHERE from_me=1 AND text='first'", []string{"text", "--message", "first", "--no-preview"}},
		// The group addresses its members by LID, so the poll's author is one too.
		{"poll", "SELECT count(*) FROM polls WHERE question='first' AND sender_jid LIKE '%@lid'", []string{"poll", "--question", "first", "--option", "a", "--option", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A socket path has to be short.
			dir, err := os.MkdirTemp("", "wacli")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			s.queue(t, dir, 0)
			seed, err := app.New(app.Options{StoreDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			if err := seed.DB().UpsertChat(group.String(), "group", "Stored name", time.Now()); err != nil {
				t.Fatal(err)
			}
			seed.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			start := func(out *bytes.Buffer, args ...string) *exec.Cmd {
				cmd := exec.CommandContext(ctx, binary, append([]string{"--store", dir, "--json"}, args...)...)
				cmd.Env = append(os.Environ(), "HOME="+dir, "WACLI_CONFIG="+filepath.Join(dir, "config.json"))
				cmd.Stdout, cmd.Stderr = out, out
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				return cmd
			}
			received, killed := make(chan struct{}), make(chan struct{})
			messages, withheld := 0, 0
			var stopped atomic.Bool // the first command, and no other has run yet
			attempt := s.start(&replayAttempt{dir: dir, onMessage: func(waBinary.Node) {
				if messages++; messages > 1 {
					return
				}
				close(received)
				select {
				case <-killed:
				case <-ctx.Done():
				}
				time.Sleep(200 * time.Millisecond) // sync notices the disconnect
			}, onQuery: func(query waBinary.Node, reply *waBinary.Node) {
				if query.Attrs["xmlns"] != "w:g2" {
					return
				}
				if stopped.Load() {
					withheld++
					reply.Tag = ""
					return
				}
				reply.Content = []waBinary.Node{{Tag: "group", Attrs: waBinary.Attrs{"id": group.User, "subject": "New name", "addressing_mode": "lid"}, Content: []waBinary.Node{
					{Tag: "participant", Attrs: waBinary.Attrs{"jid": replayRecipient}},
				}}}
			}})
			var syncOut, firstOut, nextOut bytes.Buffer
			follow := start(&syncOut, "sync", "--follow")
			for {
				if _, err := os.Stat(filepath.Join(dir, ".send.sock")); err == nil {
					break
				}
				if time.Sleep(20 * time.Millisecond); ctx.Err() != nil {
					t.Fatalf("sync did not start: %s", syncOut.String())
				}
			}
			to := []string{"--to", group.String(), "--post-send-wait", "0"}
			first := start(&firstOut, append(append([]string{"send"}, tc.send...), to...)...)
			select {
			case <-received:
			case <-ctx.Done():
				t.Fatalf("the first message never left: %s", firstOut.String())
			}
			_ = first.Process.Kill()
			_ = first.Wait()
			stopped.Store(true)
			close(killed)
			rows := 0
			for wait := time.Now().Add(3 * time.Second); rows == 0 && time.Now().Before(wait); time.Sleep(20 * time.Millisecond) {
				rows = replayCount(t, dir, "wacli.db", tc.stored)
			}
			const named = "SELECT count(*) FROM chats WHERE name="
			kept := replayCount(t, dir, "wacli.db", named+"'Stored name'")
			stopped.Store(false)
			next := start(&nextOut, append([]string{"send", "text", "--message", "next", "--no-preview", "--timeout", "5s"}, to...)...)
			nextErr := next.Wait()
			renamed := replayCount(t, dir, "wacli.db", named+"'New name'")
			_ = follow.Process.Signal(os.Interrupt)
			_ = follow.Wait()
			attempt.check(t, 0)
			if messages != 2 || withheld != 1 || rows != 1 || kept != 1 || nextErr != nil || renamed != 1 {
				t.Fatalf("messages=%d withheld=%d stored=%d name kept=%d; next: %v renamed=%d %s", messages, withheld, rows, kept, nextErr, renamed, nextOut.String())
			}
		})
	}
}
