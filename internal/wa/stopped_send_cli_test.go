package wa_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

var cliGroup = types.NewJID("120363000000000001", types.GroupServer)

// cliStore is a store with one group, for commands that run as processes.
type cliStore struct {
	t           *testing.T
	ctx         context.Context
	binary, dir string
}

func newCLIStore(t *testing.T, s *replayServer, binary string) *cliStore {
	t.Helper()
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
	defer seed.Close()
	if err := seed.DB().UpsertChat(cliGroup.String(), "group", "Stored name", time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return &cliStore{t, ctx, binary, dir}
}

func (c *cliStore) start(out *bytes.Buffer, args ...string) *exec.Cmd {
	c.t.Helper()
	cmd := exec.CommandContext(c.ctx, c.binary, append([]string{"--store", c.dir, "--json"}, args...)...)
	cmd.Env = append(os.Environ(), "HOME="+c.dir, "WACLI_CONFIG="+filepath.Join(c.dir, "config.json"))
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		c.t.Fatal(err)
	}
	return cmd
}

// follow starts `sync --follow` and returns a function that stops it.
func (c *cliStore) follow() func() {
	c.t.Helper()
	var out bytes.Buffer
	cmd := c.start(&out, "sync", "--follow")
	for {
		if _, err := os.Stat(filepath.Join(c.dir, ".send.sock")); err == nil {
			break
		}
		if time.Sleep(20 * time.Millisecond); c.ctx.Err() != nil {
			c.t.Fatalf("sync did not start: %s", out.String())
		}
	}
	return func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
	}
}

func (c *cliStore) count(query string) int {
	c.t.Helper()
	return replayCount(c.t, c.dir, "wacli.db", query)
}

func isGroupQuery(query waBinary.Node) bool {
	return query.Attrs["xmlns"] == "w:g2" && query.Attrs["to"] == cliGroup
}

func groupAnswer(mode types.AddressingMode) []waBinary.Node {
	member := replayChat
	if mode == types.AddressingModeLID {
		member = replayRecipient
	}
	return []waBinary.Node{{Tag: "group", Attrs: waBinary.Attrs{"id": cliGroup.User, "subject": "New name", "addressing_mode": string(mode)}, Content: []waBinary.Node{
		{Tag: "participant", Attrs: waBinary.Attrs{"jid": member}},
	}}}
}

// wireAuthor is this account as a group sees it in a message it sent.
func wireAuthor(message waBinary.Node) string {
	if message.Attrs["addressing_mode"] == "lid" {
		return "555444@lid"
	}
	return "15550000000@s.whatsapp.net"
}

