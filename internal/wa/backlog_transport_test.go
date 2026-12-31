package wa_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/sqliteutil"
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/libsignal/signalerror"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/util/keys"
	"google.golang.org/protobuf/proto"
)

// The loopback server models retention: it resends the original encrypted
// envelopes on each login until it reads an ack or receipt from the SDK.
type replayServer struct {
	*httptest.Server
	pending      []waBinary.Node
	archivePatch []byte
	next         chan *replayAttempt
}

type replayAttempt struct {
	dir            string
	limit          int
	holdSend       bool
	afterSend      <-chan struct{}
	pace           time.Duration
	done           chan struct{}
	confirmed      chan struct{}
	receipts       int
	archiveFetches []string
	onLookup       func(waBinary.Node, *waBinary.Node)
	onPatch        func(*sql.DB, waBinary.Node) string
	history        int
	sends          int
	early          []string
}

var replayRecipient = types.NewJID("777111", types.HiddenUserServer)

// Answer discovery and prekey requests for a single synthetic DM recipient.
func recipientIQ(n *waBinary.Node) []waBinary.Node {
	if _, ok := n.GetOptionalChildByTag("usync"); ok {
		device := waBinary.Node{Tag: "device", Attrs: waBinary.Attrs{"id": "0"}}
		devices := waBinary.Node{Tag: "devices", Content: []waBinary.Node{{Tag: "device-list", Content: []waBinary.Node{device}}}}
		user := waBinary.Node{Tag: "user", Attrs: waBinary.Attrs{"jid": replayRecipient}, Content: []waBinary.Node{devices}}
		return []waBinary.Node{{Tag: "usync", Content: []waBinary.Node{{Tag: "list", Content: []waBinary.Node{user}}}}}
	}
	if _, ok := n.GetOptionalChildByTag("key", "user"); ok {
		identity := keys.NewKeyPair()
		pre := identity.CreateSignedPreKey(1)
		user := waBinary.Node{Tag: "user", Attrs: waBinary.Attrs{"jid": replayRecipient}, Content: []waBinary.Node{
			{Tag: "registration", Content: []byte{0, 0, 0, 1}},
			{Tag: "identity", Content: identity.Pub[:]},
			{Tag: "skey", Content: []waBinary.Node{
				{Tag: "id", Content: []byte{0, 0, 1}}, {Tag: "value", Content: pre.Pub[:]}, {Tag: "signature", Content: pre.Signature[:]},
			}},
		}}
		return []waBinary.Node{{Tag: "list", Content: []waBinary.Node{user}}}
	}
	return nil
}

func newReplayServer(t *testing.T) *replayServer {
	t.Helper()
	fixture := newTransportFixture(t)
	s := &replayServer{next: make(chan *replayAttempt, 1)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a *replayAttempt
		select {
		case a = <-s.next:
		case <-t.Context().Done():
			return
		}
		defer close(a.done)
		var deliveries sync.WaitGroup
		defer deliveries.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		peer, err := ownTransportHandshake(ctx, conn, fixture.static, fixture.cert)
		if err != nil {
			t.Error(err)
			return
		}
		db, err := sql.Open("sqlite3", sqliteutil.FileURI(filepath.Join(a.dir, "wacli.db"), "mode=ro&_busy_timeout=5000"))
		if err != nil {
			t.Error(err)
			return
		}
		defer db.Close()
		if err := peer.write(ctx, waBinary.Node{Tag: "success", Attrs: waBinary.Attrs{"t": time.Now().Unix(), "lid": types.NewJID("555444", types.HiddenUserServer)}}); err != nil {
			t.Error(err)
			return
		}
		count := len(s.pending)
		complete := func() {
			_ = peer.write(ctx, waBinary.Node{Tag: "ib", Content: []waBinary.Node{{Tag: "offline", Attrs: waBinary.Attrs{"count": count}}}})
		}
		var delivered bool
		var sendAck *waBinary.Node
		accepted := map[string]bool{}
		defer func() {
			remaining := s.pending[:0]
			for _, n := range s.pending {
				if !accepted[n.Attrs["id"].(string)] {
					remaining = append(remaining, n)
				}
			}
			s.pending = remaining
		}()
		for {
			n, err := peer.read(ctx)
			if err != nil {
				return
			}
			id, _ := n.Attrs["id"].(string)
			switch n.Tag {
			case "iq":
				reply := waBinary.Node{Tag: "iq", Content: recipientIQ(n), Attrs: waBinary.Attrs{"id": id, "type": "result", "from": types.ServerJID}}
				if query, ok := n.GetOptionalChildByTag("usync"); ok && a.onLookup != nil {
					a.onLookup(query, &reply)
				}
				if collection, ok := n.GetOptionalChildByTag("sync", "collection"); ok {
					result := waBinary.Node{Tag: "collection", Attrs: waBinary.Attrs{"name": collection.Attrs["name"], "has_more_patches": "false"}}
					if _, hasPatch := collection.GetOptionalChildByTag("patch"); hasPatch && a.onPatch != nil {
						switch code := a.onPatch(db, collection); code {
						case "drop":
							return
						case "accepted":
						default:
							result.Attrs["type"] = "error"
							result.Content = []waBinary.Node{{Tag: "error", Attrs: waBinary.Attrs{"code": code}}}
						}
					}
					if collection.Attrs["name"] == "regular_low" && len(s.archivePatch) > 0 {
						a.archiveFetches = append(a.archiveFetches, fmt.Sprint(collection.Attrs["return_snapshot"]))
						if collection.Attrs["return_snapshot"] == "true" {
							result.Content = []waBinary.Node{{Tag: "patches", Content: []waBinary.Node{{Tag: "patch", Content: s.archivePatch}}}}
						}
					}
					reply.Content = []waBinary.Node{{Tag: "sync", Content: []waBinary.Node{result}}}
				}
				if err := peer.write(ctx, reply); err != nil {
					return
				}
				if n.Attrs["xmlns"] == "passive" && !delivered {
					delivered = true
					// Keep reading confirmations while replay is in progress.
					nodes := append([]waBinary.Node(nil), s.pending...)
					deliveries.Go(func() {
						if peer.write(ctx, waBinary.Node{Tag: "ib", Content: []waBinary.Node{{Tag: "offline_preview", Attrs: waBinary.Attrs{"count": count, "message": count}}}}) != nil {
							return
						}
						for i, n := range nodes {
							if a.limit > 0 && i >= a.limit {
								return
							}
							if a.afterSend != nil && i == count-1 {
								select {
								case <-a.afterSend:
								case <-ctx.Done():
									return
								}
							}
							time.Sleep(a.pace)
							if peer.write(ctx, n) != nil {
								return
							}
						}
						if a.afterSend == nil {
							complete()
						}
					})
				}
			case "message":
				a.sends++
				if len(s.archivePatch) > 0 {
					if _, ok := n.GetOptionalChildByTag("enc"); !ok || n.Attrs["category"] != "peer" {
						t.Error("expected an encrypted recovery request to the synthetic primary")
					}
				} else if _, ok := n.GetOptionalChildByTag("participants", "to", "enc"); !ok || n.Attrs["to"] != replayRecipient {
					t.Error("expected an encrypted DM to the synthetic recipient")
				}
				if !a.holdSend {
					sendAck = &waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"class": "message", "id": id, "from": n.Attrs["to"], "t": time.Now().Unix()}}
				}
			case "receipt", "ack":
				if !strings.HasPrefix(id, "queued-") {
					continue
				}
				if n.Attrs["type"] == string(types.ReceiptTypeHistorySync) {
					a.history++
				}
				target := id
				if id == "queued-history" {
					target = "nested"
				}
				query := "SELECT count(*) FROM messages WHERE msg_id=?"
				switch id {
				case "queued-scheduled":
					query = "SELECT count(*) FROM scheduled_messages WHERE msg_id=? AND envelope IS NOT NULL"
				case "queued-reveal":
					query, target = "SELECT count(*) FROM messages WHERE msg_id=? AND text='scheduled fixture'", "queued-scheduled"
				}
				var rows int
				if err := db.QueryRow(query, target).Scan(&rows); err != nil || rows != 1 {
					a.early = append(a.early, fmt.Sprintf("%s/%v %s rows=%d err=%v", n.Tag, n.Attrs["type"], id, rows, err))
				}
				if a.receipts == 0 {
					close(a.confirmed)
				}
				a.receipts++
				accepted[id] = true
				if a.afterSend != nil && len(accepted) == count {
					complete()
				}
			}
			// In the large case, finish the send with one delivery still due.
			if sendAck != nil && (a.afterSend == nil || len(accepted) == count-1) {
				if peer.write(ctx, *sendAck) != nil {
					return
				}
				sendAck = nil
			}
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *replayServer) offer(dir string, limit int, hold bool) *replayAttempt {
	return s.start(&replayAttempt{dir: dir, limit: limit, holdSend: hold})
}