// A command is killed once WhatsApp has its message to a group. WhatsApp then
// confirms the message but doesn't answer for the group's name. Sync must store
// the message, keep the name it had, and send the next message in time.
func TestStoppedGroupSendSkipsChatName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs the Unix socket")
	}
	s := newReplayServer(t)
	binary := s.buildCLI(t)
	for _, tc := range []struct {
		name, stored string
		send         []string
	}{
		{"text", "SELECT count(*) FROM messages WHERE from_me=1 AND text='first'", []string{"text", "--message", "first", "--no-preview"}},
		{"poll", "SELECT count(*) FROM polls WHERE question='first'", []string{"poll", "--question", "first", "--option", "a", "--option", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCLIStore(t, s, binary)
			received, killed := make(chan struct{}), make(chan struct{})
			messages := 0
			var stopped atomic.Bool // the first command, and no other has run yet
			attempt := s.start(&replayAttempt{dir: c.dir, onMessage: func(waBinary.Node) {
				if messages++; messages > 1 {
					return
				}
				close(received)
				select {
				case <-killed:
				case <-c.ctx.Done():
				}
				time.Sleep(200 * time.Millisecond) // sync notices the disconnect
			}, onQuery: func(query waBinary.Node, reply *waBinary.Node) {
				if !isGroupQuery(query) {
					return
				}
				if stopped.Load() {
					reply.Tag = ""
					return
				}
				reply.Content = groupAnswer(types.AddressingModeLID)
			}})
			stopSync := c.follow()
			to := []string{"--to", cliGroup.String(), "--post-send-wait", "0"}
			var firstOut, nextOut bytes.Buffer
			first := c.start(&firstOut, slices.Concat([]string{"send"}, tc.send, to)...)
			select {
			case <-received:
			case <-c.ctx.Done():
				t.Fatalf("the first message never left: %s", firstOut.String())
			}
			_ = first.Process.Kill()
			_ = first.Wait()
			stopped.Store(true)
			close(killed)
			rows := 0
			for wait := time.Now().Add(3 * time.Second); rows == 0 && time.Now().Before(wait); time.Sleep(20 * time.Millisecond) {
				rows = c.count(tc.stored)
			}
			const named = "SELECT count(*) FROM chats WHERE name="
			kept := c.count(named + "'Stored name'")
			stopped.Store(false)
			nextErr := c.start(&nextOut, slices.Concat([]string{"send", "text", "--message", "next", "--no-preview", "--timeout", "5s"}, to)...).Wait()
			renamed := c.count(named + "'New name'")
			stopSync()
			attempt.check(t, 0)
			if messages != 2 || rows != 1 || kept != 1 || nextErr != nil || renamed != 1 {
				t.Fatalf("messages=%d stored=%d name kept=%d; next: %v renamed=%d %s", messages, rows, kept, nextErr, renamed, nextOut.String())
			}
		})
	}
}

// WhatsApp answers only once for a group before it gets a poll. That must be
// enough to send the poll, and to store it under the identity it was sent as.
func TestGroupPollAuthorComesFromSend(t *testing.T) {
	s := newReplayServer(t)
	binary := s.buildCLI(t)
	for _, tc := range []struct {
		name       string
		mode       types.AddressingMode
		firstFails bool
	}{
		{"LID group", types.AddressingModeLID, false},
		{"LID group, first lookup fails", types.AddressingModeLID, true},
		{"phone number group", types.AddressingModePN, false},
	} {
		for _, delegated := range []bool{true, false} {
			name := tc.name + ", direct"
			if delegated {
				name = tc.name + ", through sync"
			}
			t.Run(name, func(t *testing.T) {
				if delegated && runtime.GOOS == "windows" {
					t.Skip("needs the Unix socket")
				}
				c := newCLIStore(t, s, binary)
				var author string
				fail, answered := tc.firstFails, false
				attempt := s.start(&replayAttempt{dir: c.dir, onMessage: func(message waBinary.Node) {
					author = wireAuthor(message)
				}, onQuery: func(query waBinary.Node, reply *waBinary.Node) {
					switch {
					case !isGroupQuery(query):
					case fail || author != "": // later, only the name is missing
						fail = false
						reply.Attrs["type"] = "error"
						reply.Content = []waBinary.Node{{Tag: "error", Attrs: waBinary.Attrs{"code": "500", "text": "synthetic"}}}
					case answered:
						reply.Tag = ""
					default:
						answered = true
						reply.Content = groupAnswer(tc.mode)
					}
				}})
				stopSync := func() {}
				if delegated {
					stopSync = c.follow()
				}
				var out bytes.Buffer
				err := c.start(&out, "send", "poll", "--to", cliGroup.String(), "--question", "Q?", "--option", "a", "--option", "b", "--post-send-wait", "0", "--timeout", "5s").Wait()
				stopSync()
				attempt.check(t, 0)
				if err != nil {
					t.Fatalf("send poll: %v %s", err, out.String())
				}
				if n := c.count("SELECT count(*) FROM polls WHERE sender_jid='" + author + "'"); n != 1 || attempt.sends != 1 {
					t.Fatalf("messages=%d, polls stored as from %q: %d, want 1", attempt.sends, author, n)
				}
			})
		}
	}
}