func (s *replayServer) start(a *replayAttempt) *replayAttempt {
	a.done = make(chan struct{})
	a.confirmed = make(chan struct{})
	s.next <- a
	return a
}

func (a *replayAttempt) check(t *testing.T, want int) {
	t.Helper()
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not see disconnect")
	}
	if len(a.early) != 0 {
		t.Fatalf("confirmed before storage: %s (%d total)", a.early[0], len(a.early))
	}
	if a.receipts != want {
		t.Fatalf("wire confirmations=%d want=%d", a.receipts, want)
	}
}

var replayChat = types.NewJID("5551230000", types.DefaultUserServer)

func (s *replayServer) queue(t *testing.T, dir string, count int) {
	t.Helper()
	s.pending = nil
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	a, err := app.New(app.Options{StoreDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	device := wa.RawClient(a.WA().(*wa.Client)).Store
	send := newTransportSender(t, t.Context(), device, replayChat)
	for i := range count {
		id := fmt.Sprintf("queued-%04d", i)
		s.pending = append(s.pending, send(id, replayChat, time.Now(), "", "synthetic "+id))
	}
}

func (s *replayServer) client(t *testing.T, dir string) (*app.App, *whatsmeow.Client) {
	t.Helper()
	return s.clientWithEvents(t, dir, nil)
}

func (s *replayServer) clientWithEvents(t *testing.T, dir string, writer *out.EventWriter) (*app.App, *whatsmeow.Client) {
	t.Helper()
	a, err := app.New(app.Options{StoreDir: dir, Events: writer})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err = a.OpenWA(); err != nil {
		t.Fatal(err)
	}
	cli := wa.RawClient(a.WA().(*wa.Client))
	cli.EnableAutoReconnect = false
	cli.MessengerConfig = &whatsmeow.MessengerConfig{WebsocketURL: "ws" + strings.TrimPrefix(s.URL, "http"), BaseURL: s.URL}
	cli.SetWebsocketHTTPClient(s.Client())
	return a, cli
}

func replayCount(t *testing.T, dir, file, query string) int {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteutil.FileURI(filepath.Join(dir, file), "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func expectReplayRows(t *testing.T, dir string, want int) {
	t.Helper()
	n := replayCount(t, dir, "wacli.db", "SELECT count(*) FROM messages WHERE msg_id LIKE 'queued-%' AND text = 'synthetic ' || msg_id")
	if n != want {
		t.Fatalf("readable replay rows=%d, want %d", n, want)
	}
}

type pauseBuffer struct {
	waStore.EventBuffer
	entered chan struct{}
}

func (b pauseBuffer) GetBufferedEvent(ctx context.Context, hash [32]byte) (*waStore.BufferedEvent, error) {
	close(b.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

type pausedContacts struct {
	waStore.ContactStore
	entered chan struct{}
	crash   bool
	once    sync.Once
}

func (c *pausedContacts) GetContact(ctx context.Context, j types.JID) (types.ContactInfo, error) {
	if j == replayChat {
		c.once.Do(func() {
			close(c.entered)
			if c.crash {
				panic("synthetic ingestion failure")
			}
			<-ctx.Done()
		})
	}
	return c.ContactStore.GetContact(ctx, j)
}

func observeReplayEnd(cli *whatsmeow.Client, done chan struct{}) {
	cli.AddEventHandler(func(e any) {
		if _, ok := e.(*events.OfflineSyncCompleted); ok {
			close(done)
		}
	})
}

func TestBacklogRetryRealTransport(t *testing.T) {
	for _, mode := range []string{"cut-before-decrypt", "cut-during-store", "locked", "panic", "new-lid", "sender-lid"} {
		t.Run(mode, func(t *testing.T) {
			s := newReplayServer(t)
			dir := t.TempDir()
			s.queue(t, dir, 1)
			a, cli := s.client(t, dir)
			entered := make(chan struct{})
			var lock *sql.DB
			switch mode {
			case "cut-before-decrypt":
				cli.Store.EventBuffer = pauseBuffer{cli.Store.EventBuffer, entered}
			case "cut-during-store", "panic", "new-lid", "sender-lid":
				cli.Store.Contacts = &pausedContacts{ContactStore: cli.Store.Contacts, entered: entered, crash: mode == "panic"}
			case "locked":
				db, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err = db.Exec("BEGIN IMMEDIATE"); err != nil {
					t.Fatal(err)
				}
				lock = db
			}
			done := make(chan struct{})
			observeReplayEnd(cli, done)
			// A successful dispatch can start an asynchronous receipt on the old
			// client. Give it a chance to reach the wire before disconnecting.
			admitted := make(chan struct{})
			cli.AddEventHandler(func(e any) {
				if _, ok := e.(*events.Message); ok {
					close(admitted)
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			started := time.Now()
			first := s.offer(dir, 0, false)
			if err := a.Connect(ctx, false, nil); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
				if mode == "panic" {
					select {
					case <-done:
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
			case <-done:
				if mode != "locked" {
					t.Error("expected interruption point was never reached")
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case <-admitted:
				select {
				case <-first.confirmed:
				case <-time.After(time.Second):
				}
			default:
			}
			a.WA().Disconnect()
			cancel()
			a.Close()
			if lock != nil {
				if _, err := lock.Exec("ROLLBACK"); err != nil {
					t.Fatal(err)
				}
			}
			first.check(t, 0)
			if mode == "locked" && time.Since(started) > 2*time.Second {
				t.Fatal("standalone ingestion waited for the default five-second SQLite busy timeout")
			}
			expectReplayRows(t, dir, 0)
			if len(s.pending) != 1 {
				t.Fatal("server lost unconfirmed message")
			}
			buffered := replayCount(t, dir, "session.db", "SELECT count(*) FROM whatsmeow_event_buffer WHERE plaintext IS NOT NULL")
			if (mode == "cut-before-decrypt" && buffered != 0) || (mode != "cut-before-decrypt" && buffered != 1) {
				t.Fatalf("pending plaintext count=%d", buffered)
			}
			t.Logf("first connection: 0 confirmations, 0 rows, %d buffered", buffered)
			if mode == "sender-lid" {
				// The same encrypted stanza gains sender metadata on retry.
				s.pending[0].Attrs["sender_lid"] = types.NewJID("998899", types.HiddenUserServer)
			}
			if mode == "new-lid" {
				mappingApp, mappingCLI := s.client(t, dir)
				lid := types.NewJID("998899", types.HiddenUserServer)
				if err := mappingCLI.Store.LIDs.PutLIDMapping(t.Context(), lid, replayChat); err != nil {
					t.Fatal(err)
				}
				got, err := mappingCLI.Store.LIDs.GetLIDForPN(t.Context(), replayChat)
				if err != nil || got != lid {
					t.Fatalf("mapping unavailable: %v", err)
				}
				mappingApp.Close()
			}
			s.retry(t, dir, 1, mode == "new-lid" || mode == "sender-lid")
		})
	}
}

// Observe the real transaction outcome without changing its error or contents.
type observedReplayBuffer struct {
	waStore.EventBuffer
	oldCounter atomic.Bool
	miss       atomic.Bool
}

func (b *observedReplayBuffer) DoDecryptionTxn(ctx context.Context, fn func(context.Context) error) error {
	err := b.EventBuffer.DoDecryptionTxn(ctx, fn)
	b.oldCounter.Store(errors.Is(err, signalerror.ErrOldCounter))
	return err
}

func (b *observedReplayBuffer) GetBufferedEvent(ctx context.Context, hash [32]byte) (*waStore.BufferedEvent, error) {
	event, err := b.EventBuffer.GetBufferedEvent(ctx, hash)
	b.miss.Store(event == nil && err == nil)
	return event, err
}

func (s *replayServer) retry(t *testing.T, dir string, want int, identityChanged bool) {
	t.Helper()
	a, cli := s.client(t, dir)
	buf := &observedReplayBuffer{EventBuffer: cli.Store.EventBuffer}
	cli.Store.EventBuffer = buf
	expected := len(s.pending)
	var dispatched atomic.Int64
	cli.AddEventHandler(func(evt any) {
		if _, ok := evt.(*events.Message); ok {
			dispatched.Add(1)
		}
	})
	attempt := s.offer(dir, 0, false)
	done := make(chan struct{})
	observeReplayEnd(cli, done)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := a.Connect(ctx, false, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	a.Close()
	select {
	case <-attempt.done:
	case <-time.After(5 * time.Second):
		t.Fatal("no disconnect")
	}
	buffered := replayCount(t, dir, "session.db", "SELECT count(*) FROM whatsmeow_event_buffer WHERE plaintext IS NOT NULL")
	rows := replayCount(t, dir, "wacli.db", "SELECT count(*) FROM messages WHERE msg_id LIKE 'queued-%'")
	t.Logf("replay: miss=%v old_counter=%v callbacks=%d confirmations=%d buffered=%d rows=%d server_pending=%d", buf.miss.Load(), buf.oldCounter.Load(), dispatched.Load(), attempt.receipts, buffered, rows, len(s.pending))
	if identityChanged {
		// The pinned SDK can miss the buffered plaintext and confirm a retry
		// without dispatch when it learns the sender's linked identity.
		if !buf.miss.Load() || !buf.oldCounter.Load() || dispatched.Load() != 0 ||
			attempt.receipts != 1 || len(attempt.early) != 1 || buffered != 1 || rows != 0 || len(s.pending) != 0 {
			t.Fatal("SDK identity-change behavior changed. Check whether replay now works and update the documented limit.")
		}
		return
	}
	attempt.check(t, expected)
	if len(s.pending) != 0 {
		t.Fatalf("still pending: %d", len(s.pending))
	}
	expectReplayRows(t, dir, want)
	if n := replayCount(t, dir, "session.db", "SELECT count(*) FROM whatsmeow_event_buffer WHERE plaintext IS NOT NULL"); n != 0 {
		t.Fatalf("plaintext still pending: %d", n)
	}
	t.Logf("reconnect: %d redeliveries, %d confirmations, %d total rows", expected, attempt.receipts, want)
}

// Build the actual command with only the socket destination and synthetic
// certificate root supplied by an overlay. No production test switches.
func (s *replayServer) buildCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	file, err := filepath.Abs("session.go")
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	const init = "c.client = whatsmeow.NewClient(deviceStore, logger)"
	if bytes.Count(source, []byte(init)) != 1 {
		t.Fatal("client initializer changed")
	}
	config := fmt.Sprintf(`%s
 whatsmeow.WACertPubKey = %#v
 c.client.MessengerConfig = &whatsmeow.MessengerConfig{WebsocketURL:%q,BaseURL:%q}
 c.client.EnableAutoReconnect=false`, init, whatsmeow.WACertPubKey, "ws"+strings.TrimPrefix(s.URL, "http"), s.URL)
	replacement := filepath.Join(dir, "session.go")
	if err = os.WriteFile(replacement, bytes.Replace(source, []byte(init), []byte(config), 1), 0600); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(dir, "overlay.json")
	raw, err := json.Marshal(map[string]any{"Replace": map[string]string{file: replacement}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(overlay, raw, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "wacli")
	args := []string{"build", "-overlay", overlay, "-o", path}
	// Use the same SQLite features as the process that seeds the test store.
	a, err := app.New(app.Options{StoreDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if a.DB().HasFTS() {
		args = append(args, "-tags", "sqlite_fts5")
	}
	a.Close()
	cmd := exec.CommandContext(t.Context(), "go", append(args, "../../cmd/wacli")...)
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, data)
	}
	return path
}

type replayOutput struct {
	buf  *bytes.Buffer
	sent chan struct{}
}

func (w *replayOutput) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if w.sent != nil && bytes.Contains(w.buf.Bytes(), []byte(`"sent":true`)) {
		close(w.sent)
		w.sent = nil
	}
	return n, err
}

func TestBacklogSendCLIRealTransport(t *testing.T) {
	s := newReplayServer(t)
	binary := s.buildCLI(t)
	for _, tc := range []struct {
		name         string
		count, limit int
	}{{"normal", 3, 0}, {"large", 256, 0}, {"timeout", 64, 8}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s.queue(t, dir, tc.count)
			timeout := "10s"
			want := tc.count
			if tc.limit != 0 {
				timeout = "1500ms"
				want = tc.limit
			}
			a := &replayAttempt{dir: dir, limit: tc.limit, holdSend: tc.limit != 0}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "--store", dir, "--json", "--timeout", timeout, "send", "text", "--to", replayRecipient.String(), "--message", "synthetic", "--no-preview")
			cmd.Env = append(os.Environ(), "HOME="+dir, "WACLI_CONFIG="+filepath.Join(dir, "config.json"))
			start := time.Now()
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if tc.name == "large" {
				// The CLI prints success immediately before Close. Only the
				// backlog drain can keep it connected for the final message.
				sent := make(chan struct{})
				a.afterSend = sent
				cmd.Args = append(cmd.Args, "--post-send-wait=0")
				cmd.Stdout = &replayOutput{buf: &stdout, sent: sent}
			}
			s.start(a)
			err := cmd.Run()
			elapsed := time.Since(start)
			if ctx.Err() != nil || cmd.ProcessState == nil {
				t.Fatalf("CLI failed to exit: %v", err)
			}
			if tc.limit == 0 && (err != nil || !strings.Contains(stdout.String(), `"sent":true`)) ||
				tc.limit != 0 && (cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stdout.String()+stderr.String(), "deadline exceeded")) {
				t.Fatalf("CLI: %v %s %s", err, stdout.String(), stderr.String())
			}
			a.check(t, want)
			if len(s.pending) != tc.count-want {
				t.Fatalf("pending=%d want=%d", len(s.pending), tc.count-want)
			}
			if a.sends != 1 || strings.Contains(stderr.String(), "Synced ") {
				t.Fatalf("sends=%d stderr=%s", a.sends, stderr.String())
			}
			if elapsed > 6*time.Second || (tc.limit > 0 && elapsed > 3*time.Second) {
				t.Fatalf("slow command: %v", elapsed)
			}
			expectReplayRows(t, dir, want)
			t.Logf("exit=%d elapsed=%v confirmations=%d rows=%d pending=%d", cmd.ProcessState.ExitCode(), elapsed, a.receipts, want, len(s.pending))
			if tc.limit != 0 {
				s.retry(t, dir, tc.count, false)
			}
		})
	}
}

// A refused delete is done long before the paced backlog is. The command must
// stay connected until the announced messages are stored and confirmed.
func TestBacklogChatsDeleteCLIRealTransport(t *testing.T) {
	const queued = 20
	s := newReplayServer(t)
	binary := s.buildCLI(t)
	dir := t.TempDir()
	s.queue(t, dir, queued)
	through := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	db, err := store.Open(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertChat(replayChat.String(), "dm", "Greta Sala", through); err != nil {
		t.Fatal(err)
	}
	for id, at := range map[string]time.Time{"seen": through, "unseen": through.Add(time.Minute)} {
		if err := db.UpsertMessage(store.UpsertMessageParams{ChatJID: replayChat.String(), MsgID: id, SenderJID: replayChat.String(), Timestamp: at, Text: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	a := s.start(&replayAttempt{dir: dir, pace: 25 * time.Millisecond})
	cmd := exec.CommandContext(ctx, binary, "--store", dir, "--json", "--timeout", "10s", "chats", "delete", "--chat", replayChat.String(), "--through", through.Format(time.RFC3339))
	cmd.Env = append(os.Environ(), "HOME="+dir, "WACLI_CONFIG="+filepath.Join(dir, "config.json"))
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil || err == nil || !strings.Contains(string(output), "newer_messages") {
		t.Fatalf("CLI: %v %s, want a newer_messages refusal", err, output)
	}
	a.check(t, queued)
	expectReplayRows(t, dir, queued)
}

func TestBacklogHistoryRealTransport(t *testing.T) {
	testBacklogHistory(t, false)
}

func TestBacklogPeerHistoryRealTransport(t *testing.T) {
	testBacklogHistory(t, true)
}

func testBacklogHistory(t *testing.T, peer bool) {
	s := newReplayServer(t)
	dir := t.TempDir()
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	a, cli := s.client(t, dir)
	own := cli.Store.ID.ToNonAD()
	send := newTransportPayloadSender(t, t.Context(), cli.Store, own)
	nested := &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{RemoteJID: proto.String(replayChat.String()), ID: proto.String("nested")},
		MessageTimestamp: proto.Uint64(uint64(time.Now().Unix())),
		Message:          &waE2E.Message{Conversation: proto.String("from history")},
	}
	raw, err := proto.Marshal(&waHistorySync.HistorySync{
		SyncType:      waHistorySync.HistorySync_RECENT.Enum(),
		Conversations: []*waHistorySync.Conversation{{ID: proto.String(replayChat.String()), Messages: []*waHistorySync.HistorySyncMsg{{Message: nested}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var blob bytes.Buffer
	z := zlib.NewWriter(&blob)
	if _, err = z.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	msg := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:                    waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(),
		HistorySyncNotification: &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_RECENT.Enum(), InitialHistBootstrapInlinePayload: blob.Bytes()},
	}}
	s.pending = []waBinary.Node{send("queued-history", own, time.Now(), "", msg)}
	if peer {
		s.pending[0].Attrs["category"] = "peer"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan struct{})
	observeReplayEnd(cli, done)
	first := s.offer(dir, 0, false)
	if err = a.Connect(ctx, false, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if peer {
		// The pinned SDK sends peer_msg independently of hist_sync.
		select {
		case <-first.confirmed:
		case <-ctx.Done():
			t.Fatal("check whether the SDK now defers peer receipts")
		}
		a.Close()
		<-first.done
		if first.receipts != 1 || first.history != 0 || len(first.early) != 1 ||
			!strings.HasPrefix(first.early[0], "receipt/peer_msg queued-history rows=0 err=<nil>") {
			t.Fatalf("peer history receipts changed: %d history=%d early=%v", first.receipts, first.history, first.early)
		}
		t.Log(first.early[0])
		return
	}
	// The history sender also supplies a session with the synthetic primary.
	// Seed its preference so replay tests only history acknowledgements.
	if err := a.DB().SetChatArchiveSetting(false, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	a.Close()
	first.check(t, 0)
	db, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, fail := range []bool{true, false} {
		if len(s.pending) != 1 {
			t.Fatal("expected history redelivery")
		}
		sqlStmt := "CREATE TRIGGER reject_history BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'synthetic failed insert'); END"
		if !fail {
			sqlStmt = "DROP TRIGGER reject_history"
		}
		if _, err = db.Exec(sqlStmt); err != nil {
			t.Fatal(err)
		}
		a, cli := s.client(t, dir)
		done := make(chan struct{})
		observeReplayEnd(cli, done)
		attempt := s.offer(dir, 0, false)
		_, err = a.Sync(ctx, app.SyncOptions{Mode: app.SyncModeOnce, PresenceMode: app.SyncPresenceModeQuiet, IdleExit: time.Millisecond,
			AfterConnect: func(ctx context.Context) error {
				select {
				case <-done:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}})
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
		if fail {
			attempt.check(t, 0)
		} else {
			attempt.check(t, 2)
			if attempt.history != 1 || len(s.pending) != 0 {
				t.Fatalf("history receipts=%d pending=%d", attempt.history, len(s.pending))
			}
		}
	}
}

// Exercise both the SDK's delivery receipt and its separate MEX notification
// acknowledgment over loopback, with a fresh standalone connection per attempt.
func TestBacklogScheduledRealTransport(t *testing.T) {
	s := newReplayServer(t)
	dir := t.TempDir()
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	a, cli := s.client(t, dir)
	send := newTransportPayloadSender(t, t.Context(), cli.Store, replayChat)
	key := make([]byte, 32)
	rand.Read(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	plaintext, err := proto.Marshal(&waE2E.Message{Conversation: proto.String("scheduled fixture")})
	if err != nil {
		t.Fatal(err)
	}
	sealed := &waE2E.Message{ConditionalRevealMessage: &waE2E.ConditionalRevealMessage{
		ConditionalRevealMessageType: waE2E.ConditionalRevealMessage_SCHEDULED_MESSAGE.Enum(),
		RevealKeyID:                  proto.String("fixture"), EncIV: nonce, EncPayload: gcm.Seal(nil, nonce, plaintext, nil),
	}}
	s.pending = []waBinary.Node{send("queued-scheduled", replayChat, time.Now().Add(-time.Hour), "", sealed)}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	receive := func(want int) {
		t.Helper()
		done := make(chan struct{})
		observeReplayEnd(cli, done)
		attempt := s.offer(dir, 0, false)
		if err := a.Connect(ctx, false, nil); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if want != 0 {
			select {
			case <-attempt.confirmed:
			case <-ctx.Done():
				t.Fatal("missing confirmation")
			}
		}
		a.Close()
		attempt.check(t, want)
	}
	receive(1)
	if n := replayCount(t, dir, "wacli.db", "SELECT count(*) FROM messages"); n != 0 {
		t.Fatalf("premature message count %d", n)
	}
	data, err := json.Marshal(map[string]any{"data": map[string]any{"xwa2_notify_scheduled_message_reveal": map[string]any{
		"chat_jid": replayChat.String(), "sender_user_jid": replayChat.String(), "rkid": "fixture", "rk": key, "st": time.Now().Unix(),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	s.pending = []waBinary.Node{{Tag: "notification", Attrs: waBinary.Attrs{"type": "mex", "from": types.ServerJID, "id": "queued-reveal", "t": time.Now().Unix()},
		Content: []waBinary.Node{{Tag: "update", Attrs: waBinary.Attrs{"op_name": "NotificationScheduledMessageReveal"}, Content: data}}}}
	db, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER reject_reveal BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'fixture'); END"); err != nil {
		t.Fatal(err)
	}
	a, cli = s.client(t, dir)
	receive(0)
	if len(s.pending) != 1 {
		t.Fatal("lost reveal after failed insert")
	}
	if _, err = db.Exec("DROP TRIGGER reject_reveal"); err != nil {
		t.Fatal(err)
	}
	a, cli = s.client(t, dir)
	receive(1)
	if len(s.pending) != 0 {
		t.Fatal("reveal still pending after storage")
	}
}
